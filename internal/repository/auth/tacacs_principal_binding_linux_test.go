//go:build linux

package auth

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestStagedTACACSBindingDoesNotCreateThirdPartyGrants(t *testing.T) {
	const source = "Reviewed.Reader"
	r, _ := fixture(t)
	admin := login(t, r, "admin", true)
	reader := createUser(t, r, admin, "internal-reader", roleID(t, r, admin, "Reader"))
	other := createUser(t, r, admin, "other-reader", roleID(t, r, admin, "Reader"))
	reviewFor := func(id, subject string) TACACSPrincipalReview {
		t.Helper()
		return TACACSPrincipalReview{
			ProviderSHA256:    strings.Repeat("a", 64),
			Subject:           subject,
			PrincipalID:       id,
			PrincipalRevision: tacacsTestPrincipalRevision(t, r, id),
			CapabilityCeiling: []string{"inventory.read", "state.read"},
			ReviewSHA256:      strings.Repeat("b", 64),
		}
	}
	review := reviewFor(reader, source)
	_, err := r.ReviewTACACSPrincipalBinding(t.Context(), review, false)
	wantCode(t, err, "TACACS_BINDING_NOT_STAGED")
	id, err := r.ReviewTACACSPrincipalBinding(t.Context(), review, true)
	if err != nil || id == "" {
		t.Fatal("reviewed binding was not staged", err)
	}
	for _, stage := range []bool{false, true} {
		if replay, err := r.ReviewTACACSPrincipalBinding(t.Context(), review, stage); err != nil || replay != id {
			t.Fatal("exact staged binding was not replayed", err)
		}
	}
	_, err = r.ReviewTACACSPrincipalBinding(t.Context(), reviewFor(reader, strings.ToLower(source)), false)
	wantCode(t, err, "TACACS_BINDING_IDENTITY_CONFLICT")
	_, err = r.ReviewTACACSPrincipalBinding(t.Context(), reviewFor(other, strings.ToLower(source)), true)
	wantCode(t, err, "TACACS_BINDING_IDENTITY_CONFLICT")
	_, err = r.ReviewTACACSPrincipalBinding(t.Context(), reviewFor(other, source), true)
	wantCode(t, err, "TACACS_BINDING_IDENTITY_CONFLICT")
	differentProvider := review
	differentProvider.ProviderSHA256 = strings.Repeat("c", 64)
	_, err = r.ReviewTACACSPrincipalBinding(t.Context(), differentProvider, false)
	wantCode(t, err, "TACACS_BINDING_NOT_STAGED")
	_, err = r.ReviewTACACSPrincipalBinding(t.Context(), reviewFor(admin.Claims.PrincipalID, "break-glass"), true)
	wantCode(t, err, "TACACS_LOCAL_RECOVERY_PRINCIPAL_PROTECTED")
	overreach := reviewFor(other, "external-other")
	overreach.CapabilityCeiling = []string{"access.aaa.manage"}
	_, err = r.ReviewTACACSPrincipalBinding(t.Context(), overreach, true)
	wantCode(t, err, "TACACS_BINDING_CEILING_EXCEEDED")
	if failure, err := r.Authenticate(t.Context(), authn.Login{
		Provider: "tacacs", Username: source, Password: testPassword,
	}); failure.Grant != "" || err == nil {
		t.Fatal("staging unexpectedly enabled external sign-in")
	} else {
		wantCode(t, err, "AUTH_PROVIDER_UNAVAILABLE")
	}
	login(t, r, "admin", false)
	if err := r.store.Read(t.Context(), func(ctx context.Context, q *sql.Conn) error {
		var records, authEvents, issuedForReader int
		if err := q.QueryRowContext(ctx, "SELECT count(*) FROM tacacs_staged_principal_bindings").Scan(&records); err != nil {
			return err
		}
		if err := q.QueryRowContext(ctx, "SELECT count(*) FROM auth_audit WHERE operation=? AND target_id=?",
			"tacacs-binding-stage", reader).Scan(&authEvents); err != nil {
			return err
		}
		if err := q.QueryRowContext(ctx, "SELECT count(*) FROM grants WHERE principal_id=?", reader).Scan(&issuedForReader); err != nil {
			return err
		}
		if records != 1 || authEvents != 1 || issuedForReader != 0 {
			t.Fatalf("unexpected durable effects %d bindings, %d audits, %d external grants", records, authEvents, issuedForReader)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestStagedTACACSBindingWithholdsChangedManagerAuthority(t *testing.T) {
	r, _ := fixture(t)
	admin := login(t, r, "admin", true)
	role := roleID(t, r, admin, "Reader")
	reader := createUser(t, r, admin, "bound-reader", role)
	review := TACACSPrincipalReview{
		ProviderSHA256: strings.Repeat("a", 64), Subject: "external-reader",
		PrincipalID: reader, PrincipalRevision: tacacsTestPrincipalRevision(t, r, reader),
		CapabilityCeiling: []string{"inventory.read"}, ReviewSHA256: strings.Repeat("b", 64),
	}
	if _, err := r.ReviewTACACSPrincipalBinding(t.Context(), review, true); err != nil {
		t.Fatal(err)
	}
	if err := r.store.Write(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE auth_state SET epoch=? WHERE singleton=1", repository.NewID())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, err := r.ReviewTACACSPrincipalBinding(t.Context(), review, false)
	wantCode(t, err, "TACACS_BINDING_AUTHORITY_CHANGED")

	review.ProviderSHA256 = strings.Repeat("c", 64)
	if _, err := r.ReviewTACACSPrincipalBinding(t.Context(), review, true); err != nil {
		t.Fatal(err)
	}
	if err := r.store.Write(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE auth_roles SET revision=? WHERE role_id=?", repository.NewID(), role)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, err = r.ReviewTACACSPrincipalBinding(t.Context(), review, false)
	wantCode(t, err, "TACACS_BINDING_AUTHORITY_CHANGED")

	// A new topic in the disposable fixture must still require an enabled
	// Local recovery record, even if an old binding exists.
	if err := r.store.Write(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE principals SET disabled=1 WHERE id=?", admin.Claims.PrincipalID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	review.ProviderSHA256 = strings.Repeat("d", 64)
	_, err = r.ReviewTACACSPrincipalBinding(t.Context(), review, true)
	wantCode(t, err, "LAST_LOCAL_ADMINISTRATOR")
}

func tacacsTestPrincipalRevision(t *testing.T, r *Repository, id string) string {
	t.Helper()
	var revision string
	if err := r.store.Read(t.Context(), func(ctx context.Context, q *sql.Conn) error {
		return q.QueryRowContext(ctx, "SELECT revision FROM auth_principals WHERE principal_id=?", id).Scan(&revision)
	}); err != nil {
		t.Fatal(err)
	}
	return revision
}
