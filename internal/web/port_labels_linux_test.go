//go:build linux

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/auth"
)

// Uses real Manager credentials and capability checks with a controlled
// inventory observation. No native operation is offered by this fixture.
type userPortLabelManager struct {
	*auth.Repository
	mu               sync.Mutex
	port             string
	generation       string
	freshness        string
	retired          bool
	missing          bool
	denyWrite        bool
	revokeAfterReads int
}

func (m *userPortLabelManager) CheckAuth(ctx context.Context, credential string, check authn.Check) (authn.Claims, error) {
	exact := len(check.Resources) == 1 && check.Resources[0] == (apitypes.Ref{Kind: "port", ID: m.port})
	if exact {
		check.Resources = nil
	}
	claims, err := m.Repository.CheckAuth(ctx, credential, check)
	if err != nil {
		return claims, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if check.Capability == "workspace.write" && m.denyWrite {
		return authn.Claims{}, apitypes.Fail(403, "CAPABILITY_DENIED")
	}
	if exact && m.retired {
		return authn.Claims{}, apitypes.Fail(404, "NOT_FOUND")
	}
	return claims, nil
}

func (m *userPortLabelManager) ReadAuth(ctx context.Context, credential string, query authn.Query) (authn.Response, error) {
	inventory := query.URI == "/api/v1/inventory"
	if query.Method != "GET" || !inventory && query.URI != "/api/v1/ports/"+m.port {
		return m.Repository.ReadAuth(ctx, credential, query)
	}
	for _, capability := range []string{"state.read", "inventory.read"} {
		if _, err := m.Repository.CheckAuth(ctx, credential, authn.Check{Capability: capability}); err != nil {
			return authn.Response{}, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	source := map[string]any{"provider_id": "ovsdb", "authority": "ovsdb", "freshness": m.freshness,
		"confidence": "proven", "observed_at": time.Now().UTC()}
	if inventory {
		body, err := json.Marshal(map[string]any{
			"instance_generation": m.generation, "resource_kind": "inventory",
			"availability": "complete", "reconciliation_state": "confirmed", "source": source,
		})
		return authn.Response{Status: 200, Body: body}, err
	}
	if m.retired || m.missing {
		return authn.Response{}, apitypes.Fail(404, "NOT_FOUND")
	}
	if m.revokeAfterReads > 0 {
		m.revokeAfterReads--
		if m.revokeAfterReads == 0 {
			m.denyWrite = true
		}
	}
	body, err := json.Marshal(map[string]any{
		"id": m.port, "management_id": m.port, "instance_generation": m.generation, "resource_kind": "port",
		"source": source,
	})
	return authn.Response{Status: 200, Body: body}, err
}

func TestUserPortLabelHTTPChecksCurrentGenerationAndRecoversOriginalReceipt(t *testing.T) {
	h, gateway, store := browserFixture(t)
	manager := &userPortLabelManager{
		Repository: gateway.manager.(*auth.Repository), port: repository.NewID(),
		generation: repository.NewID(), freshness: "fresh",
	}
	gateway.manager = manager
	workspace, err := NewWorkspace(store, manager)
	if err != nil {
		t.Fatal(err)
	}
	gateway.WithWorkspace(workspace)
	cookie, csrf, session := browserLogin(t, h)
	epoch := session["request_epochs"].(map[string]any)["workspace"].(string)
	path := "/ports/" + manager.port + "/user-label"
	read := func() *httptest.ResponseRecorder { return browserCall(h, "GET", path, nil, cookie, "", "") }
	write := func(id, value, revision, generation string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]string{"request_id": id, "expected_generation": generation, "label": value})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("PATCH", "https://console.example/api/v1"+path, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://console.example")
		r.Header.Set("Cookie", sessionCookie+"="+cookie)
		r.Header.Set("X-OVS-CSRF-Token", csrf)
		r.Header.Set("Idempotency-Key", id)
		r.Header.Set("X-OVS-Request-Epoch", epoch)
		r.Header.Set("If-Match", revision)
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		return out
	}
	initial := read()
	if initial.Code != 200 || initial.Header().Get("ETag") == "" {
		t.Fatal("initial read or ETag unavailable", initial.Code)
	}
	id := apitypes.RequestID(time.Now())
	tag := initial.Header().Get("ETag")
	originalGeneration := manager.generation
	first := write(id, "新标签", tag, originalGeneration)
	if first.Code != 200 || first.Header().Get("ETag") == tag || !bytes.Contains(first.Body.Bytes(), []byte("新标签")) {
		t.Fatal("write did not return an updated scoped label", first.Code)
	}
	replay := write(id, "新标签", tag, originalGeneration)
	if replay.Code != 200 || replay.Header().Get("Idempotency-Replayed") != "true" || replay.Body.String() != first.Body.String() {
		t.Fatal("exact replay did not return the original effect", replay.Code)
	}
	mismatch := write(id, "changed", tag, originalGeneration)
	if mismatch.Code != 409 {
		t.Fatal("idempotency accepted changed content", mismatch.Code)
	}
	stale := write(apitypes.RequestID(time.Now()), "stale", tag, originalGeneration)
	if stale.Code != 412 || !bytes.Contains(stale.Body.Bytes(), []byte(`"command_effect":"not-started"`)) {
		t.Fatal("stale strong ETag did not produce an explicit precondition rejection", stale.Code)
	}
	receiptPath := "/requests/" + id + "?domain=workspace&epoch=" + epoch
	receipt := func() *httptest.ResponseRecorder { return browserCall(h, "GET", receiptPath, nil, cookie, "", "") }
	if out := receipt(); out.Code != 200 || bytes.Contains(out.Body.Bytes(), []byte("新标签")) {
		t.Fatal("receipt did not return current scoped metadata only", out.Code)
	}
	// Revoke during the in-writer inventory await, after preparation and the
	// first receipt reauthorization have completed.
	manager.mu.Lock()
	manager.revokeAfterReads = 3
	manager.mu.Unlock()
	revokedID := apitypes.RequestID(time.Now())
	if out := write(revokedID, "denied", first.Header().Get("ETag"), originalGeneration); out.Code != 403 {
		t.Fatal("writer admitted a revoked permission", out.Code)
	}
	if out := read(); out.Code != 200 || out.Body.String() != first.Body.String() {
		t.Fatal("revoked write changed the label", out.Code)
	}
	if out := browserCall(h, "GET", "/requests/"+revokedID+"?domain=workspace&epoch="+epoch, nil, cookie, "", ""); out.Code != 404 {
		t.Fatal("revoked write created a receipt", out.Code)
	}
	if out := receipt(); out.Code != 200 {
		t.Fatal("loss of write capability hid the authorized original outcome", out.Code)
	}
	manager.mu.Lock()
	manager.denyWrite = false
	manager.missing = true
	manager.mu.Unlock()
	if out := receipt(); out.Code != 503 {
		t.Fatal("an ambiguous Port lookup pretended to be historical", out.Code)
	}
	manager.mu.Lock()
	manager.missing = false
	manager.freshness = "stale"
	manager.mu.Unlock()
	if out := read(); out.Code != 503 {
		t.Fatal("stale inventory exposed label", out.Code)
	}
	if out := receipt(); out.Code != 503 {
		t.Fatal("stale inventory exposed receipt", out.Code)
	}
	manager.mu.Lock()
	manager.freshness = "fresh"
	manager.generation = repository.NewID()
	manager.mu.Unlock()
	if out := read(); out.Code != 200 || bytes.Contains(out.Body.Bytes(), []byte("新标签")) {
		t.Fatal("label crossed instance generation", out.Code)
	}
	checkHistorical := func(out *httptest.ResponseRecorder) {
		t.Helper()
		var original apitypes.Receipt
		if err := json.Unmarshal(out.Body.Bytes(), &original); out.Code != 200 || err != nil ||
			original.RequestID != id || original.Epoch != epoch || original.State != "completed" ||
			original.Effect != "historical-resource" || original.Resource != nil || original.Job != nil ||
			bytes.Contains(out.Body.Bytes(), []byte("新标签")) {
			t.Fatal("historical scope did not produce the minimal original terminal receipt", out.Code)
		}
	}
	checkHistorical(receipt())
	if out := write(id, "新标签", tag, originalGeneration); out.Code != 409 {
		t.Fatal("prior write replay was not fenced on its original generation", out.Code)
	}
	manager.mu.Lock()
	manager.generation, manager.retired = originalGeneration, true
	manager.mu.Unlock()
	checkHistorical(receipt())
	manager.mu.Lock()
	manager.freshness = "stale"
	manager.mu.Unlock()
	if out := receipt(); out.Code != 503 {
		t.Fatal("retired scope with stale corroboration became terminal", out.Code)
	}
}
