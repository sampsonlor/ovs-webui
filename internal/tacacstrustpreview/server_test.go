package tacacstrustpreview

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"math/big"
	"testing"
	"time"
)

func TestServerSnapshotUsesExactPinnedCertificateAndRevocation(t *testing.T) {
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	const hostname = "tacacs.review.invalid"
	pin := func(raw []byte) Material {
		hash := sha256.Sum256(raw)
		return Material{DER: raw, SHA256: hex.EncodeToString(hash[:])}
	}
	makeKey := func() (ed25519.PublicKey, ed25519.PrivateKey) {
		t.Helper()
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return pub, key
	}
	issuerPub, issuerKey := makeKey()
	issuer := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "synthetic trust issuer"},
		NotBefore: now.Add(-24 * time.Hour), NotAfter: now.Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, SubjectKeyId: []byte{1, 2, 3},
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	issuerDER, err := x509.CreateCertificate(rand.Reader, issuer, issuer, issuerPub, issuerKey)
	if err != nil {
		t.Fatal(err)
	}
	issuer, err = x509.ParseCertificate(issuerDER)
	if err != nil {
		t.Fatal(err)
	}
	leafPub, _ := makeKey()
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), DNSNames: []string{hostname},
		NotBefore: now.Add(-24 * time.Hour), NotAfter: now.Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, issuer, leafPub, issuerKey)
	if err != nil {
		t.Fatal(err)
	}
	makeCRL := func(next time.Time, revoked bool) Material {
		t.Helper()
		list := &x509.RevocationList{Number: big.NewInt(1), ThisUpdate: now.Add(-time.Hour), NextUpdate: next}
		if revoked {
			list.RevokedCertificateEntries = []x509.RevocationListEntry{{SerialNumber: leaf.SerialNumber, RevocationTime: now.Add(-2 * time.Hour), ReasonCode: 1}}
		}
		data, err := x509.CreateRevocationList(rand.Reader, list, issuer, issuerKey)
		if err != nil {
			t.Fatal(err)
		}
		return pin(data)
	}
	fresh := makeCRL(now.Add(time.Hour), false)
	stale := makeCRL(now.Add(-time.Second), false)
	revoked := makeCRL(now.Add(time.Hour), true)
	tampered := fresh
	tampered.DER = append([]byte{}, fresh.DER...)
	tampered.DER[len(tampered.DER)-1] ^= 1
	badLeaf := Material{DER: leafDER, SHA256: fresh.SHA256}
	for _, c := range []struct {
		name, peer string
		leaf, crl  Material
		expected   string
	}{
		{"valid", hostname, pin(leafDER), fresh, "TACACS_TRUST_SNAPSHOT_VERIFIED"},
		{"wrong SAN", "unrelated.review.invalid", pin(leafDER), fresh, "TACACS_PEER_IDENTITY_MISMATCH"},
		{"expired list", hostname, pin(leafDER), stale, "TACACS_REVOCATION_UNVERIFIED"},
		{"revoked peer", hostname, pin(leafDER), revoked, "TACACS_PEER_REVOKED"},
		{"replaced list", hostname, pin(leafDER), tampered, "TACACS_REVOCATION_UNVERIFIED"},
		{"replaced leaf", hostname, badLeaf, fresh, "TACACS_TRUST_MATERIAL_UNAVAILABLE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := CheckServerSnapshot(c.peer, pin(issuerDER), []Material{c.leaf}, []Material{c.crl}, now)
			if got != c.expected {
				t.Fatalf("got %s, expected %s", got, c.expected)
			}
		})
	}
}
