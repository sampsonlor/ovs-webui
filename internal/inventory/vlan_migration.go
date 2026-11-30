package inventory

import (
	"regexp"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
)

var migrationPCIAddress = regexp.MustCompile(`^[0-9a-f]{4}:[0-9a-f]{2}:[0-9a-f]{2}\.[0-7]$`)

// The caller holds Service.mu and the Candidate view is from that same
// observation. OVS topology and separately collected Linux evidence are
// joined by the current native Interface binding.
func (s *Service) projectVLANMigrationTargets(v *view, out *candidate.Snapshot) {
	boot := v.observation.Evidence.Boot
	if !apitypes.UUID(boot) {
		return
	}
	for id, port := range out.Ports {
		if !port.Known || !port.SchemaSupported || port.Authority != "local-managed" || len(port.Members) != 1 {
			continue
		}
		node := out.Topology.Nodes[id]
		member := out.Topology.Nodes[port.Members[0]]
		bridgeRow, found := parent(v, "Bridge", "ports", port.Binding.OVSUUID)
		bridgeBinding := v.decision.Bindings[Key("Bridge", bridgeRow.UUID)]
		bridge := out.Topology.Nodes[bridgeBinding.ManagementID]
		if !found || bridge.Binding.Table != "Bridge" || bridge.Name == "" || bridge.Name == node.Name ||
			member.Binding.Table != "Interface" || member.Name == "" {
			continue
		}
		memberParent, found := parent(v, "Port", "interfaces", member.Binding.OVSUUID)
		if !found || memberParent.UUID != node.Binding.OVSUUID {
			continue
		}
		review := candidate.VLANMigrationTarget{Bridge: bridge.Binding, Member: member.Binding, Boot: boot}
		var deviceEpoch any
		switch member.Type {
		case "system", "":
			proof, eligible := deviceBinding(v, member.Binding.OVSUUID)
			entry, known := s.devices.entries[member.Binding.ManagementID]
			now := s.now()
			observed, cached := now.Sub(entry.sample.ObservedAt), now.Sub(entry.cachedAt)
			if !port.MemberKindsSupported || !eligible || s.devices.session == "" ||
				!known || entry.proof != proof || entry.dirty || entry.sample.Availability != "known" ||
				entry.cachedAt.IsZero() || entry.sample.ObservedAt.IsZero() || cached < 0 || cached > FreshFor ||
				observed < 0 || observed > FreshFor || entry.sample.IfIndex != proof.request.IfIndex || entry.sample.LinkIdentity == "" {
				continue
			}
			review.IfIndex = proof.request.IfIndex
			review.DeviceIdentity = entry.sample.LinkIdentity
			pci := entry.sample.Fields["pci_address"]
			if address, typed := pci.Value.(string); pci.Availability == "known" && typed && migrationPCIAddress.MatchString(address) {
				review.PCI = address
			}
			deviceEpoch = []any{s.devices.session, s.devices.epoch, entry.linkRevision}
		case "internal":
		default:
			continue
		}
		review.Revision = Digest([]any{review, port.Binding, port.Dependency, out.Schema, deviceEpoch})
		port.VLANMigration = &review
		out.Ports[id] = port
	}
}
