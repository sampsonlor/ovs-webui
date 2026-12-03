package web

import (
	"context"
	"errors"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/apicontract"
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/ipc"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
)

type accountCommandManager struct {
	authn.Manager
	refusal *ipc.RemoteError
}

func (m accountCommandManager) ExecuteAuth(context.Context, string, authn.Command) (apitypes.Result, error) {
	return apitypes.Result{}, m.refusal
}

func TestAccountCommandEffectRequiresADefinitiveManagerRefusal(t *testing.T) {
	for _, tc := range []struct {
		operation, code, effect string
		status                  int
	}{
		{"changeUser", "PRECONDITION_FAILED", "not-started", 412},
		{"changeUser", "ROLE_NOT_FOUND", "not-started", 422},
		{"changePassword", "CAPABILITY_CEILING_EXCEEDED", "not-started", 403},
		{"changeRole", "LAST_LOCAL_ADMINISTRATOR", "not-started", 409},
		{"changeUser", "AUTH_UNAVAILABLE", "unknown", 503},
		{"changePassword", "IDEMPOTENCY_MISMATCH", "unknown", 409},
		{"revokeToken", "PRECONDITION_FAILED", "unknown", 412},
		{"attachAccessVLANProfileBinding", "PROFILE_BINDING_TARGET_CHANGED", "not-started", 409},
		{"attachAccessVLANProfileBinding", "IDEMPOTENCY_MISMATCH", "unknown", 409},
		{"detachAccessVLANProfileBinding", "PROFILE_BINDING_REVISION_CHANGED", "not-started", 412},
		{"detachAccessVLANProfileBinding", "CAPABILITY_DENIED", "unknown", 403},
	} {
		t.Run(tc.operation+"/"+tc.code, func(t *testing.T) {
			manager := accountCommandManager{refusal: &ipc.RemoteError{Status: tc.status, Code: tc.code}}
			authentication := NewAuthentication(manager, nil)
			query := publicapi.Query{Operation: &apicontract.Operation{ID: tc.operation, Domain: "management"}}
			_, err := authentication.Execute(t.Context(), publicapi.Subject{}, query, requests.Command{})
			var problem *apitypes.Problem
			if !errors.As(err, &problem) || problem.Code != tc.code || problem.CommandEffect != tc.effect {
				t.Fatalf("response for %s did not preserve its expected effect %s", tc.code, tc.effect)
			}
		})
	}
}
