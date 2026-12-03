//go:build linux

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/auth"
)

// The gateway test isolates the Web writer and injects a concurrent recipe
// save during Manager preparation. The Manager's real stage and validation
// path are covered separately by its repository test.
type profileDraftFixture struct {
	*auth.Repository
	snapshot         candidate.Snapshot
	target           candidate.AccessVLANProfileTarget
	binding          *workspaceProfileBinding
	bindingReadError error
	before           func()
	prepares         int
}

func (m *profileDraftFixture) CheckAuth(ctx context.Context, g string, check authn.Check) (authn.Claims, error) {
	if len(check.Resources) == 1 && check.Resources[0] == (apitypes.Ref{Kind: "port", ID: m.target.Object.ManagementID}) {
		check.Resources = nil
	}
	return m.Repository.CheckAuth(ctx, g, check)
}

func (m *profileDraftFixture) ReadAuth(ctx context.Context, g string, q authn.Query) (authn.Response, error) {
	b := m.target.Object
	if q.Method == "GET" && q.URI == "/api/v1/ports/"+b.ManagementID+"/access-vlan-profile-binding" {
		if _, err := m.Repository.CheckAuth(ctx, g, authn.Check{Capability: "workspace.read"}); err != nil {
			return authn.Response{}, err
		}
		if m.bindingReadError != nil {
			return authn.Response{}, m.bindingReadError
		}
		if m.binding == nil {
			return authn.Response{}, apitypes.Fail(404, "PROFILE_BINDING_NOT_FOUND")
		}
		body, err := json.Marshal(m.binding)
		return authn.Response{Status: 200, Body: body}, err
	}
	if q.Method != "GET" || q.URI != "/api/v1/ports/"+b.ManagementID {
		return m.Repository.ReadAuth(ctx, g, q)
	}
	if _, err := m.Repository.CheckAuth(ctx, g, authn.Check{Capability: "inventory.read"}); err != nil {
		return authn.Response{}, err
	}
	body, err := json.Marshal(map[string]any{
		"management_id": b.ManagementID, "ovs_uuid": b.OVSUUID, "instance_generation": b.Generation,
		"source": map[string]string{"freshness": "fresh"}, "access_vlan_profile_target": m.target,
	})
	return authn.Response{Status: 200, Body: body}, err
}

func (m *profileDraftFixture) PrepareCandidate(_ context.Context, _ string, req candidate.PrepareRequest) (candidate.Envelope, error) {
	m.prepares++
	if m.before != nil {
		m.before()
	}
	var review candidate.AccessVLANProfileOrigin
	if err := json.Unmarshal(req.Command.Payload, &review); err != nil {
		return candidate.Envelope{}, err
	}
	cmd, err := candidate.BuildAccessVLANProfileDraft(req.Envelope.Candidate, m.snapshot, m.target.Object.ManagementID,
		review.TargetRevision, req.ProfileVLANTag, req.Command.RequestID)
	if err != nil {
		return candidate.Envelope{}, err
	}
	out, err := candidate.Prepare(req.Envelope, cmd, m.snapshot)
	if err == nil {
		if review.BindingRevision != "" {
			out.Candidate.Intents[0].AccessVLANProfile = &review
		}
		out.Sign(bytes.Repeat([]byte{1}, 32))
	}
	return out, err
}

func TestProfileDraftGatewayRechecksRecipeInCandidateWriter(t *testing.T) {
	h, gateway, store := browserFixture(t)
	b := candidate.Binding{
		Table: "Port", ManagementID: repository.NewID(), OVSUUID: repository.NewID(), Generation: repository.NewID(),
	}
	mode, tag := "access", 100
	p := candidate.Port{
		Binding: b, VLAN: candidate.VLAN{Mode: &mode, Tag: &tag, Trunks: []int{}, CVLANs: []int{}},
		Known: true, SchemaSupported: true, Modes: []string{"access"}, Dependency: "exact-member",
		Authority: "local-managed", MemberKindsSupported: true, Members: []string{repository.NewID()},
	}
	snapshot := candidate.Snapshot{
		Generation: b.Generation, Schema: "schema", Revision: "native-revision", Policy: "reviewed-policy",
		Ports: map[string]candidate.Port{b.ManagementID: p},
	}
	target, ok := candidate.AccessVLANProfileTargetFor(p, snapshot.Schema)
	if !ok {
		t.Fatal("invalid authorized target fixture")
	}
	manager := &profileDraftFixture{Repository: gateway.manager.(*auth.Repository), snapshot: snapshot, target: target}
	gateway.manager = manager
	workspace, err := NewWorkspace(store, manager)
	if err != nil {
		t.Fatal(err)
	}
	gateway.WithWorkspace(workspace)
	cookie, csrf, session := browserLogin(t, h)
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
	nowID := func() string { return apitypes.RequestID(time.Now()) }
	const profiles = "/access-vlan-profiles"
	created := do("POST", profiles, nowID(), "", map[string]any{"name": "Synthetic access", "vlan_tag": 110})
	var recipe accessVLANProfile
	if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &recipe) != nil {
		t.Fatal("could not create Profile", created.Code)
	}
	type draftReview struct {
		Candidate string                            `json:"candidate_id"`
		Revision  string                            `json:"candidate_revision"`
		Profile   accessVLANProfile                 `json:"profile"`
		Target    candidate.AccessVLANProfileTarget `json:"target"`
	}
	path := "/ports/" + b.ManagementID + "/access-vlan-profile-draft"
	preview := func() draftReview {
		t.Helper()
		out := do("GET", path+"?profile_id="+recipe.ID+"&profile_revision="+recipe.Revision, "", "", nil)
		var review draftReview
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &review) != nil || review.Target != target || review.Profile != recipe {
			t.Fatal("Profile review unavailable", out.Code, out.Body.String())
		}
		return review
	}
	stage := func(review draftReview, id string) *httptest.ResponseRecorder {
		return do("PATCH", path, id, `"`+review.Revision+`"`, map[string]any{
			"profile_id": review.Profile.ID, "profile_revision": review.Profile.Revision, "target_revision": review.Target.Revision,
		})
	}
	original := preview()
	attempt := nowID()
	manager.before = func() {
		manager.before = nil
		updated := do("PATCH", profiles+"/"+recipe.ID, nowID(), `"`+recipe.Revision+`"`,
			map[string]any{"name": recipe.Name, "vlan_tag": 120})
		if updated.Code != 200 || json.Unmarshal(updated.Body.Bytes(), &recipe) != nil {
			t.Fatal("could not update the Profile during draft preparation", updated.Code)
		}
	}
	rejected := stage(original, attempt)
	if rejected.Code != 409 || !bytes.Contains(rejected.Body.Bytes(), []byte("PROFILE_REVISION_CHANGED")) {
		t.Fatal("the reviewed Profile was replaced during draft preparation", rejected.Code, rejected.Body.String())
	}
	if out := do("GET", "/requests/"+attempt+"?domain=workspace&epoch="+epoch, "", "", nil); out.Code != 404 {
		t.Fatal("rejected draft produced a receipt", out.Code)
	}
	fresh := preview()
	if fresh.Revision != original.Revision {
		t.Fatal("rejected draft changed the Candidate")
	}
	id := nowID()
	staged := stage(fresh, id)
	var c candidate.Candidate
	if staged.Code != 200 || json.Unmarshal(staged.Body.Bytes(), &c) != nil || c.ID != fresh.Candidate || c.Revision == fresh.Revision ||
		len(c.Intents) != 1 || c.Intents[0].Object != b || *c.Intents[0].Value.Tag != 120 ||
		*c.Intents[0].Before.Tag != 100 || manager.prepares != 2 || *p.VLAN.Tag != 100 {
		t.Fatal("wrong ordinary Candidate staged", staged.Code, staged.Body.String())
	}
	replay := stage(fresh, id)
	if replay.Code != 200 || replay.Header().Get("Idempotency-Replayed") != "true" ||
		replay.Body.String() != staged.Body.String() || manager.prepares != 2 {
		t.Fatal("duplicate request staged again", replay.Code)
	}
	receipt := do("GET", "/requests/"+id+"?domain=workspace&epoch="+epoch, "", "", nil)
	var originalReceipt apitypes.Receipt
	if receipt.Code != 200 || json.Unmarshal(receipt.Body.Bytes(), &originalReceipt) != nil || originalReceipt.Resource == nil ||
		*originalReceipt.Resource != (apitypes.Ref{Kind: "candidate", ID: c.ID}) || originalReceipt.State != "completed" ||
		originalReceipt.Effect != "linked-resource" || originalReceipt.Job != nil {
		t.Fatal("draft did not return the original workspace receipt", receipt.Code)
	}
}
