//go:build linux

package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/repository/auth"
)

func TestManagementNetworkGatewayReturnsUnconfiguredObservation(t *testing.T) {
	handler, authentication, _ := browserFixture(t)
	authentication.manager.(*auth.Repository).WithInventory(inventory.New(nil))
	cookie, _, _ := browserLogin(t, handler)

	response := browserCall(handler, "GET", "/management-network", nil, cookie, "", "")
	if response.Code != http.StatusOK {
		t.Fatalf("management network response: %d: %s", response.Code, response.Body)
	}
	var observation map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &observation); err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]string{
		"resource_kind":       `"management_network"`,
		"state":               `"unconfigured"`,
		"reason":              `"MANAGEMENT_NETWORK_SCOPE_UNCONFIGURED"`,
		"linux_association":   `"unavailable"`,
		"instance_generation": "null",
		"linux_observed_at":   "null",
		"allowed_actions":     "[]",
	} {
		if got := string(observation[field]); got != want {
			t.Errorf("%s = %s, want %s", field, got, want)
		}
	}
	if ref, present := observation["interface_ref"]; present {
		t.Errorf("unconfigured observation included interface_ref: %s", ref)
	}

	response = browserCall(handler, "GET", "/management-network?interface=ignored", nil, cookie, "", "")
	var problem apitypes.Problem
	if response.Code != http.StatusBadRequest || json.Unmarshal(response.Body.Bytes(), &problem) != nil ||
		problem.Code != "UNKNOWN_PARAMETER" {
		t.Fatalf("management network selector response: %d: %s", response.Code, response.Body)
	}
}
