package tacacstrustpreview

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

const (
	MaxCertificateBytes = maxCertDER
	MaxCertificateChain = maxPeer + 1
	MaxIssuerCRLs       = maxPeer
	MaxIssuerCRLBytes   = maxCRLDER
)

// Material is public DER and a SHA-256 supplied independently of the file.
type Material struct {
	DER    []byte
	SHA256 string
}

func (m Material) pinned() pinnedDER {
	var p pinnedDER
	if len(m.SHA256) != 2*sha256.Size || strings.ToLower(m.SHA256) != m.SHA256 {
		return p
	}
	if n, err := hex.Decode(p.digest[:], []byte(m.SHA256)); err == nil && n == sha256.Size {
		p.der = m.DER
	}
	return p
}

// CheckServerSnapshot reviews staged public data only. It performs no network
// I/O and makes no claim about the key or trust material a live server presents.
func CheckServerSnapshot(peerName string, anchor Material, chain, crls []Material, now time.Time) string {
	if len(chain) == 0 || len(chain) > MaxCertificateChain || len(crls) == 0 || len(crls) > MaxIssuerCRLs {
		return "TACACS_TRUST_MANIFEST_INVALID"
	}
	snapshot := trustSnapshot{endpoint: peerName, anchor: anchor.pinned()}
	peerDER := make([][]byte, len(chain))
	for i, material := range chain {
		pin := material.pinned()
		if !pin.matches(maxCertDER) {
			return "TACACS_TRUST_MATERIAL_UNAVAILABLE"
		}
		peerDER[i] = pin.der
	}
	for _, material := range crls {
		snapshot.issuerCRLs = append(snapshot.issuerCRLs, material.pinned())
	}
	switch err := snapshot.verifyServer(peerDER, now); {
	case err == nil:
		return "TACACS_TRUST_SNAPSHOT_VERIFIED"
	case errors.Is(err, errTrustProfile):
		return "TACACS_TRUST_PROFILE_UNSUPPORTED"
	case errors.Is(err, errPeerIdentity):
		return "TACACS_PEER_IDENTITY_MISMATCH"
	case errors.Is(err, errPeerPath):
		return "TACACS_PEER_CHAIN_UNVERIFIED"
	case errors.Is(err, errCRLCoverage):
		return "TACACS_REVOCATION_UNVERIFIED"
	case errors.Is(err, errPeerRevoked):
		return "TACACS_PEER_REVOKED"
	default:
		return "TACACS_TRUST_MATERIAL_UNAVAILABLE"
	}
}
