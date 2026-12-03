package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

// TACACSPrincipalReview is supplied only by Manager's offline approval
// command. The provider digest identifies its exact reviewed transport
// manifest. The external subject is exact, including case.
type TACACSPrincipalReview struct {
	ProviderSHA256    string
	Subject           string
	PrincipalID       string
	PrincipalRevision string
	CapabilityCeiling []string
	ReviewSHA256      string
}

// ReviewTACACSPrincipalBinding stages or reviews one dormant binding. It
// neither authorizes a login nor changes any privilege, grant or provider.
// The caller operates under the offline Manager database guard.
func (r *Repository) ReviewTACACSPrincipalBinding(ctx context.Context, review TACACSPrincipalReview, stage bool) (string, error) {
	if !tacacsBindingDigest(review.ProviderSHA256) || !tacacsBindingDigest(review.ReviewSHA256) ||
		!usernamePattern.MatchString(review.Subject) || !apitypes.ManagementID(review.PrincipalID) ||
		!apitypes.ManagementID(review.PrincipalRevision) || len(review.CapabilityCeiling) == 0 ||
		validateCapabilities(review.CapabilityCeiling) != nil {
		return "", apitypes.Fail(422, "TACACS_BINDING_REVIEW_INVALID")
	}
	subject := sha256.Sum256([]byte("ovs-webui/tacacs-binding/v1\x00" + review.ProviderSHA256 + "\x00" + review.Subject))
	// The collision key can reject an ambiguous second approval only. It is
	// never accepted as an exact external identity.
	collision := sha256.Sum256([]byte("ovs-webui/tacacs-binding-case/v1\x00" + review.ProviderSHA256 + "\x00" + strings.ToLower(review.Subject)))
	ceiling, _ := json.Marshal(unique(review.CapabilityCeiling))
	unlock, err := r.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	var id string
	err = r.store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		authorization, err := r.tacacsBindingAuthorization(ctx, tx, review)
		if err != nil {
			return err
		}
		epoch, _, err := r.clock(ctx, tx)
		if err != nil {
			return err
		}
		var storedSubject, storedAuthorization, storedCeiling []byte
		var storedPrincipal, storedRevision, storedEpoch, storedReview string
		err = tx.QueryRowContext(ctx, `
			SELECT id,subject_sha256,principal_id,principal_revision,authorization_sha256,
			       capability_ceiling,auth_epoch,review_sha256
			FROM tacacs_staged_principal_bindings
			WHERE provider_sha256=? AND (subject_sha256=? OR subject_collision_sha256=? OR principal_id=?)
		`, review.ProviderSHA256, subject[:], collision[:], review.PrincipalID).
			Scan(&id, &storedSubject, &storedPrincipal, &storedRevision, &storedAuthorization, &storedCeiling, &storedEpoch, &storedReview)
		switch {
		case err == nil:
			if !bytes.Equal(storedSubject, subject[:]) || storedPrincipal != review.PrincipalID {
				return apitypes.Fail(409, "TACACS_BINDING_IDENTITY_CONFLICT")
			}
			if storedRevision != review.PrincipalRevision || storedEpoch != epoch || !bytes.Equal(storedAuthorization, authorization[:]) {
				return apitypes.Fail(409, "TACACS_BINDING_AUTHORITY_CHANGED")
			}
			if storedReview != review.ReviewSHA256 || !bytes.Equal(storedCeiling, ceiling) {
				return apitypes.Fail(409, "TACACS_BINDING_REVIEW_CHANGED")
			}
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		case !stage:
			return apitypes.Fail(404, "TACACS_BINDING_NOT_STAGED")
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM tacacs_staged_principal_bindings").Scan(&count); err != nil {
			return err
		}
		if count >= authn.MaxPrincipals {
			return apitypes.Fail(429, "TACACS_BINDING_CAPACITY_REACHED")
		}
		id = repository.NewID()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO tacacs_staged_principal_bindings VALUES(?,?,?,?,?,?,?,?,?,?,?)
		`, id, review.ProviderSHA256, subject[:], collision[:], review.PrincipalID, review.PrincipalRevision,
			authorization[:], ceiling, epoch, review.ReviewSHA256, r.now().Unix()); err != nil {
			return err
		}
		if err := r.audit(ctx, tx, authn.Claims{}, "tacacs-binding-stage", review.PrincipalID, "staged", ""); err != nil {
			return err
		}
		return r.watermark(ctx, tx)
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

func (r *Repository) tacacsBindingAuthorization(ctx context.Context, tx *sql.Tx, review TACACSPrincipalReview) ([sha256.Size]byte, error) {
	var empty [sha256.Size]byte
	var revision string
	var disabled bool
	err := tx.QueryRowContext(ctx, `
		SELECT a.revision,p.disabled FROM auth_principals a
		JOIN principals p ON p.id=a.principal_id WHERE p.id=?
	`, review.PrincipalID).Scan(&revision, &disabled)
	if errors.Is(err, sql.ErrNoRows) || disabled || err == nil && revision != review.PrincipalRevision {
		return empty, apitypes.Fail(409, "TACACS_BINDING_AUTHORITY_CHANGED")
	}
	if err != nil {
		return empty, err
	}
	caps, err := capabilities(ctx, tx, review.PrincipalID)
	if err != nil {
		return empty, err
	}
	if subset(allCapabilities(), caps) {
		return empty, apitypes.Fail(409, "TACACS_LOCAL_RECOVERY_PRINCIPAL_PROTECTED")
	}
	if !subset(review.CapabilityCeiling, caps) {
		return empty, apitypes.Fail(403, "TACACS_BINDING_CEILING_EXCEEDED")
	}
	if err := r.lastAdministrator(ctx, tx); err != nil {
		return empty, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT a.role_id,a.revision FROM auth_roles a
		JOIN principal_roles p ON p.role_id=a.role_id WHERE p.principal_id=? ORDER BY a.role_id
	`, review.PrincipalID)
	if err != nil {
		return empty, err
	}
	defer rows.Close()
	roleRevisions := [][2]string{}
	for rows.Next() {
		var role [2]string
		if err := rows.Scan(&role[0], &role[1]); err != nil {
			return empty, err
		}
		roleRevisions = append(roleRevisions, role)
	}
	if err := rows.Err(); err != nil {
		return empty, err
	}
	proof, _ := json.Marshal([]any{roleRevisions, caps})
	return sha256.Sum256(proof), nil
}

func tacacsBindingDigest(value string) bool {
	if len(value) != 2*sha256.Size || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
