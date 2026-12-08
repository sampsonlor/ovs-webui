package tacacstrustpreview

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net"
	"net/netip"
	"os"
	"slices"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/secret"
)

const (
	LiveDestinationUnproven ClientAdmissionError = "TACACS_LIVE_DESTINATION_UNPROVEN"
	LiveServerUnproven      ClientAdmissionError = "TACACS_LIVE_SERVER_TRUST_UNPROVEN"
	LiveClientNotAdmitted   ClientAdmissionError = "TACACS_LIVE_CLIENT_NOT_ADMITTED"
	LiveConnectionFailed    ClientAdmissionError = "TACACS_LIVE_TRANSPORT_UNAVAILABLE"
	LiveClientNotRequested  ClientAdmissionError = "TACACS_LIVE_CLIENT_CERTIFICATE_NOT_REQUESTED"
	LiveMissingControl      ClientAdmissionError = "TACACS_LIVE_MISSING_CERTIFICATE_REFUSAL_UNPROVEN"
	LiveUntrustedControl    ClientAdmissionError = "TACACS_LIVE_UNTRUSTED_CERTIFICATE_REFUSAL_UNPROVEN"
	LiveReceiptUnknown      ClientAdmissionError = "TACACS_LIVE_PEER_RECEIPT_UNOBSERVED"
	LiveUnexpectedData      ClientAdmissionError = "TACACS_LIVE_UNEXPECTED_APPLICATION_DATA"
	CutoverWindowInvalid    ClientAdmissionError = "TACACS_CUTOVER_WINDOW_INVALID"
	CutoverValidityTooShort ClientAdmissionError = "TACACS_CUTOVER_VALIDITY_INSUFFICIENT"
)

// LiveServerTrust is a separately approved, exact public server snapshot.
type LiveServerTrust struct {
	Identity string
	Anchor   Material
	Chain    []Material
	CRLs     []Material
}

type liveServer struct {
	snapshot trustSnapshot
	roots    *x509.CertPool
	chain    [][]byte
}

// ValidProbeDestination restricts a separately approved destination to a
// canonical numeric IP and TCP port. No name is resolved and no redirect or
// legacy TACACS+ fallback is attempted.
func ValidProbeDestination(address netip.AddrPort) bool {
	ip := address.Addr()
	return address.IsValid() && address.Port() != 0 && address.Port() != 49 &&
		ip.Zone() == "" && !ip.Is4In6() && (ip.IsGlobalUnicast() || ip.IsLoopback())
}

// VerifyStagedTransportTrust checks the pinned public server chain and
// revocation material together with the exact admitted client credential.
// Both checks use the same instant and require no network access.
func VerifyStagedTransportTrust(server LiveServerTrust, client ClientTrust, stored secret.Value, now time.Time) error {
	if _, err := newLiveServer(server, now); err != nil {
		return err
	}
	_, err := loadAdmittedClientTLS(stored, client, now)
	return err
}

// VerifyStagedTransportTrustThrough checks the same pinned material at both
// ends of the requested window. Current validation checks the start of its
// validity interval. The second check requires it to cover the deadline.
func VerifyStagedTransportTrustThrough(server LiveServerTrust, client ClientTrust, stored secret.Value, now, through time.Time) error {
	if now.IsZero() || !through.After(now) {
		return CutoverWindowInvalid
	}
	if err := VerifyStagedTransportTrust(server, client, stored, now); err != nil {
		return err
	}
	if err := VerifyStagedTransportTrust(server, client, stored, through); err != nil {
		return CutoverValidityTooShort
	}
	return nil
}

// ProbeMutualTLS makes three fresh, bounded TLS 1.3 handshakes. The controls
// require authenticated refusal of empty and unrelated client identities. The
// reviewed connection requires a peer ticket after requesting the sealed
// credential. The ticket is discarded and no application data is written.
func ProbeMutualTLS(ctx context.Context, address netip.AddrPort, server LiveServerTrust, client ClientTrust, stored secret.Value) error {
	if !ValidProbeDestination(address) {
		return LiveDestinationUnproven
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return LiveConnectionFailed
	}
	target, err := newLiveServer(server, time.Now())
	if err != nil {
		return err
	}
	if _, err := loadAdmittedClientTLS(stored, client, time.Now()); err != nil {
		return err
	}
	control, err := unrelatedClientCertificate(client.Identity, time.Now())
	if err != nil {
		return LiveUntrustedControl
	}
	empty := func() (*tls.Certificate, error) { return &tls.Certificate{}, nil }
	untrusted := func() (*tls.Certificate, error) { return control, nil }
	sealed := func() (*tls.Certificate, error) { return loadAdmittedClientTLS(stored, client, time.Now()) }
	for _, trial := range []struct {
		certificate func() (*tls.Certificate, error)
		expect      ClientAdmissionError
	}{
		{empty, LiveMissingControl}, {untrusted, LiveUntrustedControl}, {sealed, LiveReceiptUnknown},
	} {
		if err := target.observe(ctx, address, trial.certificate, trial.expect); err != nil {
			return err
		}
	}
	now := time.Now()
	if ctx.Err() != nil {
		return LiveConnectionFailed
	}
	if target.snapshot.verifyServer(target.chain, now) != nil {
		return LiveServerUnproven
	}
	_, err = loadAdmittedClientTLS(stored, client, now)
	return err
}

func newLiveServer(review LiveServerTrust, now time.Time) (liveServer, error) {
	var out liveServer
	if len(review.Chain) == 0 || len(review.Chain) > MaxCertificateChain ||
		len(review.CRLs) == 0 || len(review.CRLs) > MaxIssuerCRLs {
		return out, LiveServerUnproven
	}
	out.snapshot = trustSnapshot{endpoint: review.Identity, anchor: review.Anchor.pinned()}
	for _, m := range review.Chain {
		certificate := m.pinned()
		if !certificate.matches(maxCertDER) {
			return liveServer{}, LiveServerUnproven
		}
		out.chain = append(out.chain, certificate.der)
	}
	for _, m := range review.CRLs {
		out.snapshot.issuerCRLs = append(out.snapshot.issuerCRLs, m.pinned())
	}
	if out.snapshot.verifyServer(out.chain, now) != nil {
		return liveServer{}, LiveServerUnproven
	}
	anchor, err := x509.ParseCertificate(out.snapshot.anchor.der)
	if err != nil {
		return liveServer{}, LiveServerUnproven
	}
	out.roots = x509.NewCertPool()
	out.roots.AddCert(anchor)
	return out, nil
}

func (t liveServer) verifyPeer(state tls.ConnectionState) error {
	raw := make([][]byte, 0, len(state.PeerCertificates))
	for _, presented := range state.PeerCertificates {
		raw = append(raw, presented.Raw)
	}
	anchor := t.snapshot.anchor.der
	withoutAnchor := func(chain [][]byte) [][]byte {
		if n := len(chain); n > 0 && bytes.Equal(anchor, chain[n-1]) {
			return chain[:n-1]
		}
		return chain
	}
	if state.Version != tls.VersionTLS13 || state.DidResume ||
		!slices.EqualFunc(withoutAnchor(t.chain), withoutAnchor(raw), bytes.Equal) ||
		t.snapshot.verifyServer(raw, time.Now()) != nil {
		return LiveServerUnproven
	}
	return nil
}

func (t liveServer) observe(ctx context.Context, address netip.AddrPort, credential func() (*tls.Certificate, error), expect ClientAdmissionError) error {
	var receipt *tlsReceipt
	if expect == LiveReceiptUnknown {
		receipt = &tlsReceipt{}
	}
	return t.withTLS(ctx, address, func(info *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		cert, err := credential()
		if err != nil {
			return nil, err
		}
		// The unrelated control must actually offer its certificate. Apply
		// normal selection checks only to the sealed production candidate.
		if receipt != nil && info.SupportsCertificate(cert) != nil {
			return nil, LiveReceiptUnknown
		}
		return cert, nil
	}, receipt, func(conn *tls.Conn) error {
		if receipt != nil {
			return observeClientReceipt(ctx, conn, receipt)
		}
		// Read a bounded post-handshake TLS record or alert. A byte of
		// application data is unexpected and is never parsed or returned.
		var unexpected [1]byte
		n, err := conn.Read(unexpected[:])
		if ctx.Err() != nil {
			return expect
		}
		if n != 0 {
			return LiveUnexpectedData
		}
		switch expect {
		case LiveMissingControl:
			if authenticatedRemoteAlert(err, 116) {
				return nil
			}
		case LiveUntrustedControl:
			if authenticatedRemoteAlert(err, 42, 48) {
				return nil
			}
		}
		return expect
	})
}

// A ticket confirms receipt on this connection. The cache discards the
// session state and Get always declines resumption. Restore the read limit
// after the observer's immediate wakeup so a caller may read on this socket.
func observeClientReceipt(ctx context.Context, conn *tls.Conn, receipt *tlsReceipt) error {
	var unexpected [1]byte
	n, err := conn.Read(unexpected[:])
	if ctx.Err() != nil {
		return LiveReceiptUnknown
	}
	if n != 0 {
		return LiveUnexpectedData
	}
	if !receipt.observed || !errors.Is(err, os.ErrDeadlineExceeded) {
		return LiveReceiptUnknown
	}
	deadline, ok := ctx.Deadline()
	if !ok || conn.SetReadDeadline(deadline) != nil {
		return LiveReceiptUnknown
	}
	return nil
}

func (t liveServer) withTLS(ctx context.Context, address netip.AddrPort, certificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error), receipt *tlsReceipt, use func(*tls.Conn) error) error {
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", address.String())
	if err != nil {
		return LiveConnectionFailed
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if raw.SetDeadline(deadline) != nil {
		return LiveConnectionFailed
	}
	verified, asked := false, false
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		ServerName: t.snapshot.endpoint, RootCAs: t.roots,
		VerifyConnection: func(state tls.ConnectionState) error {
			err := t.verifyPeer(state)
			verified = err == nil
			return err
		},
		GetClientCertificate: func(info *tls.CertificateRequestInfo) (*tls.Certificate, error) {
			if !verified || ctx.Err() != nil {
				return nil, LiveServerUnproven
			}
			asked = true
			return certificate(info)
		},
	}
	if receipt != nil {
		receipt.conn = raw
		cfg.ClientSessionCache = receipt
	}
	conn := tls.Client(raw, cfg)
	if err := conn.HandshakeContext(ctx); err != nil {
		var verifier *tls.CertificateVerificationError
		var reason ClientAdmissionError
		switch {
		case errors.As(err, &verifier):
			return LiveServerUnproven
		case errors.As(err, &reason):
			return reason
		default:
			return LiveConnectionFailed
		}
	}
	if !verified || !asked {
		return LiveClientNotRequested
	}
	return use(conn)
}

// crypto/tls's TCP connection exposes an authenticated peer alert inside a
// remote net.OpError. Compare the standard library's alert text without
// parsing arbitrary application bytes or relying on an unencrypted reset.
func authenticatedRemoteAlert(err error, codes ...tls.AlertError) bool {
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "remote error" || op.Err == nil {
		return false
	}
	for _, code := range codes {
		if op.Err.Error() == code.Error() {
			return true
		}
	}
	return false
}

type tlsReceipt struct {
	conn     net.Conn
	observed bool
}

func (*tlsReceipt) Get(string) (*tls.ClientSessionState, bool) { return nil, false }
func (r *tlsReceipt) Put(_ string, state *tls.ClientSessionState) {
	if state != nil && r.conn.SetReadDeadline(time.Now()) == nil {
		r.observed = true
	}
}

func loadAdmittedClientTLS(stored secret.Value, approval ClientTrust, now time.Time) (*tls.Certificate, error) {
	record, err := decodeClientRequest(stored)
	if err != nil {
		return nil, err
	}
	defer clear(record.PKCS8)
	if record.Admission == nil {
		return nil, LiveClientNotAdmitted
	}
	if _, changed, err := AdmitClientCertificate(stored, approval, now); err != nil {
		return nil, err
	} else if changed {
		return nil, LiveClientNotAdmitted
	}
	key, err := x509.ParsePKCS8PrivateKey(record.PKCS8)
	if err != nil {
		return nil, secret.ErrUnavailable
	}
	chain := record.Admission.Chain
	if n := len(chain); n > 1 && bytes.Equal(chain[n-1], approval.Anchor.DER) {
		chain = chain[:n-1]
	}
	return &tls.Certificate{Certificate: chain, PrivateKey: key}, nil
}

func unrelatedClientCertificate(identity string, now time.Time) (*tls.Certificate, error) {
	addr, valid := certificateIdentity(identity)
	if !valid {
		return nil, LiveClientNotAdmitted
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Minute),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if addr.IsValid() {
		template.IPAddresses = []net.IP{addr.AsSlice()}
	} else {
		template.DNSNames = []string{identity}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
