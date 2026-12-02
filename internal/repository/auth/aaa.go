package auth

import (
	"context"
	"database/sql"
	"errors"

	"github.com/sampsonlor/ovs-webui/internal/apidto"
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
)

const localAAAResourceID = "25123776-e894-4415-87c2-edddf7cf614e"

func (r *Repository) localAAAStatus(ctx context.Context, tx *sql.Tx) (apidto.LocalAAAStatus, error) {
	state, administrator := "local-only", "present"
	if err := r.lastAdministrator(ctx, tx); err != nil {
		var denied *apitypes.Problem
		if !errors.As(err, &denied) || denied.Code != "LAST_LOCAL_ADMINISTRATOR" {
			return apidto.LocalAAAStatus{}, err
		}
		state, administrator = "degraded", "missing"
	}
	observed, err := r.now().UTC().MarshalJSON()
	if err != nil {
		return apidto.LocalAAAStatus{}, err
	}
	return apidto.LocalAAAStatus{
		Id:    localAAAResourceID,
		State: state, ResourceKind: "aaa", Sequence: "0", AllowedActions: []string{},
		Source: apidto.Source{ProviderId: "manager-auth", Authority: "local-auth-policy", ObservedAt: observed,
			Freshness: "fresh", Confidence: "proven"},
		ActiveChain: []string{"local"}, LocalAdministrator: administrator, FallbackMode: "manual-local-sign-in",
		TacacsStatus: "unavailable", TacacsReason: "AUTH_PROVIDER_UNAVAILABLE", ProviderTest: "not-supported",
	}, nil
}
