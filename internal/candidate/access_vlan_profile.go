package candidate

import (
	"slices"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

// AccessVLANProfileTarget is the Manager's exact, scoped native observation for
// an access VLAN draft. Its digest is a concurrency precondition, not a grant.
type AccessVLANProfileTarget struct {
	Object     Binding `json:"object"`
	CurrentTag int     `json:"current_vlan_tag"`
	Revision   string  `json:"target_revision"`
}

type AccessVLANProfileTagComparison struct {
	State       string `json:"state"`
	Reason      string `json:"reason"`
	ObservedTag *int   `json:"observed_vlan_tag"`
}

func CompareAccessVLANProfileTag(port Binding, expectedTag int, view Snapshot) AccessVLANProfileTagComparison {
	if view.Generation != port.Generation {
		return AccessVLANProfileTagComparison{State: "unknown", Reason: "PROFILE_GENERATION_CHANGED"}
	}
	p, ok := view.Ports[port.ManagementID]
	if !ok || p.Binding != port {
		return AccessVLANProfileTagComparison{State: "unknown", Reason: "PROFILE_BINDING_CHANGED"}
	}
	if !p.Known {
		return AccessVLANProfileTagComparison{State: "unknown", Reason: "PROFILE_CURRENT_UNAVAILABLE"}
	}
	target, ok := AccessVLANProfileTargetFor(p, view.Schema)
	if !ok {
		return AccessVLANProfileTagComparison{State: "unsupported", Reason: "PROFILE_CURRENT_UNSUPPORTED"}
	}
	if target.CurrentTag != expectedTag {
		return AccessVLANProfileTagComparison{State: "drifted", Reason: "PROFILE_TAG_DIFFERS", ObservedTag: &target.CurrentTag}
	}
	return AccessVLANProfileTagComparison{State: "matches", Reason: "PROFILE_TAG_MATCHES", ObservedTag: &target.CurrentTag}
}

// AccessVLANProfileOrigin ties one Manager-sealed VLAN draft to the Web-owned
// immutable recipe that was reviewed. It has no command or grant semantics.
type AccessVLANProfileOrigin struct {
	ProfileID       string `json:"profile_id"`
	ProfileRevision string `json:"profile_revision"`
	TargetRevision  string `json:"target_revision"`
	BindingRevision string `json:"binding_revision,omitempty"`
}

func AccessVLANProfileTargetFor(p Port, schema string) (AccessVLANProfileTarget, bool) {
	if schema == "" || p.Dependency == "" || !p.Known || !p.SchemaSupported ||
		p.Authority != "local-managed" || p.LocalPort || !p.MemberKindsSupported || len(p.Members) != 1 ||
		p.Binding.Table != "Port" || !apitypes.ManagementID(p.Binding.ManagementID) ||
		!apitypes.ManagementID(p.Binding.Generation) || !apitypes.UUID(p.Binding.OVSUUID) ||
		!slices.Contains(p.Modes, "access") || p.VLAN.Mode == nil || *p.VLAN.Mode != "access" ||
		p.VLAN.Tag == nil || *p.VLAN.Tag < 1 || *p.VLAN.Tag > 4094 ||
		len(p.VLAN.Trunks) != 0 || len(p.VLAN.CVLANs) != 0 {
		return AccessVLANProfileTarget{}, false
	}
	return AccessVLANProfileTarget{
		Object: p.Binding, CurrentTag: *p.VLAN.Tag,
		Revision: Digest([]any{"ovs-webui/access-vlan-profile-target/v1", p.Binding, p.VLAN, schema, p.Dependency}),
	}, true
}

func CanStageAccessVLANProfile(c Candidate) bool {
	return c.State == "empty" && c.Consumed == nil && len(c.Intents) == 0
}

func BuildAccessVLANProfileDraft(c Candidate, s Snapshot, portID, revision string, tag int, requestID string) (Command, error) {
	if !CanStageAccessVLANProfile(c) {
		return Command{}, apitypes.Fail(409, "PROFILE_CANDIDATE_NOT_EMPTY")
	}
	if tag < 1 || tag > 4094 {
		return Command{}, apitypes.Fail(422, "INVALID_ACCESS_VLAN_PROFILE")
	}
	p := s.Ports[portID]
	target, ok := AccessVLANProfileTargetFor(p, s.Schema)
	if !ok || target.Object.ManagementID != portID || target.Object.Generation != s.Generation ||
		(c.Generation != nil && *c.Generation != s.Generation) || target.Revision != revision {
		return Command{}, apitypes.Fail(409, "PROFILE_TARGET_CHANGED")
	}
	if target.CurrentTag == tag {
		return Command{}, apitypes.Fail(409, "PROFILE_ALREADY_MATCHES")
	}
	value := p.VLAN
	value.Tag = &tag
	return Command{RequestID: requestID, Operation: "stage", Intents: []Intent{{
		ID: repository.NewID(), Operation: "port.vlan.set", Object: target.Object, Value: value,
	}}}, nil
}
