package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apidto"
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
)

const localAAAResourceID = "25123776-e894-4415-87c2-edddf7cf614e"

func (r *Repository) localAAAStatus(ctx context.Context, tx *sql.Tx, c authn.Claims) (apidto.LocalAAAStatus, error) {
	state, administrator := "local-only", "present"
	if err := r.lastAdministrator(ctx, tx); err != nil {
		var denied *apitypes.Problem
		if !errors.As(err, &denied) || denied.Code != "LAST_LOCAL_ADMINISTRATOR" {
			return apidto.LocalAAAStatus{}, err
		}
		state, administrator = "degraded", "missing"
	}
	observedAt := r.now().UTC()
	observed, err := observedAt.MarshalJSON()
	if err != nil {
		return apidto.LocalAAAStatus{}, err
	}
	view := apidto.LocalAAAStatus{
		Id:    localAAAResourceID,
		State: state, ResourceKind: "aaa", Sequence: "0", AllowedActions: []string{},
		Source: apidto.Source{ProviderId: "manager-auth", Authority: "local-auth-policy", ObservedAt: observed,
			Freshness: "fresh", Confidence: "proven"},
		ActiveChain: []string{"local"}, LocalAdministrator: administrator, FallbackMode: "manual-local-sign-in",
		TacacsStatus: "unavailable", TacacsReason: "AUTH_PROVIDER_UNAVAILABLE", ProviderTest: "not-supported",
	}
	if state == "local-only" && c.CredentialKind == "grant" && subset(allCapabilities(), c.Capabilities) {
		view.LocalAdminSignInAt, err = localAdminSignInAt(ctx, tx, c, observedAt)
	}
	return view, err
}

func localSignInEvidenceKey(credentialID string) string {
	return fmt.Sprintf("local-sign-in:%x", sha256.Sum256([]byte("ovs-webui/local-sign-in/v1\x00"+credentialID)))
}

// Only the successful Local password path records this marker. Existing
// records without the marker cannot attest how a grant was authenticated.
func (r *Repository) auditLocalSignIn(ctx context.Context, tx *sql.Tx, c authn.Claims) error {
	record := evidence.Record{
		Collection: "audit", Origin: "Manager", Actor: c.PrincipalID, Credential: c.CredentialID,
		Operation: "authenticate", Result: "success", Created: r.now(),
		Object: &apitypes.Ref{Kind: "security-resource", ID: c.PrincipalID},
	}
	if subset(allCapabilities(), c.Capabilities) {
		record.DedupKey = localSignInEvidenceKey(c.CredentialID)
	}
	return r.appendAudit(ctx, tx, record, c.PrincipalID)
}

func localAdminSignInAt(ctx context.Context, tx *sql.Tx, c authn.Claims, observedAt time.Time) (apidto.DateTime, error) {
	var document, verifier []byte
	err := tx.QueryRowContext(ctx, `
		SELECT e.document, p.password_verifier
		FROM evidence_records e JOIN principals p ON p.id=? AND p.disabled=0
		WHERE e.collection='audit' AND e.source='Manager' AND e.dedup_key=? AND e.operation='authenticate'
	`, c.PrincipalID, localSignInEvidenceKey(c.CredentialID)).Scan(&document, &verifier)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if _, _, valid := parsePasswordVerifier(verifier); !valid {
		return "", nil
	}
	var record evidence.Record
	if json.Unmarshal(document, &record) != nil || record.Collection != "audit" || record.Origin != "Manager" ||
		record.Operation != "authenticate" || record.Result != "success" || record.Actor != c.PrincipalID ||
		record.Credential != c.CredentialID || record.Created.Before(c.IssuedAt) || record.Created.After(observedAt) {
		return "", nil
	}
	return apidto.DateTime(c.IssuedAt.Format(time.RFC3339)), nil
}
