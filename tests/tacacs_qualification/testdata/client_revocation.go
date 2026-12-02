package main

import (
	"bytes"
	"crypto/x509"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Only reviewed synthetic inputs are available to the private fixture worker.
var revocationInputs = map[string]string{
	"client-crl-clear":    "client-clear.crl",
	"client-crl-missing":  "client-missing.crl",
	"client-crl-stale":    "client-stale.crl",
	"client-crl-foreign":  "client-foreign.crl",
	"client-crl-tampered": "client-tampered.crl",
	"client-crl-revoked":  "client-revoked.crl",
}

func fixtureClientLists(issuer, foreign identity, serial *big.Int, now time.Time) (map[string][]byte, error) {
	clearList, err := createList(issuer, nil, now)
	if err != nil {
		return nil, err
	}
	revokedList, err := createList(issuer, serial, now)
	if err != nil {
		return nil, err
	}
	staleList, err := createList(issuer, serial, now.Add(-45*time.Minute))
	if err != nil {
		return nil, err
	}
	foreignList, err := createList(foreign, serial, now)
	if err != nil {
		return nil, err
	}
	tamperedList := bytes.Clone(revokedList)
	tamperedList[len(tamperedList)-1] ^= 1
	return map[string][]byte{
		"client-clear.crl": clearList, "client-revoked.crl": revokedList, "client-stale.crl": staleList,
		"client-foreign.crl": foreignList, "client-tampered.crl": tamperedList,
	}, nil
}

func fixtureClientMarker(caDER, clientDER, crl pinnedDER, now time.Time) (string, error) {
	if !caDER.matches(maxCertDER) || !clientDER.matches(maxCertDER) {
		return "", errTrustMaterial
	}
	ca, err := x509.ParseCertificate(caDER.der)
	if err != nil || !bytes.Equal(ca.Raw, caDER.der) || !directIssuer(ca) ||
		!bytes.Equal(ca.RawIssuer, ca.RawSubject) || ca.CheckSignatureFrom(ca) != nil {
		return "", errTrustMaterial
	}
	client, err := x509.ParseCertificate(clientDER.der)
	if err != nil || !bytes.Equal(client.Raw, clientDER.der) || client.IsCA ||
		client.KeyUsage&x509.KeyUsageDigitalSignature == 0 ||
		!slices.Contains(client.ExtKeyUsage, x509.ExtKeyUsageClientAuth) || !unscopedCertificate(client) {
		return "", errPeerPath
	}
	path, err := revocationMarkerPath(client, ca)
	if err != nil {
		return "", errPeerPath
	}

	roots := x509.NewCertPool()
	roots.AddCert(ca)
	chains, err := client.Verify(x509.VerifyOptions{
		Roots: roots, DNSName: "127.0.0.1", CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	if err != nil || len(chains) != 1 || len(chains[0]) != 2 || !sameCert(chains[0][1], ca) {
		return "", errPeerPath
	}
	err = verifyFullCRL(crl, client, ca, now)
	if errors.Is(err, errPeerRevoked) {
		return path, nil
	}
	return "", err
}

// The pinned server applies a marker before PAP. Only the verified synthetic
// direct CRL can publish one in this private, short-lived fixture directory.
func importFixtureClientCRL(dir, input string, now time.Time) string {
	pins, err := fixturePins(dir)
	if err != nil {
		return "withheld"
	}
	values := make([]pinnedDER, 0, 3)
	for _, name := range []string{"client-ca.der", "marked-client.der", input} {
		raw, err := readSmall(dir, name)
		if err != nil {
			return "withheld"
		}
		values = append(values, pinnedDER{der: raw, digest: pins[name]})
	}
	marker, err := fixtureClientMarker(values[0], values[1], values[2], now)
	if err != nil {
		return "withheld"
	}
	if marker == "" {
		return "no-revocation"
	}
	base := filepath.Join(dir, "revocation-markers")
	info, err := os.Lstat(base)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return "marker-error"
	}
	name := filepath.Join(base, filepath.FromSlash(marker))
	if err = os.Mkdir(filepath.Dir(name), 0700); err != nil {
		return "marker-error"
	}
	if err = writeSecret(filepath.Dir(name), filepath.Base(name), nil); err != nil {
		return "marker-error"
	}
	return "published"
}
