package ovsdb

import (
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/candidate"
)

func TestOfflineAttachmentGuardRemainsBoundToOriginalFirstAttachment(t *testing.T) {
	device := candidate.TopologyNode{Name: "test0", Type: "system", Binding: candidate.Binding{Table: "Interface", ManagementID: "device-one"}}
	bridge := candidate.TopologyNode{Name: "br0", Binding: candidate.Binding{Table: "Bridge", ManagementID: "bridge-one"}}
	for _, compensating := range []bool{false, true} {
		g := &candidate.TopologyChange{Before: []candidate.TopologyNode{bridge}, After: []candidate.TopologyNode{bridge, device}, Restored: []candidate.TopologyNode{bridge}, Compensating: compensating}
		if nodes := topologyOfflineAttachments(g); len(nodes) != 1 || nodes[0].Binding != device.Binding || nodes[0].Name != device.Name {
			t.Fatal("first attachment lost its offline guard", compensating, nodes)
		}
		g.Before, g.After = g.After, g.Before
		if nodes := topologyOfflineAttachments(g); len(nodes) != 0 {
			t.Fatal("existing Port deletion/restoration acquired new offline admission", compensating, nodes)
		}
		g.After = g.Before
		if nodes := topologyOfflineAttachments(g); len(nodes) != 0 {
			t.Fatal("existing attachment move acquired first-attachment admission", compensating, nodes)
		}
	}
	implicit := device
	implicit.Type = ""
	if len(topologyOfflineAttachments(&candidate.TopologyChange{Before: []candidate.TopologyNode{implicit}, After: []candidate.TopologyNode{device}})) != 0 {
		t.Fatal("explicit default system type became first attachment")
	}

}
