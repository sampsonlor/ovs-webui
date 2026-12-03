package tacacstrustpreview

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/secret"
)

type ClientAdmissionError string

func (e ClientAdmissionError) Error() string      { return string(e) }
func (ClientAdmissionError) RepositoryRejection() {}

const (
	ClientTrustUnavailable   ClientAdmissionError = "TACACS_CLIENT_TRUST_UNAVAILABLE"
	ClientCertificateInvalid ClientAdmissionError = "TACACS_CLIENT_CERTIFICATE_UNVERIFIED"
	ClientCertificateRevoked ClientAdmissionError = "TACACS_CLIENT_CERTIFICATE_REVOKED"
	ClientRevocationUnknown  ClientAdmissionError = "TACACS_CLIENT_REVOCATION_UNVERIFIED"
	ClientCertificateBinding ClientAdmissionError = "TACACS_CLIENT_CERTIFICATE_BINDING_MISMATCH"
	ClientAdmissionConflict  ClientAdmissionError = "TACACS_CLIENT_CERTIFICATE_ALREADY_ADMITTED"
)

// ClientTrust is the offline review payload. The manifest pin binds all
// approved file references independently of the bytes provided by the files.
type ClientTrust struct {
	Identity       string
	ManifestSHA256 string
	Anchor         Material
	Chain          []Material
	CRLs           []Material
}

// Only public certificate bytes and the exact approval accompany the staged
// key. This record is not live trust and has no authority to activate AAA.
type clientAdmission struct {
	ManifestSHA256 string   `json:"manifest_sha256"`
	AnchorSHA256   string   `json:"anchor_sha256"`
	CRLSHA256      []string `json:"crl_sha256"`
	Chain          [][]byte `json:"chain"`
}

var oidSubjectAltName = asn1.ObjectIdentifier{2, 5, 29, 17}

// AdmitClientCertificate reviews an issued chain for the exact prepared CSR.
// An exact replay still rechecks certificate and CRL validity and returns no
// replacement envelope. Only a first successful review returns a new value.
func AdmitClientCertificate(stored secret.Value, approved ClientTrust, now time.Time) (secret.Value, bool, error) {
	var empty secret.Value
	record, err := decodeClientRequest(stored)
	if err != nil {
		return empty, false, err
	}
	defer clear(record.PKCS8)
	request, err := record.verify(approved.Identity)
	if errors.Is(err, ErrClientRequestIdentity) {
		return empty, false, ClientCertificateBinding
	}
	if err != nil {
		return empty, false, err
	}
	pin, err := hex.DecodeString(approved.ManifestSHA256)
	if err != nil || len(pin) != sha256.Size || strings.ToLower(approved.ManifestSHA256) != approved.ManifestSHA256 ||
		len(approved.Chain) == 0 || len(approved.Chain) > MaxCertificateChain ||
		len(approved.CRLs) == 0 || len(approved.CRLs) > MaxIssuerCRLs {
		return empty, false, ClientTrustUnavailable
	}
	chain := make([][]byte, len(approved.Chain))
	for i, m := range approved.Chain {
		cert := m.pinned()
		if !cert.matches(maxCertDER) {
			return empty, false, ClientTrustUnavailable
		}
		chain[i] = cert.der
	}
	snapshot := trustSnapshot{anchor: approved.Anchor.pinned()}
	crlSHA256 := make([]string, 0, len(approved.CRLs))
	for _, m := range approved.CRLs {
		snapshot.issuerCRLs = append(snapshot.issuerCRLs, m.pinned())
		crlSHA256 = append(crlSHA256, m.SHA256)
	}
	err = snapshot.verifyPath(chain, now, x509.ExtKeyUsageClientAuth, "", func(leaf *x509.Certificate) error {
		if len(leaf.ExtKeyUsage) != 1 || len(leaf.UnknownExtKeyUsage) != 0 ||
			leaf.KeyUsage != x509.KeyUsageDigitalSignature {
			return errPeerPath
		}
		expectedSAN := subjectAltName(request.Extensions)
		if len(expectedSAN) == 0 || !bytes.Equal(expectedSAN, subjectAltName(leaf.Extensions)) ||
			!bytes.Equal(request.RawSubjectPublicKeyInfo, leaf.RawSubjectPublicKeyInfo) {
			return errPeerIdentity
		}
		return nil
	})
	switch {
	case errors.Is(err, errTrustMaterial):
		return empty, false, ClientTrustUnavailable
	case errors.Is(err, errPeerIdentity):
		return empty, false, ClientCertificateBinding
	case errors.Is(err, errCRLCoverage):
		return empty, false, ClientRevocationUnknown
	case errors.Is(err, errPeerRevoked):
		return empty, false, ClientCertificateRevoked
	case err != nil:
		return empty, false, ClientCertificateInvalid
	}
	if existing := record.Admission; existing != nil {
		if existing.ManifestSHA256 != approved.ManifestSHA256 || existing.AnchorSHA256 != approved.Anchor.SHA256 ||
			!slices.Equal(existing.CRLSHA256, crlSHA256) || !slices.EqualFunc(existing.Chain, chain, bytes.Equal) {
			return empty, false, ClientAdmissionConflict
		}
		return empty, false, nil
	}
	record.Admission = &clientAdmission{
		ManifestSHA256: approved.ManifestSHA256, AnchorSHA256: approved.Anchor.SHA256,
		CRLSHA256: crlSHA256, Chain: chain,
	}
	raw, err := json.Marshal(record)
	if err != nil || len(raw) > secret.MaximumBytes {
		return empty, false, secret.ErrUnavailable
	}
	defer clear(raw)
	return secret.NewValue(raw), true, nil
}

func subjectAltName(extensions []pkix.Extension) []byte {
	var san []byte
	for _, ext := range extensions {
		if ext.Id.Equal(oidSubjectAltName) {
			if san != nil {
				return nil
			}
			san = ext.Value
		}
	}
	return san
}
