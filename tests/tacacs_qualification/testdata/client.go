package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	serverName = "aaa.fixture.invalid"
	serverAddr = "127.0.0.1:1300"
	stallAddr  = "127.0.0.1:1301"
	closedAddr = "127.0.0.1:1302"
	labUser    = "interopfixture"
)

func approvedAddress(target string) bool {
	address, err := netip.ParseAddrPort(target)
	return err == nil && address.Addr() == netip.AddrFrom4([4]byte{127, 0, 0, 1}) &&
		(address.Port() == 1300 || address.Port() == 1301 || address.Port() == 1302)
}

// Linux runner enters a new PID and network namespace and drops privilege
// before starting this binary. All addresses are fixed fixture endpoints.
func restrictedProcess() bool {
	if runtime.GOOS != "linux" || os.Getenv("GITHUB_ACTIONS") != "true" ||
		os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" || os.Geteuid() <= 0 {
		return false
	}
	previous := os.Getenv("OVS_TACACS_OUTER_NETNS")
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || !strings.HasPrefix(previous, "net:[") || current == previous {
		return false
	}
	interfaces, err := net.Interfaces()
	return err == nil && len(interfaces) == 1 && interfaces[0].Name == "lo" &&
		interfaces[0].Flags&(net.FlagLoopback|net.FlagUp) == net.FlagLoopback|net.FlagUp
}

type identity struct {
	cert *x509.Certificate
	der  []byte
	key  *ecdsa.PrivateKey
}

func newIdentity(serial int64, label string, issuer *identity, usage x509.ExtKeyUsage, now time.Time) (identity, error) {
	var result identity
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return result, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: label},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true,
	}
	parent, signer := template, key
	if issuer == nil {
		template.IsCA = true
		template.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	} else {
		parent, signer = issuer.cert, issuer.key
		template.ExtKeyUsage = []x509.ExtKeyUsage{usage}
		if usage == x509.ExtKeyUsageServerAuth {
			template.DNSNames = []string{serverName}
		} else {
			template.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 1)}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, key.Public(), signer)
	if err != nil {
		return result, err
	}
	cert, err := x509.ParseCertificate(der)
	return identity{cert: cert, der: der, key: key}, err
}

func writeSecret(dir, name string, data []byte) error {
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	return errors.Join(writeErr, file.Close())
}

func writeIdentity(dir, name string, id identity) error {
	key, err := x509.MarshalPKCS8PrivateKey(id.key)
	if err != nil {
		return err
	}
	defer clear(key)
	if err := writeSecret(dir, name+".pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: id.der})); err != nil {
		return err
	}
	return writeSecret(dir, name+".key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
}

func createList(issuer identity, serial *big.Int, now time.Time) ([]byte, error) {
	template := &x509.RevocationList{Number: big.NewInt(1), ThisUpdate: now.Add(-time.Minute), NextUpdate: now.Add(30 * time.Minute)}
	if serial != nil {
		template.Number = big.NewInt(2)
		template.RevokedCertificateEntries = []x509.RevocationListEntry{
			{SerialNumber: serial, RevocationTime: now.Add(-2 * time.Minute), ReasonCode: 1},
		}
	}
	return x509.CreateRevocationList(rand.Reader, template, issuer.cert, issuer.key)
}

// The pinned server uses lowercase hex of the issuer AKI and ASN.1 serial.
func revocationMarkerPath(leaf, issuer *x509.Certificate) (string, error) {
	if len(leaf.AuthorityKeyId) != 20 || !bytes.Equal(leaf.AuthorityKeyId, issuer.SubjectKeyId) ||
		!bytes.Equal(leaf.RawIssuer, issuer.RawSubject) || leaf.SerialNumber == nil ||
		leaf.SerialNumber.Cmp(big.NewInt(15)) != 0 {
		return "", errors.New("invalid fixture revocation marker identity")
	}
	return hex.EncodeToString(leaf.AuthorityKeyId) + "/" + hex.EncodeToString(leaf.SerialNumber.Bytes()), nil
}

func provision(dir string, manager bool) error {
	now := time.Now().UTC().Truncate(time.Second)
	serverCA, err := newIdentity(1, "Ephemeral server CA", nil, 0, now)
	if err != nil {
		return err
	}
	clientCA, err := newIdentity(2, "Ephemeral client CA", nil, 0, now)
	if err != nil {
		return err
	}
	rogueCA, err := newIdentity(3, "Ephemeral untrusted CA", nil, 0, now)
	if err != nil {
		return err
	}
	server, err := newIdentity(12, serverName, &serverCA, x509.ExtKeyUsageServerAuth, now)
	if err != nil {
		return err
	}
	client, err := newIdentity(13, "fixture-client", &clientCA, x509.ExtKeyUsageClientAuth, now)
	if err != nil {
		return err
	}
	rogue, err := newIdentity(14, "fixture-untrusted", &rogueCA, x509.ExtKeyUsageClientAuth, now)
	if err != nil {
		return err
	}
	marked, err := newIdentity(15, "fixture-marked-client", &clientCA, x509.ExtKeyUsageClientAuth, now)
	if err != nil {
		return err
	}
	current, err := createList(serverCA, nil, now)
	if err != nil {
		return err
	}
	clientLists, err := fixtureClientLists(clientCA, rogueCA, marked.cert.SerialNumber, now)
	if err != nil {
		return err
	}
	revoked, err := createList(serverCA, server.cert.SerialNumber, now)
	if err != nil {
		return err
	}
	if manager {
		csr, err := readSmall(dir, "manager-client.csr")
		if err != nil {
			return err
		}
		leaf, err := issueManagerFixtureCertificate(csr, clientCA, now)
		if err != nil {
			return err
		}
		if err := writeSecret(dir, "manager-client.der", leaf); err != nil {
			return err
		}
		if err := writeSecret(dir, "manager-server.der", server.der); err != nil {
			return err
		}
	}

	for name, id := range map[string]identity{
		"server": server, "client": client, "rogue": rogue, "marked-client": marked,
	} {
		if err := writeIdentity(dir, name, id); err != nil {
			return err
		}
	}
	if err := writeSecret(dir, "client-ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientCA.der})); err != nil {
		return err
	}
	pins := map[string][32]byte{}
	for name, data := range map[string][]byte{"server-ca.der": serverCA.der, "rogue-ca.der": rogueCA.der,
		"current.crl": current, "revoked.crl": revoked, "client-ca.der": clientCA.der, "marked-client.der": marked.der} {
		if err := writeSecret(dir, name, data); err != nil {
			return err
		}
		pins[name] = sha256.Sum256(data)
	}
	for name, data := range clientLists {
		if err := writeSecret(dir, name, data); err != nil {
			return err
		}
		pins[name] = sha256.Sum256(data)
	}
	raw, err := json.Marshal(pins)
	if err != nil {
		return err
	}
	if err := writeSecret(dir, "fixture-pins.json", raw); err != nil {
		return err
	}
	secret := make([]byte, 20)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	// This credential belongs only to the ephemeral server in the namespace.
	value := make([]byte, hex.EncodedLen(len(secret)))
	hex.Encode(value, secret)
	defer clear(secret)
	defer clear(value)
	return writeSecret(dir, "fixture-password", value)
}

// The fixture authority signs Manager's public request only for the single
// loopback address in the reviewed test profile. The Manager key stays sealed.
func issueManagerFixtureCertificate(raw []byte, issuer identity, now time.Time) ([]byte, error) {
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE REQUEST" || len(rest) != 0 {
		return nil, errors.New("invalid fixture CSR")
	}
	request, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || request.CheckSignature() != nil || request.Subject.CommonName != "127.0.0.1" ||
		len(request.IPAddresses) != 1 || !request.IPAddresses[0].Equal(net.IPv4(127, 0, 0, 1)) ||
		len(request.DNSNames) != 0 || len(request.EmailAddresses) != 0 || len(request.URIs) != 0 {
		return nil, errors.New("out-of-scope fixture CSR")
	}
	public, ok := request.PublicKey.(*ecdsa.PublicKey)
	if !ok || public.Curve != elliptic.P256() {
		return nil, errors.New("invalid fixture CSR key")
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(16), IPAddresses: request.IPAddresses,
		Subject:   pkix.Name{CommonName: request.Subject.CommonName},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	return x509.CreateCertificate(rand.Reader, template, issuer.cert, public, issuer.key)
}

func readSmall(dir, name string) ([]byte, error) {
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() <= 0 || info.Size() > 64<<10 {
		return nil, errors.New("invalid fixture input")
	}
	return os.ReadFile(path)
}

func fixturePins(dir string) (map[string][sha256.Size]byte, error) {
	pinData, err := readSmall(dir, "fixture-pins.json")
	if err != nil {
		return nil, err
	}
	var pins map[string][sha256.Size]byte
	if err = json.Unmarshal(pinData, &pins); err != nil {
		return nil, err
	}
	return pins, nil
}

func trustFor(dir, anchorName, crlName, expectedName string) (trustSnapshot, *x509.CertPool, error) {
	var trust trustSnapshot
	pins, err := fixturePins(dir)
	if err != nil {
		return trust, nil, err
	}
	anchor, err := readSmall(dir, anchorName)
	if err != nil {
		return trust, nil, err
	}
	crl, err := readSmall(dir, crlName)
	if err != nil {
		return trust, nil, err
	}
	trust = trustSnapshot{endpoint: expectedName, anchor: pinnedDER{der: anchor, digest: pins[anchorName]},
		issuerCRLs: []pinnedDER{{der: crl, digest: pins[crlName]}}}
	if !trust.anchor.matches(maxCertDER) || !trust.issuerCRLs[0].matches(maxCRLDER) {
		return trust, nil, errors.New("invalid fixture trust pins")
	}
	ca, err := x509.ParseCertificate(anchor)
	if err != nil {
		return trust, nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return trust, roots, nil
}

type labCase struct {
	target, ca, crl, host, client string
	minVersion                    uint16
	noCredentials, wrongPassword  bool
}

func selectCase(name string) (labCase, bool) {
	c := labCase{target: serverAddr, ca: "server-ca.der", crl: "current.crl", host: serverName, client: "client",
		minVersion: tls.VersionTLS13}
	switch name {
	case "pass":
	case "fail":
		c.wrongPassword = true
	case "wrong-server-ca":
		c.ca, c.noCredentials = "rogue-ca.der", true
	case "wrong-server-san":
		c.host, c.noCredentials = "wrong.fixture.invalid", true
	case "revoked-server":
		c.crl, c.noCredentials = "revoked.crl", true
	case "no-client-certificate":
		c.client, c.noCredentials = "", true
	case "wrong-client-ca":
		c.client, c.noCredentials = "rogue", true
	case "marker-client-control":
		c.client = "marked-client"
	case "marker-revoked-client":
		c.client, c.noCredentials = "marked-client", true
	case "unlisted-client-after-signed-crl":
	case "refused":
		c.target, c.noCredentials = closedAddr, true
	case "timed-out":
		c.target, c.noCredentials = stallAddr, true
	case "tls12-denied":
		c.minVersion, c.noCredentials = tls.VersionTLS12, true
	case "blocked-endpoint":
		c.target, c.noCredentials = "192.0.2.9:1300", true
	case "blocked-plaintext-port":
		c.target, c.noCredentials = "127.0.0.1:49", true
	default:
		return labCase{}, false
	}
	return c, true
}

func classifyNetwork(err error) string {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "connection-refused"
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		return "timeout"
	}
	var verification *tls.CertificateVerificationError
	if errors.Is(err, errPeerRevoked) {
		return "server-revoked"
	}
	if errors.As(err, &verification) {
		return "server-untrusted"
	}
	return "transport-denied"
}

func exchange(conn *tls.Conn, password []byte) string {
	var session [4]byte
	if _, err := rand.Read(session[:]); err != nil {
		return "local-error"
	}
	sessionID := binary.BigEndian.Uint32(session[:])
	start, err := encodePAPStart(sessionID, []byte(labUser), password)
	if err != nil {
		return "local-error"
	}
	defer clear(start)
	if _, err = io.Copy(conn, bytes.NewReader(start)); err != nil {
		return "request-denied"
	}
	var header [headerSize]byte
	if _, err = io.ReadFull(conn, header[:]); err != nil {
		return "reply-unavailable"
	}
	size, err := papReplyBodyLength(sessionID, header[:])
	if err != nil {
		return "protocol-denied"
	}
	body := make([]byte, size)
	defer clear(body)
	if _, err = io.ReadFull(conn, body); err != nil {
		return "reply-unavailable"
	}
	outcome, err := decodePAPReply(sessionID, header[:], body)
	if err != nil {
		return "protocol-denied"
	}
	switch outcome {
	case papPass:
		return "pap-pass"
	case papFail:
		return "pap-fail"
	case papProviderError:
		return "pap-provider-error"
	default:
		return "protocol-denied"
	}
}

func fixtureTLSConfig(c labCase, trust trustSnapshot, roots *x509.CertPool) *tls.Config {
	return &tls.Config{RootCAs: roots, ServerName: c.host, MinVersion: c.minVersion, MaxVersion: c.minVersion,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.Version != tls.VersionTLS13 && c.minVersion == tls.VersionTLS13 {
				return errPeerPath
			}
			presented := make([][]byte, 0, len(cs.PeerCertificates))
			for _, cert := range cs.PeerCertificates {
				presented = append(presented, cert.Raw)
			}
			return trust.verifyServer(presented, time.Now())
		},
	}
}

func runCase(dir string, c labCase) string {
	if !approvedAddress(c.target) {
		return "destination-denied"
	}
	trust, roots, err := trustFor(dir, c.ca, c.crl, c.host)
	if err != nil {
		return "local-error"
	}
	config := fixtureTLSConfig(c, trust, roots)
	if c.client != "" {
		chain, err := readSmall(dir, c.client+".pem")
		if err != nil {
			return "local-error"
		}
		key, err := readSmall(dir, c.client+".key")
		if err != nil {
			return "local-error"
		}
		defer clear(key)
		pair, err := tls.X509KeyPair(chain, key)
		if err != nil {
			return "local-error"
		}
		if c.client == "rogue" {
			// Offer the wrong issuer even when it was absent from the peer's
			// acceptable CA hints so this case exercises actual validation.
			config.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
				return &pair, nil
			}
		} else {
			config.Certificates = []tls.Certificate{pair}
		}
	}
	budget := 3 * time.Second
	if c.target == stallAddr {
		budget = time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	socket, err := (&net.Dialer{}).DialContext(ctx, "tcp4", c.target)
	if err != nil {
		return classifyNetwork(err)
	}
	deadline, _ := ctx.Deadline()
	if err = socket.SetDeadline(deadline); err != nil {
		socket.Close()
		return "local-error"
	}
	conn := tls.Client(socket, config)
	defer conn.Close()
	if err = conn.HandshakeContext(ctx); err != nil {
		return classifyNetwork(err)
	}
	if c.noCredentials {
		// The server can reject the client identity just after our TLS
		// handshake returns. Observe the close without sending PAP.
		if c.client == "" || c.client == "rogue" || c.client == "marked-client" {
			var probe [1]byte
			if _, err = conn.Read(probe[:]); err != nil {
				return classifyNetwork(err)
			}
		}
		return "unexpected-handshake"
	}
	password, err := readSmall(dir, "fixture-password")
	if err != nil {
		return "local-error"
	}
	defer clear(password)
	if c.wrongPassword {
		password[0] = 'x'
	}
	return exchange(conn, password)
}

func main() {
	if len(os.Args) != 3 || !restrictedProcess() {
		fmt.Fprintln(os.Stderr, "TACACS_LAB_ISOLATION_REQUIRED")
		os.Exit(2)
	}
	dir := os.Args[1]
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		fmt.Fprintln(os.Stderr, "TACACS_LAB PRIVATE_INPUT_REQUIRED")
		os.Exit(2)
	}
	if os.Args[2] == "provision" || os.Args[2] == "provision-manager" {
		if err := provision(dir, os.Args[2] == "provision-manager"); err != nil {
			fmt.Fprintln(os.Stderr, "TACACS_LAB_PROVISION_FAILED")
			os.Exit(1)
		}
		return
	}
	if input, ok := revocationInputs[os.Args[2]]; ok {
		fmt.Println(importFixtureClientCRL(dir, input, time.Now()))
		return
	}
	if os.Args[2] == "prove-fixture-receipt" {
		if !proveFixtureReceipt(dir) {
			fmt.Println("receipt-control-unproven")
			return
		}
		fmt.Println("single-receipt-reoffered-full-reauthentication-proven")
		return
	}
	c, ok := selectCase(os.Args[2])
	if !ok {
		fmt.Fprintln(os.Stderr, "TACACS_LAB_CASE_INVALID")
		os.Exit(2)
	}
	fmt.Println(runCase(dir, c))
}
