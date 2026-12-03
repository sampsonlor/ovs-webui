package candidate

import (
	"slices"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func membershipFixture() (Envelope, Snapshot, Command) {
	envelope, snapshot, intent := planFixture()
	port := snapshot.Ports[intent.Object.ManagementID]
	port.VLAN = VLAN{Mode: ptr("trunk"), Trunks: []int{10, 20}, CVLANs: []int{}}
	snapshot.Ports[port.Binding.ManagementID] = port
	second := port
	second.Binding.ManagementID, second.Binding.OVSUUID = repository.NewID(), repository.NewID()
	second.VLAN = VLAN{Mode: ptr("native-untagged"), Tag: ptr(90), Trunks: []int{10, 30}, CVLANs: []int{}}
	snapshot.Ports[second.Binding.ManagementID] = second
	unselected := port
	unselected.Binding.ManagementID, unselected.Binding.OVSUUID = repository.NewID(), repository.NewID()
	snapshot.Ports[unselected.Binding.ManagementID] = unselected
	return envelope, snapshot, Command{Operation: StageVLANMembership, VLANMembershipAction: "add", VLANID: 40, VLANMembershipTargets: []VLANMembershipTarget{
		{Object: port.Binding, Revision: VLANMembershipRevision(port, snapshot.Schema)},
		{Object: second.Binding, Revision: VLANMembershipRevision(second, snapshot.Schema)},
	}}
}

func TestCrossPortVLANMembershipUsesNormalCandidateAndSafeApplyChecks(t *testing.T) {
	envelope, snapshot, command := membershipFixture()
	snapshot.Revision = "unrelated-native-revision"
	out, err := Prepare(envelope, command, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Candidate.Intents) != 2 || len(envelope.Candidate.Intents) != 0 || out.Candidate.Revision == envelope.Candidate.Revision {
		t.Fatal("draft did not advance atomically")
	}
	for n, intent := range out.Candidate.Intents {
		live := snapshot.Ports[command.VLANMembershipTargets[n].Object.ManagementID]
		want := normalize(live.VLAN)
		want.Trunks = append(want.Trunks, command.VLANID)
		if intent.Object != live.Binding || intent.Operation != "port.vlan.set" ||
			!equal(intent.Before, live.VLAN) || !equal(intent.Value, want) ||
			slices.Contains(live.VLAN.Trunks, command.VLANID) {
			t.Fatalf("intent %d lost scope or rewrote live fields: %+v", n, intent)
		}
	}
	checks, _ := Checks(out.Candidate, snapshot)
	if !Passed(checks) || !hasGate(checks, "SAFE_APPLY_REQUIRED") {
		t.Fatal("shared execution gate unavailable:", checks)
	}
	id := command.VLANMembershipTargets[1].Object.ManagementID
	port := snapshot.Ports[id]
	port.VLAN.Trunks = append(port.VLAN.Trunks, 50)
	snapshot.Ports[id] = port
	checks, _ = Checks(out.Candidate, snapshot)
	if !hasGate(checks, "FIELD_CONFLICT") || Passed(checks) {
		t.Fatal("post-stage drift bypassed touched-field checks:", checks)
	}
}

func TestCrossPortVLANMembershipRejectsEntireStaleOrUnsafeSelection(t *testing.T) {
	cases := []struct {
		name, want string
		change     func(*Envelope, *Snapshot, *Command)
	}{
		{"stale trunk list", "VLAN_MEMBERSHIP_TARGET_CHANGED", func(_ *Envelope, s *Snapshot, c *Command) {
			id := c.VLANMembershipTargets[1].Object.ManagementID
			p := s.Ports[id]
			p.VLAN.Trunks = append(p.VLAN.Trunks, 50)
			s.Ports[id] = p
		}},
		{"stale dependency", "VLAN_MEMBERSHIP_TARGET_CHANGED", func(_ *Envelope, s *Snapshot, c *Command) {
			id := c.VLANMembershipTargets[1].Object.ManagementID
			p := s.Ports[id]
			p.Dependency = "changed-member-graph"
			s.Ports[id] = p
		}},
		{"missing revision", "VLAN_MEMBERSHIP_TARGET_CHANGED", func(_ *Envelope, _ *Snapshot, c *Command) {
			c.VLANMembershipTargets[1].Revision = ""
		}},
		{"replacement", "VLAN_MEMBERSHIP_TARGET_CHANGED", func(_ *Envelope, s *Snapshot, c *Command) {
			delete(s.Ports, c.VLANMembershipTargets[1].Object.ManagementID)
		}},
		{"implicit all", "VLAN_MEMBERSHIP_TARGET_CHANGED", func(_ *Envelope, s *Snapshot, c *Command) {
			id := c.VLANMembershipTargets[1].Object.ManagementID
			p := s.Ports[id]
			p.VLAN.Trunks = []int{}
			s.Ports[id] = p
		}},
		{"remove final member", "VLAN_MEMBERSHIP_TARGET_INELIGIBLE", func(_ *Envelope, s *Snapshot, c *Command) {
			c.VLANMembershipAction, c.VLANID = "remove", 10
			id := c.VLANMembershipTargets[1].Object.ManagementID
			p := s.Ports[id]
			p.VLAN.Trunks = []int{10}
			s.Ports[id] = p
			c.VLANMembershipTargets[1].Revision = VLANMembershipRevision(p, s.Schema)
		}},
		{"remove native membership", "VLAN_MEMBERSHIP_TARGET_INELIGIBLE", func(_ *Envelope, s *Snapshot, c *Command) {
			c.VLANMembershipAction, c.VLANID = "remove", 10
			id := c.VLANMembershipTargets[1].Object.ManagementID
			p := s.Ports[id]
			p.VLAN.Tag = ptr(10)
			s.Ports[id] = p
			c.VLANMembershipTargets[1].Revision = VLANMembershipRevision(p, s.Schema)
		}},
		{"existing draft", "VLAN_MEMBERSHIP_CANDIDATE_NOT_EMPTY", func(e *Envelope, _ *Snapshot, _ *Command) {
			e.Candidate.State = "dirty"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			envelope, snapshot, command := membershipFixture()
			tc.change(&envelope, &snapshot, &command)
			out, err := Prepare(envelope, command, snapshot)
			if err == nil || err.(*apitypes.Problem).Code != tc.want || Digest(out) != Digest(envelope) {
				t.Fatal("selection was not rejected without changing the draft:", out, err)
			}
		})
	}
}
