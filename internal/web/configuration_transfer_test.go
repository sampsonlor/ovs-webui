package web

import (
	"context"
	"errors"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/apicontract"
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
)

type vlanImportDispatchManager struct {
	authn.Manager
	checked string
	refusal error
}

func (m *vlanImportDispatchManager) CheckAuth(_ context.Context, _ string, check authn.Check) (authn.Claims, error) {
	m.checked = check.Capability
	if m.refusal != nil {
		return authn.Claims{}, m.refusal
	}
	return authn.Claims{}, apitypes.Fail(403, "CAPABILITY_DENIED")
}

func TestVLANMigrationRefusalsMarkCommandNotStarted(t *testing.T) {
	for _, tc := range []struct {
		operation, code string
		status          int
	}{
		{"importVLANConfiguration", "CONFIG_MIGRATION_REVIEW_REQUIRED", 422},
		{"importVLANConfiguration", "CONFIG_MIGRATION_TARGET_CHANGED", 409},
		{"importVLANConfiguration", "CONFIG_MIGRATION_TARGET_UNPROVEN", 409},
		{"changeCandidate", "CONFIG_MIGRATION_RESTAGE_REQUIRED", 409},
	} {
		t.Run(tc.code, func(t *testing.T) {
			manager := &vlanImportDispatchManager{refusal: apitypes.Fail(tc.status, tc.code)}
			auth := NewAuthentication(manager, nil).WithWorkspace(&Workspace{auth: manager})
			op := &apicontract.Operation{ID: tc.operation, Domain: "workspace"}
			_, err := auth.Execute(t.Context(), publicapi.Subject{}, publicapi.Query{Operation: op}, requests.Command{Domain: op.Domain})
			var problem *apitypes.Problem
			if !errors.As(err, &problem) || problem.Code != tc.code || problem.CommandEffect != "not-started" {
				t.Fatalf("pre-stage refusal retained an uncertain command receipt: %v", err)
			}
		})
	}
}

func (*vlanImportDispatchManager) ExecuteAuth(context.Context, string, authn.Command) (apitypes.Result, error) {
	return apitypes.Result{}, apitypes.Fail(503, "DOMAIN_SERVICE_UNAVAILABLE")
}

func TestVLANImportUsesWorkspaceDispatcher(t *testing.T) {
	for _, operation := range []string{"importVLANConfiguration", "restoreVLANCheckpointToCandidate"} {
		t.Run(operation, func(t *testing.T) {
			manager := &vlanImportDispatchManager{}
			auth := NewAuthentication(manager, nil).WithWorkspace(&Workspace{auth: manager})
			op := &apicontract.Operation{ID: operation, Domain: "workspace"}
			_, err := auth.Execute(t.Context(), publicapi.Subject{}, publicapi.Query{Operation: op}, requests.Command{Domain: op.Domain})
			var problem *apitypes.Problem
			if !errors.As(err, &problem) || problem.Code != "CAPABILITY_DENIED" || manager.checked != "configuration.import" {
				t.Fatalf("VLAN transfer did not reach workspace authorization: %v, checked %q", err, manager.checked)
			}
		})
	}
}
