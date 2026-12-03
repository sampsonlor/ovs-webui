package tacacstrustpreview

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestClientCertificateAdmissionExactCSRAndFullIssuerCoverage(t *testing.T) {
	now := time.Date(2026, time.December, 3, 8, 0, 0, 0, time.UTC)
	const identity = "switch.example.test"
	csr, stored, err := NewClientRequest(identity)
	if err != nil {
		t.Fatal(err)
	}
	request, err := x509.ParseCertificateRequest(csr)
	if err != nil {
		t.Fatal(err)
	}
	root, rootKey := issueClientTestCA(t, now, 1, nil, nil)
	issuer, issuerKey := issueClientTestCA(t, now, 2, root, rootKey)
	leaf := func(key crypto.PublicKey, names []string, ekus []x509.ExtKeyUsage) Material {
		t.Helper()
		template := &x509.Certificate{
			SerialNumber: big.NewInt(3), DNSNames: names,
			NotBefore: now.Add(-2 * time.Hour), NotAfter: now.Add(2 * time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: ekus,
		}
		return admitTestPin(issueClientTestCertificate(t, template, issuer, key, issuerKey).Raw)
	}
	clientEKU := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	signed := leaf(request.PublicKey, []string{identity}, clientEKU)
	fresh := issueClientTestCRL(t, now, now.Add(time.Hour), issuer, issuerKey, nil)
	rootCRL := issueClientTestCRL(t, now, now.Add(time.Hour), root, rootKey, nil)
	approval := ClientTrust{
		Identity: identity, ManifestSHA256: strings.Repeat("a", 64), Anchor: admitTestPin(root.Raw),
		Chain: []Material{signed, admitTestPin(issuer.Raw)}, CRLs: []Material{fresh, rootCRL},
	}
	admitted, changed, err := AdmitClientCertificate(stored, approval, now)
	if err != nil || !changed {
		t.Fatal("valid certificate not admitted", err)
	}
	record, err := decodeClientRequest(admitted)
	if err != nil || record.Admission == nil || record.Admission.ManifestSHA256 != approval.ManifestSHA256 ||
		!bytes.Equal(record.Admission.Chain[0], signed.DER) {
		t.Fatal("admission did not retain the exact reviewed public certificate", err)
	}
	defer clear(record.PKCS8)
	if original, err := StoredClientRequest(identity, admitted); err != nil || !bytes.Equal(csr, original) {
		t.Fatal("admission replaced the original request", err)
	}
	if _, changed, err := AdmitClientCertificate(admitted, approval, now.Add(time.Minute)); err != nil || changed {
		t.Fatal("exact replay changed the record or failed", err)
	}
	changedManifest := approval
	changedManifest.ManifestSHA256 = strings.Repeat("b", 64)
	if _, changed, err := AdmitClientCertificate(admitted, changedManifest, now); !errors.Is(err, ClientAdmissionConflict) || changed {
		t.Fatal("admission replaced independently reviewed scope", err)
	}
	changedCRL := approval
	changedCRL.CRLs = []Material{issueClientTestCRL(t, now, now.Add(2*time.Hour), issuer, issuerKey, nil), rootCRL}
	if _, changed, err := AdmitClientCertificate(admitted, changedCRL, now); !errors.Is(err, ClientAdmissionConflict) || changed {
		t.Fatal("admission replay accepted different revocation evidence under the same manifest pin", err)
	}
	if _, changed, err := AdmitClientCertificate(admitted, approval, now.Add(time.Hour)); !errors.Is(err, ClientRevocationUnknown) || changed {
		t.Fatal("exact replay skipped current revocation coverage", err)
	}
	wrongKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		leaf Material
		crls []Material
		want ClientAdmissionError
	}{
		{"wrong key", leaf(wrongKey, []string{identity}, clientEKU), approval.CRLs, ClientCertificateBinding},
		{"wrong SAN", leaf(request.PublicKey, []string{"different.example.test"}, clientEKU), approval.CRLs, ClientCertificateBinding},
		{"extra SAN", leaf(request.PublicKey, []string{identity, "other.example.test"}, clientEKU), approval.CRLs, ClientCertificateBinding},
		{"server EKU", leaf(request.PublicKey, []string{identity}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}), approval.CRLs, ClientCertificateInvalid},
		{"dual EKU", leaf(request.PublicKey, []string{identity}, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}), approval.CRLs, ClientCertificateInvalid},
		{"missing issuer coverage", signed, []Material{fresh}, ClientRevocationUnknown},
		{"wrong issuer order", signed, []Material{rootCRL, fresh}, ClientRevocationUnknown},
		{"leaf revoked", signed, []Material{issueClientTestCRL(t, now, now.Add(time.Hour), issuer, issuerKey, big.NewInt(3)), rootCRL}, ClientCertificateRevoked},
		{"issuer revoked", signed, []Material{fresh, issueClientTestCRL(t, now, now.Add(time.Hour), root, rootKey, issuer.SerialNumber)}, ClientCertificateRevoked},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			review := approval
			review.Chain = []Material{c.leaf, approval.Chain[1]}
			review.CRLs = c.crls
			if _, changed, err := AdmitClientCertificate(stored, review, now); !errors.Is(err, c.want) || changed {
				t.Fatalf("admission returned changed=%v, error=%v, expected %v", changed, err, c.want)
			}
		})
	}
}

func issueClientTestCA(t *testing.T, now time.Time, id int64, parent *x509.Certificate, issuerKey ed25519.PrivateKey) (*x509.Certificate, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(id), Subject: pkix.Name{CommonName: "synthetic CA " + big.NewInt(id).String()},
		NotBefore: now.Add(-3 * time.Hour), NotAfter: now.Add(3 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, SubjectKeyId: []byte{byte(id), 2, 3},
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	if parent == nil {
		parent, issuerKey = template, key
	}
	return issueClientTestCertificate(t, template, parent, pub, issuerKey), key
}

func issueClientTestCertificate(t *testing.T, cert, issuer *x509.Certificate, pub crypto.PublicKey, signer crypto.Signer) *x509.Certificate {
	t.Helper()
	der, err := x509.CreateCertificate(rand.Reader, cert, issuer, pub, signer)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func issueClientTestCRL(t *testing.T, now, expiry time.Time, issuer *x509.Certificate, signer crypto.Signer, revoked *big.Int) Material {
	t.Helper()
	list := &x509.RevocationList{Number: big.NewInt(1), ThisUpdate: now.Add(-time.Hour), NextUpdate: expiry}
	if revoked != nil {
		list.RevokedCertificateEntries = []x509.RevocationListEntry{{SerialNumber: revoked, RevocationTime: now.Add(-90 * time.Minute), ReasonCode: 1}}
	}
	der, err := x509.CreateRevocationList(rand.Reader, list, issuer, signer)
	if err != nil {
		t.Fatal(err)
	}
	return admitTestPin(der)
}

func admitTestPin(der []byte) Material {
	digest := sha256.Sum256(der)
	return Material{DER: der, SHA256: hex.EncodeToString(digest[:])}
}
