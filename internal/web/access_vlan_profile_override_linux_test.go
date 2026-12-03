package web

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/auth"
)

func TestProfileOverrideGatewayAuditReceiptAndConcurrentReapply(t *testing.T) {
	h, gateway, store := browserFixture(t)
	port := candidate.Binding{Table: "Port", ManagementID: repository.NewID(), OVSUUID: repository.NewID(), Generation: repository.NewID()}
	mode, nativeTag := "access", 121
	p := candidate.Port{Binding: port, VLAN: candidate.VLAN{Mode: &mode, Tag: &nativeTag, Trunks: []int{}, CVLANs: []int{}},
		Known: true, SchemaSupported: true, Modes: []string{"access"}, Dependency: "exact-member",
		Authority: "local-managed", MemberKindsSupported: true, Members: []string{repository.NewID()}}
	snapshot := candidate.Snapshot{Generation: port.Generation, Schema: "schema", Revision: "native", Policy: "policy",
		Ports: map[string]candidate.Port{port.ManagementID: p}}
	target, ok := candidate.AccessVLANProfileTargetFor(p, snapshot.Schema)
	if !ok {
		t.Fatal("invalid fixture Port")
	}
	manager := &profileDraftFixture{Repository: gateway.manager.(*auth.Repository), snapshot: snapshot, target: target}
	gateway.manager = manager
	workspace, err := NewWorkspace(store, manager)
	if err != nil {
		t.Fatal(err)
	}
	gateway.WithWorkspace(workspace)
	cookie, csrf, session := browserLogin(t, h)
	owner := session["principal_id"].(string)
	epoch := session["request_epochs"].(map[string]any)["workspace"].(string)
	do := func(method, path, requestID, etag string, payload map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		var body []byte
		if payload != nil {
			payload["request_id"] = requestID
			body, _ = json.Marshal(payload)
		}
		r := httptest.NewRequest(method, "https://console.example/api/v1"+path, bytes.NewReader(body))
		r.Header.Set("Cookie", sessionCookie+"="+cookie)
		if payload != nil {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "https://console.example")
			r.Header.Set("X-OVS-CSRF-Token", csrf)
			r.Header.Set("Idempotency-Key", requestID)
			r.Header.Set("X-OVS-Request-Epoch", epoch)
		}
		if etag != "" {
			r.Header.Set("If-Match", etag)
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		return out
	}
	id := func() string { return apitypes.RequestID(time.Now()) }
	created := do("POST", "/access-vlan-profiles", id(), "", map[string]any{"name": "Synthetic pinned override", "vlan_tag": 120})
	var recipe accessVLANProfile
	if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &recipe) != nil {
		t.Fatal("create fixture recipe", created.Code, created.Body.String())
	}
	binding := &workspaceProfileBinding{State: "attached", Object: port, Revision: repository.NewID(),
		ProfileID: recipe.ID, ProfileRevision: recipe.Revision, Tag: recipe.Tag}
	manager.binding = binding
	portPath := "/ports/" + port.ManagementID
	overridePath := portPath + "/access-vlan-profile-override"
	reviewPath := overridePath + "?binding_revision=" + binding.Revision
	stagePath := portPath + "/access-vlan-profile-draft"
	draftURL := stagePath + "?profile_id=" + recipe.ID + "&profile_revision=" + recipe.Revision + "&binding_revision=" + binding.Revision
	command := func(action string) map[string]any {
		out := map[string]any{"object": port, "binding_revision": binding.Revision, "action": action,
			"observed_vlan_tag": nil, "target_revision": nil}
		if action == "accept-current" {
			out["observed_vlan_tag"], out["target_revision"] = nativeTag, target.Revision
		}
		return out
	}
	draft := func() string {
		t.Helper()
		result := do("GET", draftURL, "", "", nil)
		var body struct {
			Revision string `json:"candidate_revision"`
		}
		if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &body) != nil || body.Revision == "" {
			t.Fatal("could not review reapply", result.Code, result.Body.String())
		}
		return body.Revision
	}
	stage := func(revision string) *httptest.ResponseRecorder {
		return do("PATCH", stagePath, id(), `"`+revision+`"`, map[string]any{
			"profile_id": recipe.ID, "profile_revision": recipe.Revision, "binding_revision": binding.Revision, "target_revision": target.Revision,
		})
	}
	initial := do("GET", reviewPath, "", "", nil)
	if initial.Code != 200 || initial.Header().Get("ETag") != `"`+binding.Revision+`"` {
		t.Fatal("override review did not supply a strong empty-state ETag", initial.Code, initial.Body.String())
	}
	stale := command("accept-current")
	stale["target_revision"] = strings.Repeat("b", 64)
	rejection := do("PATCH", overridePath, id(), initial.Header().Get("ETag"), stale)
	if rejection.Code != 409 || !bytes.Contains(rejection.Body.Bytes(), []byte("PROFILE_OVERRIDE_TARGET_CHANGED")) {
		t.Fatal("stale target was accepted", rejection.Code, rejection.Body.String())
	}
	acceptID := id()
	var accepted profileOverrideView
	manager.before = func() {
		manager.before = nil
		accept := do("PATCH", overridePath, acceptID, initial.Header().Get("ETag"), command("accept-current"))
		if accept.Code != 200 || json.Unmarshal(accept.Body.Bytes(), &accepted) != nil ||
			accepted.EventID == nil || accepted.OverrideTag == nil || *accepted.OverrideTag != nativeTag {
			t.Fatal("override did not commit during reapply preparation", accept.Code, accept.Body.String())
		}
	}
	if out := stage(draft()); out.Code != 409 || !bytes.Contains(out.Body.Bytes(), []byte("PROFILE_OVERRIDE_CLEAR_REQUIRED")) {
		t.Fatal("reapply writer ignored the concurrent override", out.Code, out.Body.String())
	}
	audit := do("GET", overridePath+"/events/"+*accepted.EventID+"?binding_revision="+binding.Revision, "", "", nil)
	var event profileOverrideEvent
	if audit.Code != 200 || json.Unmarshal(audit.Body.Bytes(), &event) != nil || event.OwnerID != owner ||
		event.RequestID != acceptID || event.RequestEpoch != epoch || event.Object != port {
		t.Fatal("workspace event did not match the original request", audit.Code, audit.Body.String())
	}
	receiptPath := "/requests/" + acceptID + "?domain=workspace&epoch=" + epoch
	receipt := do("GET", receiptPath, "", "", nil)
	var original apitypes.Receipt
	if receipt.Code != 200 || json.Unmarshal(receipt.Body.Bytes(), &original) != nil || original.Job != nil ||
		original.Resource == nil || original.Resource.ID != event.ID || original.State != "completed" {
		t.Fatal("override event lacked its original terminal receipt", receipt.Code, receipt.Body.String())
	}
	cleared := do("PATCH", overridePath, id(), `"`+accepted.Revision+`"`, command("clear"))
	var clearedView profileOverrideView
	if cleared.Code != 200 || json.Unmarshal(cleared.Body.Bytes(), &clearedView) != nil || clearedView.OverrideTag != nil {
		t.Fatal("exact override did not clear", cleared.Code, cleared.Body.String())
	}
	if out := stage(draft()); out.Code != 200 {
		t.Fatal("cleared override continued blocking the pinned reapply", out.Code, out.Body.String())
	}
	if out := do("PATCH", overridePath, id(), `"`+clearedView.Revision+`"`, command("accept-current")); out.Code != 409 ||
		!bytes.Contains(out.Body.Bytes(), []byte("PROFILE_OVERRIDE_REAPPLY_IN_PROGRESS")) {
		t.Fatal("override bypassed a staged reapply", out.Code, out.Body.String())
	}
	manager.bindingReadError = apitypes.Fail(503, "OBJECT_AUTHORITY_UNAVAILABLE")
	if paused := do("GET", receiptPath, "", "", nil); paused.Code != 503 ||
		!bytes.Contains(paused.Body.Bytes(), []byte("OBJECT_AUTHORITY_UNAVAILABLE")) {
		t.Fatal("unavailable binding authority was treated as detachment", paused.Code, paused.Body.String())
	}
	manager.bindingReadError = nil
	manager.binding = nil
	receipt = do("GET", receiptPath, "", "", nil)
	if receipt.Code != 200 || json.Unmarshal(receipt.Body.Bytes(), &original) != nil ||
		original.Effect != "historical-resource" || original.Resource != nil {
		t.Fatal("detached override receipt still projected a live resource", receipt.Code, receipt.Body.String())
	}
	manager.binding = &workspaceProfileBinding{State: binding.State, Object: port, Revision: repository.NewID(),
		ProfileID: recipe.ID, ProfileRevision: recipe.Revision, Tag: recipe.Tag}
	fresh := do("GET", overridePath+"?binding_revision="+manager.binding.Revision, "", "", nil)
	var freshView profileOverrideView
	if fresh.Code != 200 || json.Unmarshal(fresh.Body.Bytes(), &freshView) != nil || freshView.OverrideTag != nil || freshView.EventID != nil {
		t.Fatal("new binding inherited the old override event", fresh.Code, fresh.Body.String())
	}
}
