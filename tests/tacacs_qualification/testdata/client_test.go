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
	"encoding/pem"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestManagerFixtureIssuesOnlyForItsApprovedRequest(t *testing.T) {
	now := time.Now().UTC()
	issuer, err := newIdentity(2, "Ephemeral Manager fixture issuer", nil, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	request := &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "127.0.0.1"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	requestPEM := func() []byte {
		t.Helper()
		der, err := x509.CreateCertificateRequest(rand.Reader, request, key)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	}
	raw, err := issueManagerFixtureCertificate(requestPEM(), issuer, now)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(raw)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(leaf.RawSubjectPublicKeyInfo, publicKey) || leaf.SerialNumber.Int64() != 16 ||
		leaf.Subject.CommonName != "127.0.0.1" ||
		leaf.KeyUsage != x509.KeyUsageDigitalSignature || len(leaf.ExtKeyUsage) != 1 ||
		leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Fatal("issued fixture leaf broadened or changed the approved client identity")
	}
	roots := x509.NewCertPool()
	roots.AddCert(issuer.cert)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, CurrentTime: now, DNSName: "127.0.0.1",
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatal(err)
	}
	request.DNSNames = []string{"unapproved.fixture.invalid"}
	if denied, err := issueManagerFixtureCertificate(requestPEM(), issuer, now); err == nil || len(denied) != 0 {
		t.Fatal("fixture signed an unapproved extra name")
	}
	request.DNSNames = nil
	request.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 2)}
	if denied, err := issueManagerFixtureCertificate(requestPEM(), issuer, now); err == nil || len(denied) != 0 {
		t.Fatal("fixture signed an unapproved IP")
	}
}

func TestFixtureReceiptOfferRecognizesTheExactIdentity(t *testing.T) {
	ticket := bytes.Repeat([]byte{0xc5}, 32)
	vector := func(data []byte) []byte {
		return append(binary.BigEndian.AppendUint16(nil, uint16(len(data))), data...)
	}
	identity := append(vector(ticket), make([]byte, 4)...) // obfuscated_ticket_age
	binder := append([]byte{32}, bytes.Repeat([]byte{0xa3}, 32)...)
	psk := append(vector(identity), vector(binder)...)
	extensions := append([]byte{0, 41}, vector(psk)...)
	body := append(make([]byte, 34), 0, 0, 2, 0x13, 1, 1, 0) // session, cipher suites, compression
	body = append(body, vector(extensions)...)
	hello := append([]byte{1, 0, 0, byte(len(body))}, body...)
	record := append([]byte{22, 3, 3}, vector(hello)...)

	if !offeredFixtureTicket(record, ticket) {
		t.Fatal("the offered ticket identity was missed")
	}
	for _, bad := range [][]byte{nil, record[:4], record[:len(record)-1]} {
		if offeredFixtureTicket(bad, ticket) {
			t.Fatal("a truncated TLS record proved a ticket offer")
		}
	}
	if offeredFixtureTicket(record, binder[1:]) || offeredFixtureTicket(record, []byte{0xc5}) {
		t.Fatal("bytes outside the exact PSK identity proved a ticket offer")
	}
}

func TestFixtureOfferWitnessSeesGoReofferWithFullClientAuthentication(t *testing.T) {
	now := time.Now()
	ca, err := newIdentity(1, "Test fixture CA", nil, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	server, err := newIdentity(2, serverName, &ca, x509.ExtKeyUsageServerAuth, now)
	if err != nil {
		t.Fatal(err)
	}
	client, err := newIdentity(3, "memory fixture client", &ca, x509.ExtKeyUsageClientAuth, now)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	config := &tls.Config{ServerName: serverName, RootCAs: pool, MinVersion: tls.VersionTLS13}
	serverConfig := &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool,
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{server.der}, PrivateKey: server.key}}}
	pair := &tls.Certificate{Certificate: [][]byte{client.der}, PrivateKey: client.key}
	round := func(cache *receiptCache, ticket []byte) (bool, bool) {
		t.Helper()
		clientConfig := config.Clone()
		clientConfig.ClientSessionCache = cache
		requested := false
		clientConfig.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			requested = true
			return pair, nil
		}
		left, right := net.Pipe()
		defer left.Close()
		defer right.Close()
		for _, pipe := range []net.Conn{left, right} {
			if err := pipe.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() {
			_, err := tls.Server(right, serverConfig).Write([]byte{1})
			done <- err
		}()
		witness := &receiptOfferConn{Conn: left, ticket: ticket}
		conn := tls.Client(witness, clientConfig)
		var marker [1]byte
		if _, err := io.ReadFull(conn, marker[:]); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		return witness.offered, requested && !conn.ConnectionState().DidResume
	}
	first := &receiptCache{}
	_, fresh := round(first, nil)
	if !fresh || first.received == nil {
		t.Fatal("the authorized client did not receive a session ticket")
	}
	ticket, _, err := first.received.ResumptionState()
	if err != nil || len(ticket) == 0 {
		t.Fatal("the received ticket is unavailable for re-offer")
	}
	offeredToServer := false
	serverConfig = serverConfig.Clone()
	serverConfig.UnwrapSession = func(identity []byte, _ tls.ConnectionState) (*tls.SessionState, error) {
		offeredToServer = bytes.Equal(identity, ticket)
		return nil, nil
	}
	seen, fresh := round(&receiptCache{offered: first.received}, ticket)
	if !seen || !offeredToServer || !fresh {
		t.Fatal("the fresh Go connection did not offer the exact ticket and reauthenticate")
	}
}

func TestDestinationAllowlist(t *testing.T) {
	for _, permitted := range []string{serverAddr, stallAddr, closedAddr} {
		if !approvedAddress(permitted) {
			t.Fatal("fixed private endpoint refused")
		}
	}
	for _, denied := range []string{"127.0.0.1:49", "127.0.0.2:1300", "0.0.0.0:1300", "192.0.2.9:1300", "aaa.fixture.invalid:1300", "[::1]:1300", "127.0.0.1:443"} {
		if approvedAddress(denied) {
			t.Fatal("endpoint outside the fixture allowlist")
		}
	}
}

func TestMutualTLSAndRevocationOverInMemoryPipe(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	create := func(serial int64, label string, issuer *identity, usage x509.ExtKeyUsage) identity {
		t.Helper()
		id, err := newIdentity(serial, label, issuer, usage, now)
		if err != nil {
			t.Fatal("synthetic identity creation failed")
		}
		return id
	}
	serverCA := create(1, "Ephemeral memory server CA", nil, 0)
	clientCA := create(2, "Ephemeral memory client CA", nil, 0)
	serverID := create(3, serverName, &serverCA, x509.ExtKeyUsageServerAuth)
	clientID := create(4, "fixture-memory-client", &clientCA, x509.ExtKeyUsageClientAuth)
	parentRoots, clientRoots := x509.NewCertPool(), x509.NewCertPool()
	parentRoots.AddCert(serverCA.cert)
	clientRoots.AddCert(clientCA.cert)
	server := &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs: clientRoots, Certificates: []tls.Certificate{{Certificate: [][]byte{serverID.der}, PrivateKey: serverID.key}}}
	for _, revoked := range []bool{false, true} {
		var listed *identity
		if revoked {
			listed = &serverID
		}
		crl, err := createList(serverCA, nil, now)
		if listed != nil {
			crl, err = createList(serverCA, listed.cert.SerialNumber, now)
		}
		if err != nil {
			t.Fatal("synthetic CRL creation failed")
		}
		pinned := func(data []byte) pinnedDER { return pinnedDER{der: data, digest: sha256.Sum256(data)} }
		config := fixtureTLSConfig(labCase{host: serverName, minVersion: tls.VersionTLS13}, trustSnapshot{
			endpoint: serverName, anchor: pinned(serverCA.der), issuerCRLs: []pinnedDER{pinned(crl)},
		}, parentRoots)
		config.Certificates = []tls.Certificate{{Certificate: [][]byte{clientID.der}, PrivateKey: clientID.key}}
		a, b := net.Pipe()
		if err := a.SetDeadline(now.Add(5 * time.Second)); err != nil {
			t.Fatal("pipe deadline unavailable")
		}
		if err := b.SetDeadline(now.Add(5 * time.Second)); err != nil {
			t.Fatal("pipe deadline unavailable")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		worker := make(chan error, 1)
		go func() { worker <- tls.Server(b, server).HandshakeContext(ctx) }()
		client := tls.Client(a, config)
		err = client.HandshakeContext(ctx)
		serverErr := <-worker
		cancel()
		_ = a.Close()
		_ = b.Close()
		if revoked {
			if !errors.Is(err, errPeerRevoked) || classifyNetwork(err) != "server-revoked" || serverErr == nil {
				t.Fatal("CRL did not deny the in-memory TLS handshake")
			}
		} else if err != nil || serverErr != nil || client.ConnectionState().Version != tls.VersionTLS13 {
			t.Fatal("verified mTLS 1.3 did not complete on the in-memory pipe")
		}
	}
}

func TestFixtureMarkerUsesDirectIssuerAndExactSerial(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	issuer, err := newIdentity(2, "Ephemeral marker issuer", nil, 0, now)
	if err != nil {
		t.Fatal("synthetic issuer creation failed")
	}
	leaf, err := newIdentity(15, "fixture-marked-client", &issuer, x509.ExtKeyUsageClientAuth, now)
	if err != nil {
		t.Fatal("synthetic client identity creation failed")
	}
	got, err := revocationMarkerPath(leaf.cert, issuer.cert)
	if err != nil || got != hex.EncodeToString(issuer.cert.SubjectKeyId)+"/0f" {
		t.Fatal("marker does not match native issuer AKI and serial encoding")
	}
	unbound := *leaf.cert
	unbound.AuthorityKeyId = nil
	if _, err := revocationMarkerPath(&unbound, issuer.cert); err == nil {
		t.Fatal("marker accepted a missing issuer key identifier")
	}
	control, ok := selectCase("marker-client-control")
	revoked, denied := selectCase("marker-revoked-client")
	if !ok || !denied || control.client != "marked-client" || revoked.client != control.client ||
		control.noCredentials || !revoked.noCredentials {
		t.Fatal("marker matrix did not bind both sides to the same client or suppress PAP on rejection")
	}
}

func TestFullSignedClientListAuthorizesOnlyExactRevocation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	issuer, err := newIdentity(2, "Ephemeral marker signer", nil, 0, now)
	if err != nil {
		t.Fatal("synthetic issuer creation failed")
	}
	foreign, err := newIdentity(3, "Ephemeral foreign signer", nil, 0, now)
	if err != nil {
		t.Fatal("foreign signer creation failed")
	}
	client, err := newIdentity(15, "fixture-marked-client", &issuer, x509.ExtKeyUsageClientAuth, now)
	if err != nil {
		t.Fatal("synthetic client creation failed")
	}
	lists, err := fixtureClientLists(issuer, foreign, client.cert.SerialNumber, now)
	if err != nil {
		t.Fatal("synthetic client lists failed")
	}
	pin := func(der []byte) pinnedDER { return pinnedDER{der: der, digest: sha256.Sum256(der)} }
	ca, leaf := pin(issuer.der), pin(client.der)
	for _, input := range []string{"client-missing.crl", "client-stale.crl", "client-foreign.crl", "client-tampered.crl"} {
		t.Run(input, func(t *testing.T) {
			if marker, err := fixtureClientMarker(ca, leaf, pin(lists[input]), now); err == nil || marker != "" {
				t.Fatal("unverified CRL authorized a native marker")
			}
		})
	}
	if marker, err := fixtureClientMarker(ca, leaf, pin(lists["client-clear.crl"]), now); err != nil || marker != "" {
		t.Fatal("valid clear list did not preserve an empty marker set")
	}
	signed := pin(lists["client-revoked.crl"])
	want := hex.EncodeToString(issuer.cert.SubjectKeyId) + "/0f"
	if marker, err := fixtureClientMarker(ca, leaf, signed, now); err != nil || marker != want {
		t.Fatal("signed list did not bind to the exact revoked client")
	}
	changed := pin(lists["client-revoked.crl"])
	changed.digest[0] ^= 1
	if marker, err := fixtureClientMarker(ca, leaf, changed, now); err == nil || marker != "" {
		t.Fatal("signed list with a mismatched pin authorized a marker")
	}
	if marker, err := fixtureClientMarker(pin(foreign.der), leaf, signed, now); err == nil || marker != "" {
		t.Fatal("signed list lost its exact trusted issuer binding")
	}
}
