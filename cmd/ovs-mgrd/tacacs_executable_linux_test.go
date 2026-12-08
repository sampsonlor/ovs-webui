//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/buildinfo"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/secret"
)

// TestHostedOfflineTACACSExecutable runs the real Manager command under root
// with one newly initialized disposable database and separate private keys.
func TestHostedOfflineTACACSExecutable(t *testing.T) {
	binary := os.Getenv("OVS_MGRD_OFFLINE_CLI_TEST_BINARY")
	if binary == "" {
		t.Skip("requires the isolated native CLI fixture")
	}
	if os.Geteuid() != 0 || !filepath.IsAbs(binary) {
		t.Fatal("the native fixture requires root and an absolute Manager executable path")
	}
	dir, err := os.MkdirTemp("/var/lib", "ovs-tacacs-cli-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ctx := t.Context()
	database := filepath.Join(dir, "manager.db")
	opts := sqlite.Options{Path: database, Kind: repository.Manager, SoftwareVersion: buildinfo.SoftwareVersion()}
	runInput := func(exit int, input io.Reader, args ...string) []byte {
		t.Helper()
		options := args
		if args[0] != "--"+inspectTACACSTrustFlag {
			options = append([]string{"--database", database}, args...)
		}
		cmd := exec.CommandContext(ctx, binary, options...)
		cmd.Dir = dir
		cmd.Stdin = input
		out, err := cmd.Output()
		var exited *exec.ExitError
		if exit == 0 && err != nil || exit != 0 && (!errors.As(err, &exited) || exited.ExitCode() != exit) {
			t.Fatalf("%s returned an unexpected status, expected %d: %v", args[0], exit, err)
		}
		return out
	}
	run := func(exit int, args ...string) []byte {
		t.Helper()
		return runInput(exit, nil, args...)
	}
	withManagerGuard := func(fn func(*sqlite.Store)) {
		t.Helper()
		db, err := sqlite.OpenCurrentSchema(ctx, opts)
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		defer db.Close()
		fn(db)
	}
	envelope := func() []byte {
		t.Helper()
		var out []byte
		withManagerGuard(func(db *sqlite.Store) {
			if err := db.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
				return q.QueryRowContext(ctx, "SELECT envelope FROM secret_records WHERE partition=? AND purpose=?",
					secret.Privileged, "tacacs-client-certificate-request").Scan(&out)
			}); err != nil {
				t.Fatal(err)
			}
		})
		return out
	}
	report := func(raw []byte, status, reason string) {
		t.Helper()
		var result struct {
			Scope, Status, Reason string
		}
		if err := json.Unmarshal(raw, &result); err != nil || result.Scope != "staged-tacacs-client-certificate" ||
			result.Status != status || result.Reason != reason {
			t.Fatalf("unexpected redacted status %q/%q: %v", result.Status, result.Reason, err)
		}
	}

	run(0, "--init-database")
	run(0, "--init-secret-store")
	const identity = "switch.example.test"
	prepare := []string{"--prepare-tacacs-client-csr", identity}
	withManagerGuard(func(_ *sqlite.Store) {
		if len(run(1, prepare...)) != 0 {
			t.Fatal("prepare emitted a CSR while the Manager guard was held")
		}
	})
	public := run(0, prepare...)
	block, rest := pem.Decode(public)
	if block == nil || block.Type != "CERTIFICATE REQUEST" || len(rest) != 0 {
		t.Fatal("prepare did not output exactly one public PEM CSR")
	}
	req, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || req.CheckSignature() != nil || len(req.DNSNames) != 1 || req.DNSNames[0] != identity {
		t.Fatal("invalid client CSR identity or signature", err)
	}
	prepared := envelope()
	if again := run(0, prepare...); !bytes.Equal(public, again) || !bytes.Equal(prepared, envelope()) {
		t.Fatal("prepare retry changed the CSR or encrypted key")
	}
	manifest, renewedManifest, revokedManifest := issuedTACACSFixtureManifests(t, dir, identity, req)
	admit := []string{"--admit-tacacs-client-certificate", manifest.Path, "--tacacs-client-certificate-sha256", manifest.SHA256}
	withManagerGuard(func(_ *sqlite.Store) {
		report(run(1, admit...), "withheld", "TACACS_CLIENT_ADMISSION_UNAVAILABLE")
	})
	if !bytes.Equal(prepared, envelope()) {
		t.Fatal("blocked admission changed the encrypted record")
	}
	report(run(0, admit...), "admitted", "TACACS_CLIENT_CERTIFICATE_ADMITTED")
	admitted := envelope()
	if bytes.Equal(prepared, admitted) {
		t.Fatal("admission did not commit to the encrypted record")
	}
	report(run(0, admit...), "admitted", "TACACS_CLIENT_CERTIFICATE_ADMITTED")
	if !bytes.Equal(admitted, envelope()) || !bytes.Equal(public, run(0, prepare...)) {
		t.Fatal("admission replay changed the encrypted record or retained CSR")
	}
	verifyTACACSLoginTrialFixture(t, dir, manifest, runInput, withManagerGuard)
	if !bytes.Equal(admitted, envelope()) {
		t.Fatal("provider trial changed the client secret")
	}
	refreshArgs := func(previous, next approvedTACACSFile) []string {
		return []string{"--refresh-tacacs-client-crls", next.Path, "--tacacs-client-certificate-sha256", next.SHA256,
			"--previous-tacacs-client-certificate", previous.Path, "--previous-tacacs-client-certificate-sha256", previous.SHA256}
	}
	refresh := refreshArgs(manifest, renewedManifest)
	withManagerGuard(func(_ *sqlite.Store) {
		report(run(1, refresh...), "withheld", "TACACS_CLIENT_ADMISSION_UNAVAILABLE")
	})
	if !bytes.Equal(admitted, envelope()) {
		t.Fatal("blocked refresh changed the encrypted record")
	}
	report(run(0, refresh...), "refreshed", "TACACS_CLIENT_CRLS_REFRESHED")
	refreshed := envelope()
	report(run(0, refresh...), "refreshed", "TACACS_CLIENT_CRLS_REFRESHED")
	report(run(1, admit...), "withheld", "TACACS_CLIENT_CERTIFICATE_ALREADY_ADMITTED")
	if bytes.Equal(admitted, refreshed) || !bytes.Equal(refreshed, envelope()) {
		t.Fatal("refresh did not commit once")
	}
	withdraw := refreshArgs(renewedManifest, revokedManifest)
	report(run(0, withdraw...), "revoked", "TACACS_CLIENT_CERTIFICATE_REVOKED")
	retired := envelope()
	report(run(0, withdraw...), "revoked", "TACACS_CLIENT_CERTIFICATE_REVOKED")
	report(run(1, admit...), "withheld", "TACACS_CLIENT_CERTIFICATE_REVOKED")
	if bytes.Equal(refreshed, retired) || !bytes.Equal(retired, envelope()) || !bytes.Equal(public, run(0, prepare...)) {
		t.Fatal("withdrawal did not commit once or changed the retained CSR")
	}
	withManagerGuard(func(db *sqlite.Store) {
		if err := db.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
			var grants int
			err := q.QueryRowContext(ctx, "SELECT count(*) FROM grants").Scan(&grants)
			if err == nil && grants != 0 {
				return errors.New("provider trial issued a Manager grant")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	})
	t.Log("isolated Manager CLI verified guarded CSR, admission, revocation advancement, withdrawal and exact replay")
}

func issuedTACACSFixtureManifests(t *testing.T, dir, identity string, req *x509.CertificateRequest) (approvedTACACSFile, approvedTACACSFile, approvedTACACSFile) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, raw []byte) approvedTACACSFile {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(raw)
		return approvedTACACSFile{Path: path, SHA256: hex.EncodeToString(digest[:])}
	}
	now := time.Now()
	root := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "synthetic offline CLI CA"},
		NotBefore: now.Add(-2 * time.Hour), NotAfter: now.Add(2 * time.Hour),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, BasicConstraintsValid: true, IsCA: true,
		SubjectKeyId: []byte{1, 2, 3},
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), DNSNames: []string{identity},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, leaf, root, req.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	anchor, cert := write("issuer.der", rootDER), write("client.der", certDER)
	writeManifest := func(name string, sequence int64, revoked bool) approvedTACACSFile {
		list := &x509.RevocationList{
			Number: big.NewInt(sequence), ThisUpdate: now.Add(-time.Minute), NextUpdate: now.Add(time.Hour),
		}
		if revoked {
			list.RevokedCertificateEntries = []x509.RevocationListEntry{{SerialNumber: leaf.SerialNumber, RevocationTime: list.ThisUpdate, ReasonCode: 1}}
		}
		crlDER, err := x509.CreateRevocationList(rand.Reader, list, root, key)
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := json.Marshal(approvedTACACSClientCertificate{
			Format: tacacsClientCertificateFormat, ClientName: identity,
			Anchor: anchor, Chain: []approvedTACACSFile{cert},
			CRLs: []approvedTACACSFile{write(name+"-crl.der", crlDER)},
		})
		if err != nil {
			t.Fatal(err)
		}
		return write(name+".json", manifest)
	}
	return writeManifest("client-admission", 1, false), writeManifest("client-renewed", 2, false), writeManifest("client-revoked", 3, true)
}
