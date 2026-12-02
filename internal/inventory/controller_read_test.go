package inventory

import (
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestOpenFlowControllerReadUsesCurrentBridgeScopeAndWithholdsTargets(t *testing.T) {
	now := time.Now()
	root, bridge, bridgeID := repository.NewID(), repository.NewID(), repository.NewID()
	active, passive, orphan := repository.NewID(), repository.NewID(), repository.NewID()
	generation := repository.NewID()
	target := "ssl:controller.example:6653"
	observation := Observation{
		Schema:   Schema{ControllerObservation: true},
		Evidence: Evidence{Root: root, ObservedAt: now},
		Rows: Rows{
			"Open_vSwitch": {root: {UUID: root, Values: map[string]any{"bridges": []any{bridge}}}},
			"Bridge":       {bridge: {UUID: bridge, Values: map[string]any{"controller": []any{active, passive}}}},
			"Controller": {
				active:  {UUID: active, Values: map[string]any{"target": target, "is_connected": true, "role": []any{"master"}}},
				passive: {UUID: passive, Values: map[string]any{"target": "punix:/private/control", "is_connected": false}},
				orphan:  {UUID: orphan, Values: map[string]any{"target": "tcp:orphan.example", "is_connected": true}},
			},
		},
	}
	decision := Decision{Generation: generation, State: "confirmed", Bindings: map[string]Binding{
		Key("Bridge", bridge): {ManagementID: bridgeID, Table: "Bridge", UUID: bridge, State: "active"},
	}}
	service := New(nil)
	service.now = func() time.Time { return now }
	service.install(observation, decision)
	viewer := authn.Claims{PrincipalID: repository.NewID(), Revision: "current", Capabilities: []string{"inventory.read"}}
	admin := viewer
	admin.Capabilities = []string{"inventory.read", "configuration.read"}
	page := func(q url.Values, c authn.Claims) map[string]any {
		t.Helper()
		value, err := service.Read(t.Context(), "listOpenflowControllers", nil, q, c)
		if err != nil {
			t.Fatal(err)
		}
		return value.(map[string]any)
	}
	wantRef := apitypes.Ref{Kind: "bridge", ID: bridgeID}
	rows := page(nil, admin)["items"].([]map[string]any)
	if len(rows) != 2 || len(page(url.Values{"filter": {"controller.example"}}, admin)["items"].([]map[string]any)) != 1 ||
		len(page(url.Values{"filter": {"controller.example"}}, viewer)["items"].([]map[string]any)) != 0 {
		t.Fatal("invalid controller relation scope or configuration filtering")
	}
	for _, row := range rows {
		id := row["id"].(string)
		if !apitypes.ManagementID(id) || row["instance_generation"] != generation || row["ownership"] != "unknown" ||
			row["runtime_association"] != "endpoint-unverified" ||
			!slices.Equal(row["bridge_refs"].([]apitypes.Ref), []apitypes.Ref{wantRef}) || len(row["allowed_actions"].([]string)) != 0 {
			t.Fatalf("invalid controller evidence: %+v", row)
		}
		detail, err := service.Read(t.Context(), "readController", map[string]string{"controller_id": id}, nil, viewer)
		if err != nil {
			t.Fatal(err)
		}
		summary := detail.(map[string]any)
		if _, exposed := summary["controller_target"]; exposed || summary["endpoint_state"] != "withheld" {
			t.Fatalf("detail exposed a target without configuration.read: %+v", summary)
		}
		if row["controller_target"] == target {
			if row["connection_state"] != "connected" || row["reported_role"] != "primary" {
				t.Fatalf("wrong active report: %+v", row)
			}
		} else if row["endpoint_state"] != "withheld" || row["connection_state"] != "unknown" || row["reported_role"] != "unknown" {
			t.Fatalf("passive target manufactured connectivity or exposed its path: %+v", row)
		}
	}
	first := page(url.Values{"limit": {"1"}}, admin)
	last := page(url.Values{"limit": {"1"}, "cursor": {first["next_cursor"].(string)}}, admin)
	if first["truncated"] != true || last["truncated"] != false || len(last["items"].([]map[string]any)) != 1 {
		t.Fatal("controller paging did not retain the original observation")
	}
	otherBridge, otherID := repository.NewID(), repository.NewID()
	observation.Rows["Open_vSwitch"][root].Values["bridges"] = []any{bridge, otherBridge}
	observation.Rows["Bridge"][otherBridge] = Row{UUID: otherBridge, Values: map[string]any{"controller": active}}
	decision.Bindings[Key("Bridge", otherBridge)] = Binding{ManagementID: otherID, Table: "Bridge", UUID: otherBridge, State: "active"}
	service.install(observation, decision)
	shared := page(url.Values{"filter": {"controller.example"}}, admin)["items"].([]map[string]any)
	if len(shared) != 1 || shared[0]["connection_state"] != "unknown" || shared[0]["reported_role"] != "unknown" ||
		len(shared[0]["bridge_refs"].([]apitypes.Ref)) != 2 {
		t.Fatalf("shared controller row attributed ambiguous runtime evidence: %+v", shared)
	}
	now = now.Add(FreshFor - 100*time.Millisecond)
	nearExpiry := page(nil, admin)
	if nearExpiry["valid_for_ms"] != int64(100) {
		t.Fatalf("page supplied a new lifetime for an older observation: %+v", nearExpiry)
	}
	for _, row := range nearExpiry["items"].([]map[string]any) {
		id := row["id"].(string)
		detail, err := service.Read(t.Context(), "readController", map[string]string{"controller_id": id}, nil, admin)
		if err != nil || detail.(map[string]any)["valid_for_ms"] != int64(100) {
			t.Fatalf("detail did not preserve the source lifetime: %+v, %v", detail, err)
		}
	}
	// An absent relation cannot imply that the Bridge has no Controller.
	delete(observation.Rows["Bridge"][otherBridge].Values, "controller")
	service.install(observation, decision)
	if out, err := service.Read(t.Context(), "listOpenflowControllers", nil, nil, admin); out != nil || err == nil {
		t.Fatal("missing Bridge.controller was treated as a known empty set")
	}
	now = now.Add(101 * time.Millisecond)
	if out, err := service.Read(t.Context(), "listOpenflowControllers", nil, nil, admin); out != nil || err == nil {
		t.Fatal("expired observation synthesized a current controller page")
	}
}
