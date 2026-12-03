package candidate

import (
	"slices"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

const StageVLANMembership = "stage-vlan-membership"
const maxVLANMembershipPorts = 8

type VLANMembershipTarget struct {
	Object   Binding `json:"object"`
	Revision string  `json:"review_revision"`
}

// VLANMembershipRevision derives from the same projected originals that
// Prepare seals and excludes unrelated Port fields and read time.
func VLANMembershipRevision(p Port, schema string) string {
	if schema == "" || p.Dependency == "" || !p.Known || !p.SchemaSupported ||
		p.Authority != "local-managed" || p.Binding.Table != "Port" ||
		!apitypes.ManagementID(p.Binding.ManagementID) || !apitypes.ManagementID(p.Binding.Generation) ||
		!apitypes.UUID(p.Binding.OVSUUID) || !inputValid(p.VLAN) ||
		!slices.Contains(p.Modes, *p.VLAN.Mode) || len(p.VLAN.Trunks) == 0 ||
		!slices.Contains([]string{"trunk", "native-tagged", "native-untagged"}, *p.VLAN.Mode) {
		return ""
	}
	return Digest([]any{"ovs-webui/vlan-membership/v1", p.Binding, normalize(p.VLAN), p.Dependency, schema})
}

func prepareVLANMembership(c Candidate, cmd Command, s Snapshot) (Command, error) {
	if c.State != "empty" || c.Consumed != nil || len(c.Intents) != 0 {
		return Command{}, apitypes.Fail(409, "VLAN_MEMBERSHIP_CANDIDATE_NOT_EMPTY")
	}
	if cmd.VLANID < 1 || cmd.VLANID > 4094 ||
		(cmd.VLANMembershipAction != "add" && cmd.VLANMembershipAction != "remove") ||
		len(cmd.VLANMembershipTargets) == 0 || len(cmd.VLANMembershipTargets) > maxVLANMembershipPorts {
		return Command{}, apitypes.Fail(422, "INVALID_VLAN_MEMBERSHIP")
	}
	intents := make([]Intent, 0, len(cmd.VLANMembershipTargets))
	seen := make(map[string]bool, len(cmd.VLANMembershipTargets))
	for _, target := range cmd.VLANMembershipTargets {
		id := target.Object.ManagementID
		if seen[id] {
			return Command{}, apitypes.Fail(422, "INVALID_VLAN_MEMBERSHIP")
		}
		seen[id] = true
		port := s.Ports[id]
		if target.Object != port.Binding || target.Object.Generation != s.Generation ||
			target.Revision == "" || target.Revision != VLANMembershipRevision(port, s.Schema) {
			return Command{}, apitypes.Fail(409, "VLAN_MEMBERSHIP_TARGET_CHANGED")
		}
		value := normalize(port.VLAN)
		index := slices.Index(value.Trunks, cmd.VLANID)
		if cmd.VLANMembershipAction == "add" {
			if index != -1 {
				return Command{}, apitypes.Fail(409, "VLAN_MEMBERSHIP_TARGET_INELIGIBLE")
			}
			value.Trunks = append(value.Trunks, cmd.VLANID)
		} else {
			if index == -1 || len(value.Trunks) == 1 ||
				(value.Tag != nil && *value.Tag == cmd.VLANID) {
				return Command{}, apitypes.Fail(409, "VLAN_MEMBERSHIP_TARGET_INELIGIBLE")
			}
			value.Trunks = slices.Delete(value.Trunks, index, index+1)
		}
		intents = append(intents, Intent{ID: repository.NewID(), Operation: "port.vlan.set", Object: target.Object, Value: value})
	}
	return Command{RequestID: cmd.RequestID, Operation: "stage", Intents: intents}, nil
}
