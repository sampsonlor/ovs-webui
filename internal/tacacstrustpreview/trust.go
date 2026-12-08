package tacacstrustpreview

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"math/big"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	maxCertDER = 16 << 10
	maxCRLDER  = 256 << 10
	maxPeer    = 4 // Leaf plus up to three intermediate CAs.
	maxEntries = 4096
)

type pinnedDER struct {
	der    []byte
	digest [sha256.Size]byte // From the provisioned policy, independent of der.
}

type trustSnapshot struct {
	endpoint   string
	anchor     pinnedDER
	issuerCRLs []pinnedDER // Leaf issuer first, trust anchor last.
}

var (
	errTrustMaterial = errors.New("invalid TACACS+ trust material")
	errTrustProfile  = errors.New("unsupported TACACS+ certificate or CRL profile")
	errPeerIdentity  = errors.New("TACACS+ peer identity mismatch")
	errPeerPath      = errors.New("TACACS+ peer certificate path invalid")
	errCRLCoverage   = errors.New("TACACS+ revocation coverage unavailable")
	errPeerRevoked   = errors.New("TACACS+ peer certificate revoked")

	dnsLabel      = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")
	oidAKI        = asn1.ObjectIdentifier{2, 5, 29, 35}
	oidCRLNumber  = asn1.ObjectIdentifier{2, 5, 29, 20}
	oidCRLReason  = asn1.ObjectIdentifier{2, 5, 29, 21}
	oidCRLPoints  = asn1.ObjectIdentifier{2, 5, 29, 31}
	oidFreshCRL   = asn1.ObjectIdentifier{2, 5, 29, 46}
	oidNoRevAvail = asn1.ObjectIdentifier{2, 5, 29, 56}
	oidTLSFeature = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 24}
)

func (p pinnedDER) matches(maximum int) bool {
	return len(p.der) > 0 && len(p.der) <= maximum && sha256.Sum256(p.der) == p.digest
}

// verifyServer checks only the provisioned static snapshot. It neither opens a
// connection nor proves possession of the TLS key.
func (t trustSnapshot) verifyServer(peerDER [][]byte, now time.Time) error {
	if now.IsZero() || !t.anchor.matches(maxCertDER) {
		return errTrustMaterial
	}
	addr, valid := certificateIdentity(t.endpoint)
	if !valid {
		return errTrustProfile
	}
	return t.verifyPath(peerDER, now, x509.ExtKeyUsageServerAuth, t.endpoint, func(leaf *x509.Certificate) error {
		return exactIdentity(leaf, t.endpoint, addr)
	})
}

func (t trustSnapshot) verifyPath(peerDER [][]byte, now time.Time, usage x509.ExtKeyUsage, dnsName string, verifyLeaf func(*x509.Certificate) error) error {
	if now.IsZero() || !t.anchor.matches(maxCertDER) {
		return errTrustMaterial
	}
	anchor, err := x509.ParseCertificate(t.anchor.der)
	if err != nil || !bytes.Equal(anchor.Raw, t.anchor.der) || !directIssuer(anchor) || !validNumber(anchor.SerialNumber, true) ||
		!bytes.Equal(anchor.RawSubject, anchor.RawIssuer) || anchor.CheckSignatureFrom(anchor) != nil {
		return errTrustMaterial
	}
	// TLS peers may send their trust anchor as the last certificate.
	if len(peerDER) == 0 || len(peerDER) > maxPeer+1 {
		return errPeerPath
	}
	if bytes.Equal(peerDER[len(peerDER)-1], anchor.Raw) {
		peerDER = peerDER[:len(peerDER)-1]
	}
	if len(peerDER) == 0 || len(peerDER) > maxPeer {
		return errPeerPath
	}
	if len(t.issuerCRLs) != len(peerDER) {
		return errCRLCoverage
	}

	roots, intermediates := x509.NewCertPool(), x509.NewCertPool()
	roots.AddCert(anchor)
	path := make([]*x509.Certificate, 0, len(peerDER)+1)
	for i, der := range peerDER {
		if len(der) == 0 || len(der) > maxCertDER {
			return errPeerPath
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil || !bytes.Equal(cert.Raw, der) || !validNumber(cert.SerialNumber, true) {
			return errPeerPath
		}
		if !unscopedCertificate(cert) {
			return errTrustProfile
		}
		if i != 0 {
			if !directIssuer(cert) {
				return errTrustProfile
			}
			intermediates.AddCert(cert)
		}
		path = append(path, cert)
	}
	path = append(path, anchor)
	leaf := path[0]
	if leaf.IsCA || leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 ||
		!slices.Contains(leaf.ExtKeyUsage, usage) {
		return errPeerPath
	}
	if err := verifyLeaf(leaf); err != nil {
		return err
	}
	chains, err := leaf.Verify(x509.VerifyOptions{
		Roots: roots, Intermediates: intermediates, CurrentTime: now, DNSName: dnsName,
		KeyUsages: []x509.ExtKeyUsage{usage},
	})
	if err != nil || len(chains) != 1 || !slices.EqualFunc(chains[0], path, sameCert) {
		return errPeerPath
	}
	revoked := false
	for i, crl := range t.issuerCRLs {
		child, issuer := path[i], path[i+1]
		if !bytes.Equal(child.AuthorityKeyId, issuer.SubjectKeyId) {
			return errPeerPath
		}
		err = verifyFullCRL(crl, child, issuer, now)
		if errors.Is(err, errPeerRevoked) {
			revoked = true
		} else if err != nil {
			return err
		}
	}
	if revoked {
		return errPeerRevoked
	}
	return nil
}

func sameCert(a, b *x509.Certificate) bool {
	return bytes.Equal(a.Raw, b.Raw)
}

func directIssuer(cert *x509.Certificate) bool {
	const usage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	return cert.IsCA && cert.BasicConstraintsValid && cert.KeyUsage&usage == usage && len(cert.SubjectKeyId) > 0
}

func unscopedCertificate(cert *x509.Certificate) bool {
	for _, ext := range cert.Extensions {
		if ext.Id.Equal(oidCRLPoints) || ext.Id.Equal(oidFreshCRL) ||
			ext.Id.Equal(oidNoRevAvail) || ext.Id.Equal(oidTLSFeature) {
			return false
		}
	}
	return true
}

func certificateIdentity(name string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(name)
	if err != nil {
		return netip.Addr{}, validDNS(name)
	}
	return addr, addr.Zone() == "" && !addr.Is4In6() && addr.String() == name
}

func validDNS(host string) bool {
	labels := strings.Split(host, ".")
	if len(host) > 253 || len(labels) < 2 || strings.IndexAny(labels[len(labels)-1], "abcdefghijklmnopqrstuvwxyz") < 0 {
		return false
	}
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func exactIdentity(leaf *x509.Certificate, host string, addr netip.Addr) error {
	for _, name := range leaf.DNSNames {
		if strings.Contains(name, "*") {
			return errTrustProfile
		}
	}
	if addr.IsValid() {
		for _, ip := range leaf.IPAddresses {
			if bytes.Equal(ip, addr.AsSlice()) {
				return nil
			}
		}
	} else {
		for _, name := range leaf.DNSNames {
			if len(name) == len(host) && strings.EqualFold(name, host) {
				return nil
			}
		}
	}
	return errPeerIdentity
}

func verifyFullCRL(pinned pinnedDER, child, issuer *x509.Certificate, now time.Time) error {
	if !pinned.matches(maxCRLDER) {
		return errCRLCoverage
	}
	crl, err := x509.ParseRevocationList(pinned.der)
	if err != nil || !bytes.Equal(crl.Raw, pinned.der) || !bytes.Equal(crl.RawIssuer, issuer.RawSubject) ||
		!bytes.Equal(crl.AuthorityKeyId, issuer.SubjectKeyId) || !validNumber(crl.Number, false) {
		return errCRLCoverage
	}
	if crl.ThisUpdate.IsZero() || crl.ThisUpdate.After(now) || !now.Before(crl.NextUpdate) ||
		crl.ThisUpdate.Before(issuer.NotBefore) || crl.NextUpdate.After(issuer.NotAfter) {
		return errCRLCoverage
	}
	switch crl.SignatureAlgorithm {
	case x509.SHA256WithRSA, x509.SHA384WithRSA, x509.SHA512WithRSA,
		x509.SHA256WithRSAPSS, x509.SHA384WithRSAPSS, x509.SHA512WithRSAPSS,
		x509.ECDSAWithSHA256, x509.ECDSAWithSHA384, x509.ECDSAWithSHA512, x509.PureEd25519:
	default:
		return errTrustProfile
	}
	if crl.CheckSignatureFrom(issuer) != nil {
		return errCRLCoverage
	}

	// With no certificate distribution points or CRL scope extensions,
	// the pinned direct CRL covers every revocation reason for this issuer.
	if !fullCRLExtensions(crl) || len(crl.RevokedCertificateEntries) > maxEntries {
		return errTrustProfile
	}
	seen := make(map[string]struct{}, len(crl.RevokedCertificateEntries))
	revoked := false
	for _, entry := range crl.RevokedCertificateEntries {
		if !supportedReason(entry) || !validNumber(entry.SerialNumber, true) ||
			entry.RevocationTime.IsZero() || entry.RevocationTime.After(crl.ThisUpdate) {
			return errTrustProfile
		}
		serial := entry.SerialNumber.String()
		if _, duplicate := seen[serial]; duplicate {
			return errTrustProfile
		}
		seen[serial] = struct{}{}
		revoked = revoked || entry.SerialNumber.Cmp(child.SerialNumber) == 0
	}
	if revoked {
		return errPeerRevoked
	}
	return nil
}

func validNumber(number *big.Int, positive bool) bool {
	return number != nil && number.Sign() >= 0 && (!positive || number.Sign() > 0) && number.BitLen() <= 159
}

func fullCRLExtensions(crl *x509.RevocationList) bool {
	keyID := struct {
		ID []byte `asn1:"tag:0"`
	}{crl.AuthorityKeyId}
	var aki, number bool
	for _, ext := range crl.Extensions {
		switch {
		case !aki && !ext.Critical && ext.Id.Equal(oidAKI) && canonicalValue(ext.Value, keyID):
			aki = true
		case !number && !ext.Critical && ext.Id.Equal(oidCRLNumber) && canonicalValue(ext.Value, crl.Number):
			number = true
		default:
			return false
		}
	}
	return aki && number
}

func supportedReason(entry x509.RevocationListEntry) bool {
	switch entry.ReasonCode {
	case 0, 1, 2, 3, 4, 5, 6, 9, 10:
	default:
		return false // Includes reserved values and delta-only removeFromCRL.
	}
	if len(entry.Extensions) == 0 {
		return entry.ReasonCode == 0
	}
	ext := entry.Extensions[0]
	return len(entry.Extensions) == 1 && !ext.Critical && ext.Id.Equal(oidCRLReason) &&
		canonicalValue(ext.Value, asn1.Enumerated(entry.ReasonCode))
}

func canonicalValue(der []byte, value any) bool {
	encoded, err := asn1.Marshal(value)
	return err == nil && bytes.Equal(der, encoded)
}
