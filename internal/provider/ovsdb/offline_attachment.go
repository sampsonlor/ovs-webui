package ovsdb

import (
	"slices"

	"github.com/sampsonlor/ovs-webui/internal/candidate"
)

// Only devices first introduced by the original Candidate need the new offline
// guard. Keep this same set during compensation and its Applied observation;
// restoring an existing deleted Port must not acquire new admission criteria.
func topologyOfflineAttachments(g *candidate.TopologyChange) []candidate.TopologyNode {
	var nodes []candidate.TopologyNode
	for _, n := range g.After {
		if n.Binding.Table == "Interface" && (n.Type == "system" || n.Type == "") && !slices.ContainsFunc(g.Before, func(p candidate.TopologyNode) bool {
			return p.Binding == n.Binding && (p.Type == "system" || p.Type == "")
		}) {
			nodes = append(nodes, n)
		}
	}
	return nodes
}
