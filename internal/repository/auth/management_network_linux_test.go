//go:build linux

package auth

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
)

func TestManagementNetworkReadIsCapabilityScopedWithoutBrowserSelection(t *testing.T) {
	r, _ := fixture(t)
	r.WithInventory(inventory.New(nil))
	admin := login(t, r, "admin", true)
	query := authn.Query{Method: "GET", URI: "/api/v1/management-network"}
	response, err := r.ReadAuth(t.Context(), admin.Grant, query)
	if err != nil {
		t.Fatal(err)
	}
	var observation inventory.ManagementNetworkObservation
	if err := json.Unmarshal(response.Body, &observation); err != nil {
		t.Fatal(err)
	}
	if response.Status != 200 || observation.State != "unconfigured" || observation.InterfaceRef != nil ||
		observation.InstanceGeneration != nil || len(observation.AllowedActions) != 0 {
		t.Fatal("unexpected default observation")
	}
	_, err = r.ReadAuth(t.Context(), admin.Grant, authn.Query{Method: "GET", URI: query.URI + "?host=ignored"})
	wantCode(t, err, "UNKNOWN_PARAMETER")
	token := execute(t, r, admin, "POST", "/tokens", map[string]any{
		"name": "management-network-limited", "scopes": []string{"state.read"},
		"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}, "")
	var created struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(token.Body, &created); err != nil || created.Secret == "" {
		t.Fatal("could not create a scoped fixture token")
	}
	_, err = r.ReadAuth(t.Context(), created.Secret, query)
	wantCode(t, err, "CAPABILITY_DENIED")
}
