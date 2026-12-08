package tacacstrustpreview

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/secret"
)

func TestLiveTLSRequiresTrustedClientAndPositivePeerReceipt(t *testing.T) {
	f := newLiveTLSFixture(t)
	for _, c := range []struct {
		name     string
		auth     tls.ClientAuthType
		noTicket bool
		want     error
	}{
		{"verified mutual TLS", tls.RequireAndVerifyClientCert, false, nil},
		{"optional client cert", tls.RequestClientCert, false, LiveMissingControl},
		{"unverified client cert", tls.RequireAnyClientCert, false, LiveUntrustedControl},
		{"verified but no receipt", tls.RequireAndVerifyClientCert, true, LiveReceiptUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			address, applicationData := serveLiveTLSFixture(t, &tls.Config{
				MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, ClientAuth: c.auth,
				ClientCAs: f.clientRoots, Certificates: []tls.Certificate{f.serverCertificate},
				SessionTicketsDisabled: c.noTicket,
			})
			ctx, cancel := context.WithTimeout(t.Context(), 1200*time.Millisecond)
			defer cancel()
			if err := ProbeMutualTLS(ctx, address, f.server, f.client, f.stored); !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if applicationData.Load() {
				t.Fatal("probe sent any application data")
			}
		})
	}
}

func TestLiveTLSWithholdsChangedPeerOrUnadmittedClient(t *testing.T) {
	f := newLiveTLSFixture(t)
	address, applicationData := serveLiveTLSFixture(t, &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs: f.clientRoots, Certificates: []tls.Certificate{f.changedCertificate},
	})
	if err := ProbeMutualTLS(t.Context(), address, f.server, f.client, f.stored); !errors.Is(err, LiveServerUnproven) {
		t.Fatalf("different server certificate under the same CA was not withheld: %v", err)
	}
	if err := ProbeMutualTLS(t.Context(), address, f.server, f.client, f.pending); !errors.Is(err, LiveClientNotAdmitted) {
		t.Fatalf("unadmitted client was not withheld: %v", err)
	}
	if applicationData.Load() {
		t.Fatal("probe sent any application data")
	}
}

func TestLiveTLSCancellationInterruptsStalledHandshake(t *testing.T) {
	f := newLiveTLSFixture(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if conn, err := listener.Accept(); err == nil {
			defer conn.Close()
			cancel()
		}
	}()
	address := listener.Addr().(*net.TCPAddr).AddrPort()
	if err := ProbeMutualTLS(ctx, address, f.server, f.client, f.stored); !errors.Is(err, LiveConnectionFailed) {
		t.Fatalf("canceled probe was not withheld: %v", err)
	}
	_ = listener.Close()
	<-done
}

func TestLiveTLSRechecksCurrentRevocationCoverage(t *testing.T) {
	f := newLiveTLSFixture(t)
	pastCRLValidity := time.Now().Add(45 * time.Minute)
	if _, err := newLiveServer(f.server, pastCRLValidity); !errors.Is(err, LiveServerUnproven) {
		t.Fatalf("expired server CRL was accepted: %v", err)
	}
	if _, err := loadAdmittedClientTLS(f.stored, f.client, pastCRLValidity); !errors.Is(err, ClientRevocationUnknown) {
		t.Fatalf("expired client CRL was accepted: %v", err)
	}
}

func TestOfflineStagedTransportTrustRechecksBothApprovedSides(t *testing.T) {
	f := newLiveTLSFixture(t)
	now := time.Now()
	if err := VerifyStagedTransportTrust(f.server, f.client, f.stored, now); err != nil {
		t.Fatal("admitted material was withheld", err)
	}
	if err := VerifyStagedTransportTrust(f.server, f.client, f.pending, now); !errors.Is(err, LiveClientNotAdmitted) {
		t.Fatal("pending key was accepted", err)
	}
	client := f.client
	client.ManifestSHA256 = strings.Repeat("b", 64)
	if err := VerifyStagedTransportTrust(f.server, client, f.stored, now); !errors.Is(err, ClientAdmissionConflict) {
		t.Fatal("a different client approval was accepted", err)
	}
	server := f.server
	server.CRLs = nil
	if err := VerifyStagedTransportTrust(server, f.client, f.stored, now); !errors.Is(err, LiveServerUnproven) {
		t.Fatal("server without revocation coverage was accepted", err)
	}
}

func TestOfflineTransportTrustRequiresCoverageThroughCutover(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		clientValidity, serverValidity time.Duration
	}{
		{"server CRL expires first", 40 * time.Minute, 20 * time.Minute},
		{"client CRL expires first", 20 * time.Minute, 40 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLiveTLSFixtureWithCRLValidity(t, tc.clientValidity, tc.serverValidity)
			serverCRL, err := x509.ParseRevocationList(f.server.CRLs[0].DER)
			if err != nil {
				t.Fatal(err)
			}
			clientCRL, err := x509.ParseRevocationList(f.client.CRLs[0].DER)
			if err != nil {
				t.Fatal(err)
			}
			through := serverCRL.NextUpdate
			if clientCRL.NextUpdate.Before(through) {
				through = clientCRL.NextUpdate
			}
			now := time.Now()
			if err := VerifyStagedTransportTrustThrough(f.server, f.client, f.stored, now, through.Add(-time.Second)); err != nil {
				t.Fatal("valid window withheld", err)
			}
			if err := VerifyStagedTransportTrustThrough(f.server, f.client, f.stored, now, through); !errors.Is(err, CutoverValidityTooShort) {
				t.Fatal("window including the exact CRL expiry was accepted", err)
			}
			if err := VerifyStagedTransportTrustThrough(f.server, f.client, f.stored, now, now); !errors.Is(err, CutoverWindowInvalid) {
				t.Fatal("non-future deadline was accepted", err)
			}
			if err := VerifyStagedTransportTrustThrough(f.server, f.client, f.pending, now, through); !errors.Is(err, LiveClientNotAdmitted) {
				t.Fatal("the current-time rejection was replaced by a deadline result", err)
			}
		})
	}
}

type liveTLSFixture struct {
	server             LiveServerTrust
	client             ClientTrust
	stored             secret.Value
	pending            secret.Value
	clientRoots        *x509.CertPool
	serverCertificate  tls.Certificate
	changedCertificate tls.Certificate
}

func newLiveTLSFixture(t *testing.T) liveTLSFixture {
	t.Helper()
	return newLiveTLSFixtureWithCRLValidity(t, 30*time.Minute, 30*time.Minute)
}

func newLiveTLSFixtureWithCRLValidity(t *testing.T, clientValidity, serverValidity time.Duration) liveTLSFixture {
	t.Helper()
	now := time.Now()
	clientCA, clientKey := issueClientTestCA(t, now, 1, nil, nil)
	serverCA, serverKey := issueClientTestCA(t, now, 2, nil, nil)
	const clientName, serverName = "switch.example.test", "tacacs.example.test"
	csr, pending, err := NewClientRequest(clientName)
	if err != nil {
		t.Fatal(err)
	}
	request, err := x509.ParseCertificateRequest(csr)
	if err != nil {
		t.Fatal(err)
	}
	clientLeaf := issueClientTestCertificate(t, &x509.Certificate{
		SerialNumber: big.NewInt(3), DNSNames: []string{clientName},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}, clientCA, request.PublicKey, clientKey)
	client := ClientTrust{
		Identity: clientName, ManifestSHA256: strings.Repeat("a", 64), Anchor: admitTestPin(clientCA.Raw),
		Chain: []Material{admitTestPin(clientLeaf.Raw)},
		CRLs:  []Material{issueClientTestCRL(t, now, now.Add(clientValidity), clientCA, clientKey, nil)},
	}
	stored, changed, err := AdmitClientCertificate(pending, client, now)
	if err != nil || !changed {
		t.Fatal("fixture admission failed", err)
	}
	leafPub, leafKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serverLeaf := &x509.Certificate{
		SerialNumber: big.NewInt(4), DNSNames: []string{serverName},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	reviewed := issueClientTestCertificate(t, serverLeaf, serverCA, leafPub, serverKey)
	serverLeaf.SerialNumber = big.NewInt(5)
	changedServer := issueClientTestCertificate(t, serverLeaf, serverCA, leafPub, serverKey)
	roots := x509.NewCertPool()
	roots.AddCert(clientCA)
	return liveTLSFixture{
		server: LiveServerTrust{
			Identity: serverName, Anchor: admitTestPin(serverCA.Raw), Chain: []Material{admitTestPin(reviewed.Raw)},
			CRLs: []Material{issueClientTestCRL(t, now, now.Add(serverValidity), serverCA, serverKey, nil)},
		},
		client: client, stored: stored, pending: pending, clientRoots: roots,
		serverCertificate:  tls.Certificate{Certificate: [][]byte{reviewed.Raw}, PrivateKey: leafKey},
		changedCertificate: tls.Certificate{Certificate: [][]byte{changedServer.Raw}, PrivateKey: leafKey},
	}
}

func serveLiveTLSFixture(t *testing.T, config *tls.Config) (netip.AddrPort, *atomic.Bool) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var applicationData atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			_ = raw.SetDeadline(time.Now().Add(3 * time.Second))
			conn := tls.Server(raw, config)
			if conn.Handshake() == nil {
				var sample [1]byte
				if n, _ := conn.Read(sample[:]); n != 0 {
					applicationData.Store(true)
				}
			}
			_ = raw.Close()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return listener.Addr().(*net.TCPAddr).AddrPort(), &applicationData
}
