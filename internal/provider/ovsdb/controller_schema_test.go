package ovsdb

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestControllerObservationUsesCompatibleStockColumns(t *testing.T) {
	for _, version := range []string{"3.3.9", "3.7.1", "4.0.0"} {
		t.Run(version, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/vswitch-" + version + ".ovsschema")
			if err != nil {
				t.Fatal(err)
			}
			schema, err := discover(raw)
			if err != nil || !schema.public.ControllerObservation {
				t.Fatalf("compatible controller discovery failed: %v", err)
			}
			if !monitoredColumn(schema, "Controller", "target") || !monitoredColumn(schema, "Controller", "role") ||
				!monitoredColumn(schema, "Controller", "is_connected") || monitoredColumn(schema, "Controller", "status") ||
				monitoredColumn(schema, "Controller", "external_ids") {
				t.Fatal("unexpected native controller column exposure")
			}
			targetColumn := schema.native.Tables["Controller"].Columns["target"]
			for _, target := range []string{"punix:/private/runtime", "tcp:" + strings.Repeat("x", 4100)} {
				got, err := normalizeInventoryColumn("Controller", "target", target, targetColumn)
				if err != nil || got != "withheld" {
					t.Fatal("unsupported Controller target was not safely withheld")
				}
			}
			changed := bytes.Replace(raw, []byte(`["other", "master", "slave"]`), []byte(`["other", "master", "unknown"]`), 1)
			if bytes.Equal(changed, raw) {
				t.Fatal("stock role enum fixture missing")
			}
			incompatible, err := discover(changed)
			if err != nil || incompatible.public.ControllerObservation || incompatible.requests["Controller"] != nil {
				t.Fatalf("an incompatible controller schema affected shared monitoring: %v", err)
			}
		})
	}
}

func TestNativeControllerRowsDoNotInvalidateSharedInventory(t *testing.T) {
	d := schema(t, "3.3.9")
	rows := inventory.Rows{}
	root, bridge, controller := repository.NewID(), repository.NewID(), repository.NewID()
	bridgeRef := []any{"uuid", bridge}
	controllerRef := []any{"uuid", controller}
	empty := []any{"set", []any{}}
	bridgeUpdate := func(old, current any) map[string]any {
		return map[string]any{bridge: map[string]any{
			"old": map[string]any{"controller": old},
			"new": map[string]any{"controller": current},
		}}
	}
	observe := func(initial bool, frame map[string]any) {
		t.Helper()
		raw, err := json.Marshal(frame)
		if err != nil {
			t.Fatal(err)
		}
		if err := update(d, rows, raw, initial); err != nil {
			t.Fatal(err)
		}
		if err := validateRelations(rows); err != nil {
			t.Fatal(err)
		}
	}
	observe(true, map[string]any{
		"Open_vSwitch": map[string]any{root: map[string]any{"new": map[string]any{"bridges": bridgeRef}}},
		"Bridge": map[string]any{bridge: map[string]any{"new": map[string]any{
			"name": "br-synthetic", "ports": empty, "controller": empty,
		}}},
	})
	controllerValues := map[string]any{"target": "punix:/private/fixture", "is_connected": false, "role": empty}
	observe(false, map[string]any{
		"Bridge":     bridgeUpdate(empty, controllerRef),
		"Controller": map[string]any{controller: map[string]any{"new": controllerValues}},
	})
	if rows["Controller"][controller].Values["target"] != "withheld" || rows["Bridge"][bridge].UUID != bridge {
		t.Fatal("native Controller insert did not preserve the scoped Bridge and redacted row")
	}
	observe(false, map[string]any{
		"Bridge":     bridgeUpdate(controllerRef, empty),
		"Controller": map[string]any{controller: map[string]any{"old": controllerValues}},
	})
	if len(rows["Controller"]) != 0 || rows["Bridge"][bridge].UUID != bridge {
		t.Fatal("native Controller removal did not preserve the Bridge")
	}
}
