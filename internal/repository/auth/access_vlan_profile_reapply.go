package auth

import (
	"context"
	"errors"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	plan "github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
	"github.com/sampsonlor/ovs-webui/internal/repository/executions"
)

func (r *Repository) requireProfileReapplyBinding(ctx context.Context, q evidence.Query, claims authn.Claims,
	port plan.Binding, tag int, origin plan.AccessVLANProfileOrigin) error {
	if err := authorizeAccessVLANProfileBinding(claims, true); err != nil {
		return err
	}
	binding, err := executions.ReadAccessVLANProfileBinding(ctx, q, claims.PrincipalID, port.ManagementID, r.key)
	var problem *apitypes.Problem
	if errors.As(err, &problem) && (problem.Code == "PROFILE_BINDING_NOT_FOUND" || problem.Code == "PROFILE_BINDING_TARGET_UNAVAILABLE") {
		return apitypes.Fail(409, "PROFILE_REAPPLY_BINDING_CHANGED")
	}
	if err != nil {
		return err
	}
	if binding.Port != port || binding.Revision != origin.BindingRevision ||
		binding.Profile.ID != origin.ProfileID || binding.Profile.Revision != origin.ProfileRevision || binding.Tag != tag {
		return apitypes.Fail(409, "PROFILE_REAPPLY_BINDING_CHANGED")
	}
	return nil
}

func (r *Repository) checkProfileReapply(ctx context.Context, q evidence.Query, claims authn.Claims, c plan.Candidate, view plan.Snapshot) error {
	for _, intent := range c.Intents {
		origin := intent.AccessVLANProfile
		if origin == nil || origin.BindingRevision == "" {
			continue
		}
		if intent.Operation != "port.vlan.set" || intent.Value.Tag == nil {
			return apitypes.Fail(409, "PROFILE_REAPPLY_BINDING_CHANGED")
		}
		if err := r.requireProfileReapplyBinding(ctx, q, claims, intent.Object, *intent.Value.Tag, *origin); err != nil {
			return err
		}
		target, eligible := plan.AccessVLANProfileTargetFor(view.Ports[intent.Object.ManagementID], view.Schema)
		if !eligible || target.Object != intent.Object || view.Generation != intent.Object.Generation || target.Revision != origin.TargetRevision {
			return apitypes.Fail(409, "PROFILE_TARGET_CHANGED")
		}
	}
	return nil
}
