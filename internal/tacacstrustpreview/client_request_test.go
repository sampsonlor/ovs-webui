package tacacstrustpreview

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"errors"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/secret"
)

func TestClientRequestPinsIdentityAndKey(t *testing.T) {
	for _, name := range []string{"switch.example.test", "192.0.2.4", "2001:db8::4"} {
		t.Run(name, func(t *testing.T) {
			csr, value, err := NewClientRequest(name)
			if err != nil {
				t.Fatal(err)
			}
			request, err := x509.ParseCertificateRequest(csr)
			if err != nil || request.CheckSignature() != nil || request.Subject.CommonName != name {
				t.Fatal("invalid public request", err)
			}
			if stored, err := StoredClientRequest(name, value); err != nil || !bytes.Equal(stored, csr) {
				t.Fatal("exact public request was not recovered", err)
			}
			if stored, err := StoredClientRequest("different.example.test", value); !errors.Is(err, ErrClientRequestIdentity) || stored != nil {
				t.Fatal("request recovered for different identity", err)
			}
		})
	}
}

func TestClientRequestRejectsInvalidOrCorruptMaterial(t *testing.T) {
	for _, name := range []string{"", "localhost", "Switch.example.test", "switch.example.test.", "*.example.test", "::ffff:192.0.2.4", "2001:0db8::4", "fe80::1%eth0", "192.0.2.4:300"} {
		if ValidClientIdentity(name) {
			t.Fatalf("accepted noncanonical identity %q", name)
		}
	}
	const identity = "switch.example.test"
	csr, stored, err := NewClientRequest(identity)
	if err != nil {
		t.Fatal(err)
	}
	var original clientRequest
	if err := json.Unmarshal(stored.Bytes(), &original); err != nil {
		t.Fatal(err)
	}
	other, _, err := NewClientRequest(identity)
	if err != nil {
		t.Fatal(err)
	}
	modified := bytes.Clone(csr)
	modified[len(modified)-1] ^= 1
	for _, candidate := range []clientRequest{
		{CSR: csr}, {PKCS8: original.PKCS8, CSR: []byte("invalid CSR")},
		{PKCS8: original.PKCS8, CSR: modified}, {PKCS8: original.PKCS8, CSR: other},
	} {
		raw, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		if result, err := StoredClientRequest(identity, secret.NewValue(raw)); result != nil || !errors.Is(err, secret.ErrUnavailable) {
			t.Fatal("corrupt or mismatched request was released", err)
		}
	}
}
