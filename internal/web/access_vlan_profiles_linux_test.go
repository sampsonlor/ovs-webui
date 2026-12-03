//go:build linux

package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestAccessVLANProfileHTTPKeepsImmutableOwnerScopedRevisions(t *testing.T) {
	h, gateway, store := browserFixture(t)
	workspace, err := NewWorkspace(store, gateway.manager)
	if err != nil {
		t.Fatal(err)
	}
	gateway.WithWorkspace(workspace)
	cookie, csrf, session := browserLogin(t, h)
	epochs := session["request_epochs"].(map[string]any)
	workspaceEpoch := epochs["workspace"].(string)
	const origin = "https://console.example"
	const collection = "/access-vlan-profiles"
	command := func(method, path, requestID, tag, epoch, actorCookie, actorCSRF string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		body["request_id"] = requestID
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, origin+"/api/v1"+path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("Cookie", sessionCookie+"="+actorCookie)
		r.Header.Set("X-OVS-CSRF-Token", actorCSRF)
		r.Header.Set("Idempotency-Key", requestID)
		r.Header.Set("X-OVS-Request-Epoch", epoch)
		if tag != "" {
			r.Header.Set("If-Match", tag)
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		return out
	}
	get := func(path, actor string) *httptest.ResponseRecorder {
		return browserCall(h, "GET", path, nil, actor, "", "")
	}
	expectProfile := func(response *httptest.ResponseRecorder, status, version, vlan int) accessVLANProfile {
		t.Helper()
		var profile accessVLANProfile
		if response.Code != status || json.Unmarshal(response.Body.Bytes(), &profile) != nil ||
			profile.Version != version || profile.Tag != vlan || profile.ManagedField != "Port.tag" ||
			response.Header().Get("ETag") != `"`+profile.Revision+`"` {
			t.Fatal("unexpected access VLAN Profile response", response.Code, response.Body.String())
		}
		return profile
	}

	if out := get(collection, ""); out.Code != 401 {
		t.Fatal("anonymous reader received Profile metadata", out.Code)
	}
	if empty := get(collection, cookie); empty.Code != 200 || empty.Body.String() != `{"items":[]}` {
		t.Fatal("unexpected initial Profile collection", empty.Code)
	}
	write := func(method, path, requestID, tag string, vlan int) *httptest.ResponseRecorder {
		return command(method, path, requestID, tag, workspaceEpoch, cookie, csrf,
			map[string]any{"name": "实验室接入", "vlan_tag": vlan})
	}
	nowID := func() string { return apitypes.RequestID(time.Now()) }
	createID := nowID()
	first := expectProfile(write("POST", collection, createID, "", 24), 201, 1, 24)
	path := collection + "/" + first.ID
	revisionPath := path + "/revisions/" + first.Revision
	tag := `"` + first.Revision + `"`
	if first.Name != "实验室接入" || expectProfile(get(path, cookie), 200, 1, 24) != first {
		t.Fatal("current ordinal or saved Profile values changed at read")
	}
	if redundant := write("POST", collection, createID, "", 24); redundant.Code != 201 ||
		redundant.Header().Get("Idempotency-Replayed") != "true" || expectProfile(redundant, 201, 1, 24) != first {
		t.Fatal("duplicate create did not recover original revision")
	}
	second := expectProfile(write("PATCH", path, nowID(), tag, 362), 200, 2, 362)
	if second.ID != first.ID || second.Revision == first.Revision ||
		expectProfile(get(revisionPath, cookie), 200, 1, 24) != first {
		t.Fatal("later Profile edit rewrote its immutable revision")
	}
	if out := write("PATCH", path, nowID(), tag, 301); out.Code != 412 || !bytes.Contains(out.Body.Bytes(), []byte("ETAG_MISMATCH")) {
		t.Fatal("stale profile write was accepted", out.Code)
	}
	if out := write("POST", collection, nowID(), "", 4095); out.Code != 422 {
		t.Fatal("out-of-range VLAN was accepted", out.Code)
	}
	createReceipt := "/requests/" + createID + "?domain=workspace&epoch=" + workspaceEpoch
	original := get(createReceipt, cookie)
	var receipt apitypes.Receipt
	if original.Code != 200 || json.Unmarshal(original.Body.Bytes(), &receipt) != nil ||
		receipt.Resource == nil || *receipt.Resource != (apitypes.Ref{Kind: accessVLANProfileKind, ID: first.ID}) ||
		receipt.State != "completed" || receipt.Job != nil || bytes.Contains(original.Body.Bytes(), []byte(first.Name)) {
		t.Fatal("receipt did not recover the original linked Profile safely", original.Code)
	}

	req := httptest.NewRequest(http.MethodGet, origin+"/api/v1"+path, nil)
	req.Header.Set("Cookie", sessionCookie+"="+cookie)
	subject, err := gateway.Authenticate(context.Background(), req)
	if err != nil {
		t.Fatal("fixture applicant unavailable")
	}
	err = gateway.Allow(context.Background(), subject, "workspace.read", []apitypes.Ref{
		{Kind: accessVLANProfileKind, ID: first.ID}, {Kind: "port", ID: repository.NewID()},
	})
	if err == nil {
		t.Fatal("Web Profile authority discarded an unrelated scoped target")
	}

	if out := browserCall(h, "POST", "/session/reauthentication", map[string]any{"password": browserPassword}, cookie, csrf, origin); out.Code != 200 {
		t.Fatal("fixture admin could not reauthenticate", out.Code)
	}
	roleCatalog := get("/roles", cookie)
	var roles struct {
		Items []struct{ ID, Name string }
	}
	if roleCatalog.Code != 200 || json.Unmarshal(roleCatalog.Body.Bytes(), &roles) != nil {
		t.Fatal("fixture roles unavailable", roleCatalog.Code)
	}
	roleID := ""
	for _, role := range roles.Items {
		if role.Name == "NetworkAdmin" {
			roleID = role.ID
		}
	}
	if roleID == "" {
		t.Fatal("fixture NetworkAdmin role unavailable")
	}
	managementEpoch := epochs["management"].(string)
	if out := command("POST", "/users", nowID(), "", managementEpoch, cookie, csrf, map[string]any{
		"username": "profile-other", "password": browserPassword, "role_ids": []string{roleID},
	}); out.Code != 202 {
		t.Fatal("fixture second account could not be added", out.Code)
	}
	login := browserCall(h, "POST", "/sessions", map[string]any{"provider": "local", "username": "profile-other", "password": browserPassword}, "", "", origin)
	if login.Code != 201 || len(login.Result().Cookies()) != 1 {
		t.Fatal("fixture second account could not sign in", login.Code)
	}
	otherCookie := login.Result().Cookies()[0].Value
	var otherSession struct {
		CSRFToken     string            `json:"csrf_token"`
		RequestEpochs map[string]string `json:"request_epochs"`
	}
	if json.Unmarshal(login.Body.Bytes(), &otherSession) != nil || otherSession.CSRFToken == "" {
		t.Fatal("fixture second workspace unavailable")
	}
	for _, private := range []string{path, revisionPath, createReceipt} {
		if out := get(private, otherCookie); out.Code != 404 {
			t.Fatal("second account accessed private Profile evidence", out.Code)
		}
	}
	if out := get(collection, otherCookie); out.Code != 200 || out.Body.String() != `{"items":[]}` {
		t.Fatal("second account's Profile collection leaked another owner's metadata", out.Code)
	}
	if out := command(http.MethodPatch, path, nowID(), `"`+second.Revision+`"`,
		otherSession.RequestEpochs["workspace"], otherCookie, otherSession.CSRFToken,
		map[string]any{"name": "unrelated", "vlan_tag": 300}); out.Code != 404 {
		t.Fatal("second account could mutate first owner's Profile", out.Code)
	}
	if err := store.Read(context.Background(), func(ctx context.Context, q *sql.Conn) error {
		var n int
		if err := q.QueryRowContext(ctx, "SELECT count(*) FROM candidate_workspaces").Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Fatal("Profile recipe creation staged a Candidate")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
