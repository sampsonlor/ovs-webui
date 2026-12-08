//go:build linux

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
)

const (
	fixturePAPClosedConnection = "synthetic-close-after-request"
	fixturePAPWithheldReply    = "synthetic-withhold-after-request"
)

func verifyTACACSLoginTrialFixture(t *testing.T, dir string, clientAdmission approvedTACACSFile, run func(int, io.Reader, ...string) []byte, withManagerGuard func(func(*sqlite.Store))) {
	t.Helper()
	const user = "synthetic-provider-account"
	const password = "synthetic-approval-trial"
	peerTrust, withheldTrust, serverTLS := reviewedTACACSTrialFixtureServer(t, dir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var requests, handshakes, acceptedConnections atomic.Int32
	withheldClosed := make(chan int, 1)
	serverTLS.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		handshakes.Add(1)
		return nil, nil
	}
	go func() {
		defer close(done)
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			acceptedConnections.Add(1)
			_ = raw.SetDeadline(time.Now().Add(2 * time.Second))
			conn := tls.Server(raw, serverTLS)
			if conn.Handshake() == nil {
				replyToFixtureLogin(conn, user, password, &requests, withheldClosed)
			}
			_ = raw.Close()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	trial := approvedTACACSLiveTLS{
		Format: tacacsPAPTrialFormat, Destination: listener.Addr().String(),
		ServerTrust: peerTrust, ClientAdmission: clientAdmission, TrialPrincipal: user,
	}
	manifest := writeTACACSTrialFixtureFile(t, dir, "login-trial.json", encodeTACACSTrialFixture(t, trial))
	withheldTrials := make([]withheldTACACSTrial, 0, len(withheldTrust))
	for _, review := range withheldTrust {
		raw := run(1, nil, "--"+inspectTACACSTrustFlag, review.file.Path, "--"+tacacsTrustPinFlag, review.file.SHA256)
		expectTACACSFixtureReport(t, raw, "staged-tacacs-server-trust", "withheld", review.reason)
		changed := trial
		changed.ServerTrust = review.file
		file := writeTACACSTrialFixtureFile(t, dir, review.name+"-trial.json", encodeTACACSTrialFixture(t, changed))
		withheldTrials = append(withheldTrials, withheldTACACSTrial{review.name, changed, file})
	}
	checkTrial := verifyTACACSReadinessFixture(t, dir, trial, manifest, withheldTrials, run, withManagerGuard)
	if acceptedConnections.Load() != 0 || handshakes.Load() != 0 || requests.Load() != 0 {
		t.Fatal("offline cutover readiness reached the provider fixture")
	}
	for _, withheld := range withheldTrials {
		file := withheld.file
		raw := run(1, strings.NewReader(password+"\n"), "--"+qualifyTACACSPAPFlag, file.Path, "--"+tacacsLiveTLSPinFlag, file.SHA256)
		expectTACACSFixtureReport(t, raw, "tacacs-provider-login-trial", "withheld", "TACACS_LIVE_SERVER_TRUST_UNPROVEN")
		if acceptedConnections.Load() != 0 || handshakes.Load() != 0 || requests.Load() != 0 {
			t.Fatalf("PAP trial reached the provider with %s trust", withheld.name)
		}
	}
	args := []string{"--qualify-tacacs-login", manifest.Path, "--tacacs-live-tls-sha256", manifest.SHA256}
	for _, tc := range []struct {
		input, status, reason string
		exit                  int
		requests, handshakes  int32
	}{
		{password + "\n", "accepted", "TACACS_PAP_TRIAL_ACCEPTED", 0, 1, 4},
		{"synthetic-wrong-password\n", "rejected", "TACACS_PAP_TRIAL_REJECTED", 1, 2, 8},
		{fixturePAPClosedConnection + "\n", "withheld", "TACACS_PAP_TRIAL_UNAVAILABLE", 1, 3, 12},
		{fixturePAPWithheldReply + "\n", "withheld", "TACACS_PAP_TRIAL_TIMED_OUT", 1, 4, 16},
		{"synthetic-extra\nline\n", "withheld", "TACACS_PAP_TRIAL_INVALID_INPUT", 1, 4, 16},
	} {
		raw := run(tc.exit, strings.NewReader(tc.input), args...)
		expectTACACSFixtureReport(t, raw, "tacacs-provider-login-trial", tc.status, tc.reason)
		checkTrial(tc.status == "accepted")
		if requests.Load() != tc.requests || handshakes.Load() != tc.handshakes || acceptedConnections.Load() != tc.handshakes {
			t.Fatalf("provider trial reported %q with %d exchanges, %d handshakes and %d connections", tc.reason,
				requests.Load(), handshakes.Load(), acceptedConnections.Load())
		}
		if tc.reason == "TACACS_PAP_TRIAL_TIMED_OUT" {
			select {
			case n := <-withheldClosed:
				if n != 0 {
					t.Fatal("the Manager sent extra data on the timed-out PAP connection")
				}
			case <-time.After(time.Second):
				t.Fatal("the Manager did not close the timed-out PAP connection")
			}
		}
	}
	t.Log("isolated Manager CLI withheld revoked or stale peer trust before any socket and distinguished PAP rejection, transport loss and reply timeout with the valid profile")
}

func expectTACACSFixtureReport(t *testing.T, raw []byte, scope, status, reason string) {
	t.Helper()
	var report map[string]string
	if json.Unmarshal(raw, &report) != nil || len(report) != 3 ||
		report["scope"] != scope || report["status"] != status || report["reason"] != reason {
		t.Fatalf("expected redacted Manager report %s/%s/%s, got %q/%q/%q",
			scope, status, reason, report["scope"], report["status"], report["reason"])
	}
}

func replyToFixtureLogin(conn *tls.Conn, user, password string, requests *atomic.Int32, withheldClosed chan<- int) {
	const headerBytes, minimumStart = 12, 8
	var header [headerBytes]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return
	}
	length := binary.BigEndian.Uint32(header[8:])
	if length < minimumStart || length > 1024 || conn.ConnectionState().DidResume {
		return
	}
	body := make([]byte, length)
	defer clear(body)
	if _, err := io.ReadFull(conn, body); err != nil ||
		!bytes.Equal(header[:4], []byte{0xc1, 1, 1, 1}) ||
		!bytes.Equal(body[:4], []byte{1, 1, 2, 1}) ||
		minimumStart+int(body[4])+int(body[5])+int(body[6])+int(body[7]) != len(body) ||
		string(body[minimumStart:minimumStart+int(body[4])]) != user {
		return
	}
	credential := body[len(body)-int(body[7]):]
	requests.Add(1)
	switch {
	case bytes.Equal(credential, []byte(fixturePAPClosedConnection)):
		return
	case bytes.Equal(credential, []byte(fixturePAPWithheldReply)):
		// Keep the transport open past the Manager's four-second PAP deadline.
		if conn.SetReadDeadline(time.Now().Add(6*time.Second)) != nil {
			withheldClosed <- -1
			return
		}
		var extra [1]byte
		n, _ := conn.Read(extra[:])
		withheldClosed <- n
		return
	}
	var reply [headerBytes + 6]byte
	copy(reply[:], header[:])
	reply[2] = 2
	binary.BigEndian.PutUint32(reply[8:12], 6)
	reply[headerBytes] = 0x02
	if bytes.Equal(credential, []byte(password)) {
		reply[headerBytes] = 0x01
	}
	_, _ = conn.Write(reply[:])
}

type withheldTACACSTrust struct {
	name, reason string
	file         approvedTACACSFile
}

type withheldTACACSTrial struct {
	name    string
	profile approvedTACACSLiveTLS
	file    approvedTACACSFile
}

func reviewedTACACSTrialFixtureServer(t *testing.T, dir string) (approvedTACACSFile, []withheldTACACSTrust, *tls.Config) {
	t.Helper()
	now := time.Now()
	const name = "provider.example.test"
	caPublic, caKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{
		SerialNumber: big.NewInt(10), Subject: pkix.Name{CommonName: "synthetic trial CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, SubjectKeyId: []byte{4, 5, 6},
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, caPublic, caKey)
	if err != nil {
		t.Fatal(err)
	}
	serverPublic, serverKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(11), DNSNames: []string{name},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, root, serverPublic, caKey)
	if err != nil {
		t.Fatal(err)
	}
	clientAnchorDER, err := os.ReadFile(filepath.Join(dir, "issuer.der"))
	if err != nil {
		t.Fatal(err)
	}
	clientAnchor, err := x509.ParseCertificate(clientAnchorDER)
	if err != nil {
		t.Fatal(err)
	}
	clientRoots := x509.NewCertPool()
	clientRoots.AddCert(clientAnchor)
	trust := approvedTACACSTrust{
		Format: tacacsTrustFormat, PeerName: name,
		Anchor: writeTACACSTrialFixtureFile(t, dir, "server-ca.der", rootDER),
		Chain:  []approvedTACACSFile{writeTACACSTrialFixtureFile(t, dir, "server.der", leafDER)},
	}
	writeTrust := func(name string, list *x509.RevocationList) approvedTACACSFile {
		t.Helper()
		crl, err := x509.CreateRevocationList(rand.Reader, list, root, caKey)
		if err != nil {
			t.Fatal(err)
		}
		trust.CRLs = []approvedTACACSFile{writeTACACSTrialFixtureFile(t, dir, name+"-crl.der", crl)}
		return writeTACACSTrialFixtureFile(t, dir, name+"-server-trust.json", encodeTACACSTrialFixture(t, trust))
	}
	current := writeTrust("current", &x509.RevocationList{
		Number: big.NewInt(1), ThisUpdate: now.Add(-time.Minute), NextUpdate: now.Add(time.Hour),
	})
	revoked := writeTrust("revoked", &x509.RevocationList{
		Number: big.NewInt(2), ThisUpdate: now.Add(-time.Minute), NextUpdate: now.Add(time.Hour),
		RevokedCertificateEntries: []x509.RevocationListEntry{{
			SerialNumber: leaf.SerialNumber, RevocationTime: now.Add(-2 * time.Minute), ReasonCode: 1,
		}},
	})
	stale := writeTrust("stale", &x509.RevocationList{
		Number: big.NewInt(3), ThisUpdate: now.Add(-30 * time.Minute), NextUpdate: now.Add(-10 * time.Minute),
	})
	return current, []withheldTACACSTrust{
		{"revoked", "TACACS_PEER_REVOKED", revoked},
		{"stale", "TACACS_REVOCATION_UNVERIFIED", stale},
	}, &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs: clientRoots, Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: serverKey}},
	}
}

func encodeTACACSTrialFixture(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeTACACSTrialFixtureFile(t *testing.T, dir, name string, raw []byte) approvedTACACSFile {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	return approvedTACACSFile{Path: path, SHA256: hex.EncodeToString(digest[:])}
}
