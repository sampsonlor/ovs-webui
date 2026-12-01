package auth

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/queryview"
)

func TestManagerNavigationReadDispatchAndCredentialFence(t *testing.T) {
	r, _ := fixture(t)
	r.WithInventory(inventory.New(nil))
	admin := login(t, r, "admin", false)
	role := roleID(t, r, admin, "Administrator")
	createUser(t, r, admin, "navigation-reader", role)
	other := login(t, r, "navigation-reader", false)
	a, _ := seedJob(t, r, admin, "queued")
	b, _ := seedJob(t, r, admin, "queued")
	seedJob(t, r, other, "queued")

	read := func(actor authn.LoginResult, uri string, dest any) {
		t.Helper()
		res, err := r.ReadAuth(t.Context(), actor.Grant, authn.Query{Method: http.MethodGet, URI: "/api/v1" + uri})
		if err != nil || res.Status != http.StatusOK {
			t.Fatalf("cannot read %s: %s, %v", uri, res.Body, err)
		}
		if err := json.Unmarshal(res.Body, dest); err != nil {
			t.Fatal(err)
		}
	}
	const query = "/search?q=createValidation&kind=job&limit=1"
	var first, next queryview.SearchPage
	read(admin, query, &first)
	if len(first.Items) != 1 || len(first.Groups) != 1 || first.Groups[0].Matched != 2 || first.Next == nil {
		t.Fatal("search did not fence other principals before pagination", first)
	}
	read(admin, query+"&cursor="+*first.Next, &next)
	if len(next.Items) != 1 || next.Items[0].ID == first.Items[0].ID || next.Snapshot != first.Snapshot ||
		(next.Items[0].ID != a.ID && next.Items[0].ID != b.ID) || next.Next != nil {
		t.Fatal("search lost stable results for the original credential", next)
	}
	_, err := r.ReadAuth(t.Context(), other.Grant, authn.Query{Method: http.MethodGet, URI: "/api/v1" + query + "&cursor=" + *first.Next})
	wantCode(t, err, "CURSOR_EXPIRED")

	var topology queryview.Topology
	read(admin, "/topology", &topology)
	if topology.Availability != "unknown" || topology.Reason != "TOPOLOGY_ANCHOR_REQUIRED" ||
		topology.Anchor != nil || len(topology.Nodes) != 0 {
		t.Fatal("unanchored API emitted topology", topology)
	}
}
