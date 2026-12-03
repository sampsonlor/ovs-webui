//go:build linux

package secrets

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
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/secret"
	"github.com/sampsonlor/ovs-webui/internal/tacacstrustpreview"
)

func TestAdmissionSealsOnceIntoExistingManagerCSR(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	opts := sqlite.Options{Path: filepath.Join(root, "manager.db"), Kind: repository.Manager, SoftwareVersion: "admission-test"}
	if err := sqlite.Initialize(ctx, opts); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.OpenCurrentSchema(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ring, err := secret.NewRing(1, map[int][]byte{1: bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	store, err := New(ctx, db, secret.Privileged, ring)
	if err != nil {
		t.Fatal(err)
	}
	const identity = "switch.example.test"
	approval := tacacstrustpreview.ClientTrust{Identity: identity, ManifestSHA256: strings.Repeat("a", 64)}
	if err := store.AdmitTACACSClientCertificate(ctx, approval); !errors.Is(err, ErrTACACSClientRequestMissing) {
		t.Fatal("missing request did not get a distinct refusal", err)
	}
	csr, err := store.PrepareTACACSClientCSR(ctx, identity)
	if err != nil {
		t.Fatal(err)
	}
	readEnvelope := func() []byte {
		t.Helper()
		var envelope []byte
		if err := db.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
			return q.QueryRowContext(ctx, "SELECT envelope FROM secret_records WHERE partition=? AND id=?", secret.Privileged, tacacsClientID).Scan(&envelope)
		}); err != nil {
			t.Fatal(err)
		}
		return envelope
	}
	prepared := readEnvelope()
	if err := store.AdmitTACACSClientCertificate(ctx, approval); !errors.Is(err, tacacstrustpreview.ClientTrustUnavailable) {
		t.Fatal("missing pinned trust was accepted", err)
	}
	if !bytes.Equal(prepared, readEnvelope()) {
		t.Fatal("failed admission changed the original envelope")
	}
	approval = issueTACACSAdmissionFixture(t, approval, csr)
	if err := store.AdmitTACACSClientCertificate(ctx, approval); err != nil {
		t.Fatal("valid admission failed", err)
	}
	admitted := readEnvelope()
	if bytes.Equal(prepared, admitted) || bytes.Contains(admitted, approval.Chain[0].DER) {
		t.Fatal("issued certificate did not enter the encrypted record")
	}
	if err := store.AdmitTACACSClientCertificate(ctx, approval); err != nil || !bytes.Equal(admitted, readEnvelope()) {
		t.Fatal("exact replay changed the admitted envelope or was refused", err)
	}
	approval.ManifestSHA256 = strings.Repeat("b", 64)
	if err := store.AdmitTACACSClientCertificate(ctx, approval); !errors.Is(err, tacacstrustpreview.ClientAdmissionConflict) ||
		!bytes.Equal(admitted, readEnvelope()) {
		t.Fatal("changed approval altered an admitted certificate", err)
	}
	original, err := store.PrepareTACACSClientCSR(ctx, identity)
	if err != nil || !bytes.Equal(original, csr) {
		t.Fatal("could not recover original CSR after admission", err)
	}
}

func issueTACACSAdmissionFixture(t *testing.T, approval tacacstrustpreview.ClientTrust, csr []byte) tacacstrustpreview.ClientTrust {
	t.Helper()
	request, err := x509.ParseCertificateRequest(csr)
	if err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pin := func(der []byte) tacacstrustpreview.Material {
		digest := sha256.Sum256(der)
		return tacacstrustpreview.Material{DER: der, SHA256: hex.EncodeToString(digest[:])}
	}
	now := time.Now()
	root := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "synthetic test CA"},
		NotBefore: now.Add(-2 * time.Hour), NotAfter: now.Add(2 * time.Hour),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, BasicConstraintsValid: true, IsCA: true,
		SubjectKeyId: []byte{1, 2, 3},
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), DNSNames: []string{approval.Identity},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, root, request.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	crlDER, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number: big.NewInt(1), ThisUpdate: now.Add(-time.Minute), NextUpdate: now.Add(time.Hour),
	}, root, key)
	if err != nil {
		t.Fatal(err)
	}
	approval.Anchor = pin(rootDER)
	approval.Chain = []tacacstrustpreview.Material{pin(leafDER)}
	approval.CRLs = []tacacstrustpreview.Material{pin(crlDER)}
	return approval
}
