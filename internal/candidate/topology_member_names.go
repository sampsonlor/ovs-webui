package candidate

import "slices"

const maxTopologyMemberNames = 8
const maxTopologyMemberNameBytes = 64

// Display evidence for a directly linked member outside the graph image.
// It is separate from transaction images, preconditions and write targets.
type TopologyMemberName struct {
	Binding Binding `json:"binding"`
	Name    string  `json:"name"`
}

type TopologyDiffMemberNames struct {
	Draft   []TopologyMemberName `json:"draft,omitempty"`
	Current []TopologyMemberName `json:"current,omitempty"`
}

func topologyMemberNames(snapshot TopologySnapshot, images ...[]TopologyNode) []TopologyMemberName {
	var names []TopologyMemberName
	seen := make(map[Binding]bool)
	for _, image := range images {
		inImage := make(map[Binding]bool, len(image))
		for _, node := range image {
			inImage[node.Binding] = true
		}
		for _, node := range image {
			for _, link := range node.Links {
				if seen[link] || inImage[link] {
					continue
				}
				seen[link] = true
				member, ok := snapshot.Nodes[link.ManagementID]
				if !ok || member.Binding != link || len(member.Name) == 0 || len(member.Name) > maxTopologyMemberNameBytes {
					continue
				}
				names = append(names, TopologyMemberName{Binding: link, Name: member.Name})
				if len(names) == maxTopologyMemberNames {
					return names
				}
			}
		}
	}
	return names
}

// OmitTopologyDiffMemberNames drops optional presentation data when the
// ordinary comparison is close to the existing transport or storage budget.
func OmitTopologyDiffMemberNames(diffs []Diff) bool {
	changed := false
	for i := range diffs {
		if diffs[i].TopologyMemberNames != nil {
			diffs[i].TopologyMemberNames = nil
			changed = true
		}
	}
	return changed
}

func omitTopologyDraftMemberNames(c *Candidate) bool {
	if len(c.Intents) != 1 || c.Intents[0].Topology == nil || len(c.Intents[0].Topology.MemberNames) == 0 {
		return false
	}
	c.Intents = slices.Clone(c.Intents)
	graph := *c.Intents[0].Topology
	graph.MemberNames = nil
	c.Intents[0].Topology = &graph
	return true
}
