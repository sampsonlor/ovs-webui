package ovsdb

import (
	"bytes"
	"os"
	"testing"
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
			if got := sanitize("Controller", "target", "punix:/private/runtime"); got != "withheld" {
				t.Fatalf("unsafe target retained in inventory: %v", got)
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
