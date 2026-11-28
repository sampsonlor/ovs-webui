package auth

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

func TestLifecycleObservationRequiresInventoryAndState(t *testing.T) {
	r, _ := fixture(t)
	admin := login(t, r, "admin", true)
	query := authn.Query{Method: "GET", URI: "/api/v1/ovs-lifecycle/evidence"}
	result, err := r.ReadAuth(t.Context(), admin.Grant, query)
	if err != nil || result.Status != 200 {
		t.Fatalf("default lifecycle observation: %#v, %v", result, err)
	}
	var status lifecycle.LiveStatus
	if err := json.Unmarshal(result.Body, &status); err != nil ||
		status.Database.Identity != lifecycle.ProofUnknown ||
		status.Binding.State != lifecycle.ProofUnknown ||
		status.Package.State != lifecycle.ProofUnknown || status.Preflight != nil {
		t.Fatalf("unconfigured source advertised native evidence: %s, %v", result.Body, err)
	}
	token := execute(t, r, admin, "POST", "/tokens", map[string]any{
		"name": "lifecycle-state-only", "scopes": []string{"state.read"},
		"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}, "")
	var minted struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(token.Body, &minted); err != nil || minted.Secret == "" {
		t.Fatal("failed to create synthetic scoped access")
	}
	loads := 0
	view := lifecycle.NewPreflightObserver(nil, nil, nil, nil)
	view.WithReviewedTransition(func(context.Context) *lifecycle.ReviewedTransition {
		loads++
		return nil
	})
	r.WithLifecycleObservation(view)
	_, err = r.ReadAuth(t.Context(), minted.Secret, query)
	wantCode(t, err, "CAPABILITY_DENIED")
	if loads != 0 {
		t.Fatal("unauthorized reader loaded the root transition")
	}
	browserSelection := query
	browserSelection.URI += "?expected_generation_id=00000000-0000-4000-8000-000000000099"
	if _, err := r.ReadAuth(t.Context(), admin.Grant, browserSelection); err == nil || loads != 0 {
		t.Fatal("browser-selected review input reached the root observer")
	}
	result, err = r.ReadAuth(t.Context(), admin.Grant, query)
	if err != nil || result.Status != 200 || loads != 1 {
		t.Fatalf("authorized review observation was not reached exactly once: %v", err)
	}
	if err := json.Unmarshal(result.Body, &status); err != nil || status.Preflight == nil ||
		status.Preflight.Reason != "reviewed-transition-unavailable" || status.Preflight.TargetVersion != "" {
		t.Fatalf("missing configured review produced misleading evidence: %s", result.Body)
	}
}
