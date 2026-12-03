package tacacstrustpreview

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"net"

	"github.com/sampsonlor/ovs-webui/internal/secret"
)

var ErrClientRequestIdentity = errors.New("TACACS_CLIENT_CSR_IDENTITY_CONFLICT")

type clientRequest struct {
	PKCS8     []byte           `json:"pkcs8"`
	CSR       []byte           `json:"csr"`
	Admission *clientAdmission `json:"admission,omitempty"`
}

func ValidClientIdentity(name string) bool {
	_, valid := certificateIdentity(name)
	return valid
}

// NewClientRequest generates the private key and public request inside Manager.
// The private key leaves this function only in a redacted SecretStore value.
func NewClientRequest(name string) ([]byte, secret.Value, error) {
	addr, valid := certificateIdentity(name)
	if !valid {
		return nil, secret.Value{}, errPeerIdentity
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, secret.Value{}, secret.ErrUnavailable
	}
	request := x509.CertificateRequest{Subject: pkix.Name{CommonName: name}, SignatureAlgorithm: x509.ECDSAWithSHA256}
	if addr.IsValid() {
		request.IPAddresses = []net.IP{addr.AsSlice()}
	} else {
		request.DNSNames = []string{name}
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &request, key)
	if err != nil {
		return nil, secret.Value{}, secret.ErrUnavailable
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, secret.Value{}, secret.ErrUnavailable
	}
	defer clear(private)
	record, err := json.Marshal(clientRequest{PKCS8: private, CSR: csr})
	if err != nil {
		return nil, secret.Value{}, secret.ErrUnavailable
	}
	defer clear(record)
	return csr, secret.NewValue(record), nil
}

// StoredClientRequest checks the exact public request, its signature and the
// bound private key before returning the original public bytes.
func StoredClientRequest(name string, value secret.Value) ([]byte, error) {
	record, err := decodeClientRequest(value)
	if err != nil {
		return nil, err
	}
	defer clear(record.PKCS8)
	if _, err := record.verify(name); err != nil {
		return nil, err
	}
	return record.CSR, nil
}

func decodeClientRequest(value secret.Value) (clientRequest, error) {
	plain := value.Bytes()
	defer clear(plain)
	var record clientRequest
	if len(plain) > secret.MaximumBytes || json.Unmarshal(plain, &record) != nil {
		clear(record.PKCS8)
		return clientRequest{}, secret.ErrUnavailable
	}
	return record, nil
}

func (record clientRequest) verify(name string) (*x509.CertificateRequest, error) {
	if len(record.PKCS8) == 0 || len(record.PKCS8) > 2<<10 || len(record.CSR) == 0 || len(record.CSR) > 4<<10 {
		return nil, secret.ErrUnavailable
	}
	key, err := x509.ParsePKCS8PrivateKey(record.PKCS8)
	p256, ok := key.(*ecdsa.PrivateKey)
	if err != nil || !ok || p256.Curve != elliptic.P256() {
		return nil, secret.ErrUnavailable
	}
	request, err := x509.ParseCertificateRequest(record.CSR)
	if err != nil || request.CheckSignature() != nil || request.SignatureAlgorithm != x509.ECDSAWithSHA256 ||
		!p256.PublicKey.Equal(request.PublicKey) || !ValidClientIdentity(request.Subject.CommonName) ||
		len(request.EmailAddresses) != 0 || len(request.URIs) != 0 {
		return nil, secret.ErrUnavailable
	}
	addr, _ := certificateIdentity(request.Subject.CommonName)
	if addr.IsValid() {
		if len(request.DNSNames) != 0 || len(request.IPAddresses) != 1 || !bytes.Equal(request.IPAddresses[0], addr.AsSlice()) {
			return nil, secret.ErrUnavailable
		}
	} else if len(request.DNSNames) != 1 || request.DNSNames[0] != request.Subject.CommonName || len(request.IPAddresses) != 0 {
		return nil, secret.ErrUnavailable
	}
	if request.Subject.CommonName != name {
		return nil, ErrClientRequestIdentity
	}
	return request, nil
}
