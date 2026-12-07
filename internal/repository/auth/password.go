package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"strings"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"golang.org/x/crypto/argon2"
)

const passwordPrefix = "$argon2id$v=19$m=65536,t=3,p=1$"

func validPassword(password string) bool { return len(password) >= 12 && len(password) <= 1024 }

// A versioned, bounded verifier. Unknown parameters never allocate arbitrary RAM.
func derive(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 1, 32)
}
func hashPassword(password string) ([]byte, error) {
	if !validPassword(password) {
		return nil, apitypes.Fail(422, "PASSWORD_POLICY_REJECTED")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	hash := derive(password, salt)
	return []byte(passwordPrefix + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(hash)), nil
}
func parsePasswordVerifier(verifier []byte) (salt, hash []byte, valid bool) {
	encoded, supported := strings.CutPrefix(string(verifier), passwordPrefix)
	encodedSalt, encodedHash, separated := strings.Cut(encoded, "$")
	if !supported || !separated {
		return nil, nil, false
	}
	salt, saltErr := base64.RawStdEncoding.DecodeString(encodedSalt)
	hash, hashErr := base64.RawStdEncoding.DecodeString(encodedHash)
	return salt, hash, saltErr == nil && hashErr == nil && len(salt) == 16 && len(hash) == 32
}

func verifyPassword(password string, verifier []byte) bool {
	salt, expected, valid := parsePasswordVerifier(verifier)
	if !valid {
		salt = make([]byte, 16)
		expected = make([]byte, 32)
	}
	// Unknown and disabled principals incur the same bounded password work.
	actual := derive(password, salt)
	return subtle.ConstantTimeCompare(actual, expected) == 1 && valid
}
func (r *Repository) passwordSlot(ctx context.Context) (func(), error) {
	select {
	case r.passwords <- struct{}{}:
		return func() { <-r.passwords }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
		return nil, apitypes.Fail(429, "AUTH_BUDGET_EXCEEDED")
	}
}
