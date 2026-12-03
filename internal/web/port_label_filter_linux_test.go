//go:build linux

package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/auth"
)

type labelFilterInventory struct {
	generation, snapshot, principal string
	nativeQuery                     url.Values
	selection                       authn.PortLabelSelection
}

func (p *labelFilterInventory) Read(_ context.Context, op string, _ map[string]string, _ url.Values, claims authn.Claims) (any, error) {
	if op != "readInventory" || claims.PrincipalID != p.principal {
		return nil, apitypes.Fail(403, "OPERATION_DENIED")
	}
	return map[string]any{
		"id": p.snapshot, "sequence": "0", "resource_kind": "inventory", "state": "fresh", "allowed_actions": []string{},
		"instance_generation": p.generation, "availability": "complete", "reconciliation_state": "confirmed", "source": labelFilterSource(),
	}, nil
}

func (p *labelFilterInventory) ReadUserLabelPorts(_ context.Context, q url.Values, claims authn.Claims, selection authn.PortLabelSelection) (any, error) {
	if claims.PrincipalID != p.principal {
		return nil, apitypes.Fail(403, "OPERATION_DENIED")
	}
	p.nativeQuery, p.selection = q, selection
	return map[string]any{
		"snapshot_id": p.snapshot, "instance_generation": p.generation, "source": labelFilterSource(),
		"availability": "complete", "items": []any{}, "next_cursor": nil, "truncated": false,
	}, nil
}

func labelFilterSource() map[string]any {
	return map[string]any{"provider_id": "ovsdb", "authority": "ovsdb", "freshness": "fresh",
		"confidence": "proven", "observed_at": time.Now().UTC()}
}

func TestPortLabelFilterHTTPStripsTextAndAdmitsOnlyOwnerSelection(t *testing.T) {
	h, gateway, store := browserFixture(t)
	manager := gateway.manager.(*auth.Repository)
	workspace, err := NewWorkspace(store, manager)
	if err != nil {
		t.Fatal(err)
	}
	gateway.WithWorkspace(workspace)
	cookie, _, session := browserLogin(t, h)
	provider := &labelFilterInventory{
		principal: session["principal_id"].(string), generation: repository.NewID(), snapshot: repository.NewID(),
	}
	manager.WithInventory(provider)
	doc := portLabelDocument{Revision: repository.NewID(), Labels: map[string]string{}}
	own, other := repository.NewID(), repository.NewID()
	const filter = "机房 & 南"
	doc.Labels[own], doc.Labels[other] = filter, "elsewhere"
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Write(context.Background(), func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO metadata(kind,owner_id,id,document) VALUES('label',?,?,?)",
			provider.principal, portLabelPrefix+provider.generation, body)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	q := url.Values{"limit": {"1"}, "filter": {"name"}, "user_label": {filter}}
	out := browserCall(h, "GET", "/ports?"+q.Encode(), nil, cookie, "", "")
	if out.Code != 200 {
		t.Fatal("valid owner query failed", out.Code, out.Body.String())
	}
	if provider.nativeQuery.Has("user_label") || provider.nativeQuery.Get("limit") != "1" ||
		provider.nativeQuery.Get("filter") != "name" || provider.selection.LabelRevision != doc.Revision ||
		provider.selection.Generation != provider.generation || provider.selection.PrincipalID != provider.principal ||
		!slices.Equal(provider.selection.PortIDs, []string{own}) {
		t.Fatal("Port list did not send only the whole private owner selection and the admitted native query")
	}
	out = browserCall(h, "GET", "/ports?port_ids="+other, nil, cookie, "", "")
	if out.Code != 400 {
		t.Fatal("public API accepted a raw Port ID selection", out.Code)
	}
}
