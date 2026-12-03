package executions

import (
	"slices"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/execution"
)

// Field changes associate their admitted targets. A topology change
// associates its admitted original/desired graph, never reserved replacements.
// Older journals without this context retain limited coverage.
func interfaceEvidenceObjects(r execution.Record) []apitypes.Ref {
	refs := []apitypes.Ref{}
	add := func(ref apitypes.Ref) {
		if !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	for _, i := range r.Plan.Envelope.Candidate.Intents {
		if i.Operation == candidate.QoSCreate && i.QoSCreation != nil {
			add(apitypes.Ref{Kind: "qos", ID: i.Object.ManagementID})
			continue
		}
		if candidate.IsQoSOperation(i.Operation) && i.QoS != nil {
			add(apitypes.Ref{Kind: "port", ID: i.Object.ManagementID})
			add(apitypes.Ref{Kind: "qos", ID: i.QoS.QoS.ManagementID})
			continue
		}
		if (i.Operation == "port.vlan.set" || i.Operation == candidate.PortIsolationSet) && i.Object.Table == "Port" && apitypes.ManagementID(i.Object.ManagementID) {
			add(apitypes.Ref{Kind: "port", ID: i.Object.ManagementID})
			continue
		}
		if (i.Operation == candidate.SpanningTreeConfigure || i.Operation == candidate.BridgeMulticastSet || candidate.IsTelemetryOperation(i.Operation)) && i.Object.Table == "Bridge" && apitypes.ManagementID(i.Object.ManagementID) {
			add(apitypes.Ref{Kind: "bridge", ID: i.Object.ManagementID})
			continue
		}
		if i.Topology != nil {
			for _, n := range append(append([]candidate.TopologyNode{}, i.Topology.Before...), i.Topology.After...) {
				add(apitypes.Ref{Kind: map[string]string{"Bridge": "bridge", "Port": "port", "Interface": "interface", "Mirror": "mirror"}[n.Binding.Table], ID: n.Binding.ManagementID})
			}
			continue
		}
		if (i.MTU != nil && candidate.IsMTUOperation(i.Operation) || i.Policing != nil && i.Operation == candidate.InterfacePolicingSet) && i.Object.Table == "Interface" && apitypes.ManagementID(i.Object.ManagementID) {
			add(apitypes.Ref{Kind: "interface", ID: i.Object.ManagementID})
		}
	}
	return refs
}
