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
	ClientRevocationSequence ClientAdmissionError = "TACACS_CLIENT_CRL_SEQUENCE_INVALID"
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
	ManifestSHA256         string   `json:"manifest_sha256"`
	AnchorSHA256           string   `json:"anchor_sha256"`
	CRLSHA256              []string `json:"crl_sha256"`
	Chain                  [][]byte `json:"chain"`
	PreviousManifestSHA256 string   `json:"previous_manifest_sha256,omitempty"`
	Revoked                bool     `json:"revoked,omitempty"`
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
	request, err := record.verifyAdmissionIdentity(approved.Identity)
	if err != nil {
		return empty, false, err
	}
	if record.Admission != nil && record.Admission.Revoked {
		return empty, false, ClientCertificateRevoked
	}
	admission, err := reviewClientTrust(request, approved, now)
	if err != nil {
		return empty, false, err
	}
	if existing := record.Admission; existing != nil {
		if !existing.matches(admission) {
			return empty, false, ClientAdmissionConflict
		}
		return empty, false, nil
	}
	record.Admission = &admission
	return record.sealAdmission()
}

// RefreshClientRevocation replaces only the approved issuer CRLs for an
// existing certificate. An authenticated revocation retires this staged slot.
func RefreshClientRevocation(stored secret.Value, previous, replacement ClientTrust, now time.Time) (secret.Value, bool, bool, error) {
	var empty secret.Value
	record, err := decodeClientRequest(stored)
	if err != nil {
		return empty, false, false, err
	}
	defer clear(record.PKCS8)
	if previous.Identity != replacement.Identity {
		return empty, false, false, ClientCertificateBinding
	}
	request, err := record.verifyAdmissionIdentity(replacement.Identity)
	if err != nil {
		return empty, false, false, err
	}
	existing := record.Admission
	if existing == nil || previous.ManifestSHA256 == replacement.ManifestSHA256 {
		return empty, false, false, ClientRevocationSequence
	}
	admission, err := reviewClientTrust(request, replacement, now)
	revoked := errors.Is(err, ClientCertificateRevoked)
	if err != nil && !revoked {
		return empty, false, false, err
	}
	if existing.PreviousManifestSHA256 == previous.ManifestSHA256 && existing.matches(admission) && existing.Revoked == revoked {
		return empty, false, revoked, nil
	}
	if existing.Revoked {
		return empty, false, false, ClientCertificateRevoked
	}
	if existing.ManifestSHA256 != previous.ManifestSHA256 || !existing.sameCertificate(admission) ||
		len(existing.CRLSHA256) != len(admission.CRLSHA256) || len(previous.CRLs) != len(existing.CRLSHA256) {
		return empty, false, false, ClientRevocationSequence
	}
	advanced := false
	for i, old := range previous.CRLs {
		// The encrypted admission pins the archived DER. Expired CRLs are
		// valid sequence evidence here, while the replacement was checked at now.
		if old.SHA256 != existing.CRLSHA256[i] || !old.pinned().matches(maxCRLDER) {
			return empty, false, false, ClientRevocationSequence
		}
		if old.SHA256 == admission.CRLSHA256[i] {
			continue
		}
		before, oldErr := x509.ParseRevocationList(old.DER)
		after, newErr := x509.ParseRevocationList(replacement.CRLs[i].DER)
		if oldErr != nil || newErr != nil || !validNumber(before.Number, false) ||
			after.Number.Cmp(before.Number) <= 0 || after.ThisUpdate.Before(before.ThisUpdate) {
			return empty, false, false, ClientRevocationSequence
		}
		advanced = true
	}
	if !advanced {
		return empty, false, false, ClientRevocationSequence
	}
	admission.PreviousManifestSHA256 = existing.ManifestSHA256
	admission.Revoked = revoked
	record.Admission = &admission
	result, changed, err := record.sealAdmission()
	return result, changed, revoked, err
}

func (record clientRequest) verifyAdmissionIdentity(identity string) (*x509.CertificateRequest, error) {
	request, err := record.verify(identity)
	if errors.Is(err, ErrClientRequestIdentity) {
		return nil, ClientCertificateBinding
	}
	return request, err
}

func (stored clientAdmission) sameCertificate(candidate clientAdmission) bool {
	return stored.AnchorSHA256 == candidate.AnchorSHA256 &&
		slices.EqualFunc(stored.Chain, candidate.Chain, bytes.Equal)
}

func (stored clientAdmission) matches(candidate clientAdmission) bool {
	return stored.ManifestSHA256 == candidate.ManifestSHA256 && stored.sameCertificate(candidate) &&
		slices.Equal(stored.CRLSHA256, candidate.CRLSHA256)
}

func reviewClientTrust(request *x509.CertificateRequest, approved ClientTrust, now time.Time) (clientAdmission, error) {
	var empty clientAdmission
	pin, err := hex.DecodeString(approved.ManifestSHA256)
	if err != nil || len(pin) != sha256.Size || strings.ToLower(approved.ManifestSHA256) != approved.ManifestSHA256 ||
		len(approved.Chain) == 0 || len(approved.Chain) > MaxCertificateChain ||
		len(approved.CRLs) == 0 || len(approved.CRLs) > MaxIssuerCRLs {
		return empty, ClientTrustUnavailable
	}
	chain := make([][]byte, len(approved.Chain))
	for i, m := range approved.Chain {
		cert := m.pinned()
		if !cert.matches(maxCertDER) {
			return empty, ClientTrustUnavailable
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
	admission := clientAdmission{
		ManifestSHA256: approved.ManifestSHA256, AnchorSHA256: approved.Anchor.SHA256,
		CRLSHA256: crlSHA256, Chain: chain,
	}
	switch {
	case errors.Is(err, errTrustMaterial):
		return empty, ClientTrustUnavailable
	case errors.Is(err, errPeerIdentity):
		return empty, ClientCertificateBinding
	case errors.Is(err, errCRLCoverage):
		return empty, ClientRevocationUnknown
	case errors.Is(err, errPeerRevoked):
		return admission, ClientCertificateRevoked
	case err != nil:
		return empty, ClientCertificateInvalid
	}
	return admission, nil
}

func (record clientRequest) sealAdmission() (secret.Value, bool, error) {
	raw, err := json.Marshal(record)
	defer clear(raw)
	if err != nil || len(raw) > secret.MaximumBytes {
		return secret.Value{}, false, secret.ErrUnavailable
	}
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
