package inventory

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func tunnelScopeFixture(t *testing.T) (*Service, Observation, Decision, candidate.Binding, candidate.Binding) {
	t.Helper()
	s, o, d, port, iface := staticTunnelFixture(t)
	bridge, found := parent(s.current, "Bridge", "ports", port.OVSUUID)
	if !found {
		t.Fatal("fixture parent missing")
	}
	b := d.Bindings[Key("Bridge", bridge.UUID)]
	target := candidate.Binding{ManagementID: b.ManagementID, OVSUUID: b.UUID, Table: "Bridge", Generation: d.Generation}
	grantTunnelScope(t, s, d, target.ManagementID)
	return s, o, d, target, iface
}
func grantTunnelScope(t *testing.T, s *Service, d Decision, bridge string) {
	t.Helper()
	ids := []string{}
	for _, b := range d.Bindings {
		ids = append(ids, b.ManagementID)
	}
	if err := s.SetLocalTunnelObjects(ids); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLocalTunnelCreates([]string{bridge + ":scoped-new"}); err != nil {
		t.Fatal(err)
	}
}
func readTunnelScope(t *testing.T, s *Service, claims authn.Claims) map[string]any {
	t.Helper()
	out, err := s.Read(context.Background(), "readInventoryTopology", nil, url.Values{"domain": {"tunnel"}}, claims)
	if err != nil {
		t.Fatal(err)
	}
	return out.(map[string]any)
}
func tunnelScopeClaims() authn.Claims {
	return authn.Claims{Capabilities: []string{"inventory.read", "configuration.read", "workspace.write", candidate.TunnelCapability}}
}

func TestTunnelCreationScopeExcludesUnrelatedGraphsWithoutChangingPrivateSnapshot(t *testing.T) {
	s, o, d, bridge, iface := tunnelScopeFixture(t)
	row := o.Rows["Interface"][iface.OVSUUID]
	row.Configuration["synthetic_private_column"] = "private-tunnel-scope-marker"
	o.Rows["Interface"][iface.OVSUUID] = row
	unrelated := []string{}
	for i := 0; i < 65; i++ {
		uuid, id := repository.NewID(), repository.NewID()
		cfg := candidate.CloneConfiguration(row.Values)
		cfg["name"] = "unrelated-" + strconv.Itoa(i)
		o.Rows["Interface"][uuid] = Row{UUID: uuid, Values: cfg, Configuration: candidate.CloneConfiguration(cfg)}
		d.Bindings[Key("Interface", uuid)] = Binding{ManagementID: id, UUID: uuid, Table: "Interface", State: "active"}
		unrelated = append(unrelated, id)
	}
	s.install(o, d)
	grantTunnelScope(t, s, d, bridge.ManagementID)
	other := repository.NewID()
	if err := s.SetLocalTunnelCreates([]string{bridge.ManagementID + ":scoped-new", other + ":unknown-new"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLocalMirrorCreates([]string{other + ":mirror-new"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLocalTopologyCreates([]string{other + ":core-new"}); err != nil {
		t.Fatal(err)
	}
	before, err := s.CandidateSnapshot(context.Background(), nil)
	if err != nil || !before.Topology.TunnelAuthority[bridge.ManagementID] {
		t.Fatal("eligible private graph lost", err)
	}
	full, err := s.Read(context.Background(), "readInventoryTopology", nil, nil, tunnelScopeClaims())
	if err != nil || full.(map[string]any)["truncated"] != true {
		t.Fatal("unrelated graph did not fill default selector", err)
	}
	scoped := readTunnelScope(t, s, tunnelScopeClaims())
	if scoped["truncated"] != false || scoped["tunnel_editable"] != true || len(scoped["nodes"].([]candidate.TopologyNode)) != 5 || len(mustJSON(t, scoped)) > 48<<10 {
		t.Fatal("complete locally provisioned graph unavailable", scoped["truncated"], scoped["tunnel_editable"])
	}
	for _, key := range []string{"authority", "editable", "creation_targets", "bridge_create_names", "mirror_authority", "mirror_creation_targets", "mirror_editable"} {
		if _, found := scoped[key]; found {
			t.Fatal("unrelated domain policy exposed", key)
		}
	}
	bytes := string(mustJSON(t, scoped))
	if strings.Contains(bytes, "private-tunnel-scope-marker") {
		t.Fatal("private configuration entered the public scoped view")
	}
	for _, id := range append(unrelated, other) {
		if strings.Contains(bytes, id) {
			t.Fatal("unrelated identity in scoped projection")
		}
	}
	targets := scoped["tunnel_creation_targets"].(map[string]bool)
	if len(targets) != 1 || !targets[bridge.ManagementID+":scoped-new"] {
		t.Fatal("unprovisioned target leaked", targets)
	}
	after, err := s.CandidateSnapshot(context.Background(), nil)
	if err != nil || len(after.Topology.Nodes) < 65 || candidate.Digest(before) != candidate.Digest(after) {
		t.Fatal("public scope changed private dependency graph", err)
	}
	if _, err := s.Read(context.Background(), "readInventoryTopology", nil, url.Values{"domain": {"tunnel"}}, authn.Claims{Capabilities: []string{"inventory.read"}}); err == nil {
		t.Fatal("scoped view bypassed configuration permission")
	}
}

func TestTunnelCreationScopeKeepsCountAndByteCaps(t *testing.T) {
	for _, scenario := range []string{"node-budget", "byte-budget"} {
		t.Run(scenario, func(t *testing.T) {
			s, o, d, bridge, iface := tunnelScopeFixture(t)
			owner := o.Rows["Bridge"][bridge.OVSUUID]
			originalPort := refs(owner.Values["ports"])[0]
			portRow, ifaceRow := o.Rows["Port"][originalPort], o.Rows["Interface"][iface.OVSUUID]
			count := 30
			if scenario == "byte-budget" {
				count = 6
			}
			for i := 0; i < count; i++ {
				pid, iid := repository.NewID(), repository.NewID()
				name := "scope" + strconv.Itoa(i)
				pv, iv := candidate.CloneConfiguration(portRow.Values), candidate.CloneConfiguration(ifaceRow.Values)
				pv["name"], pv["interfaces"], iv["name"] = name, []any{iid}, name
				o.Rows["Port"][pid] = Row{UUID: pid, Values: pv, Configuration: candidate.CloneConfiguration(pv)}
				o.Rows["Interface"][iid] = Row{UUID: iid, Values: iv, Configuration: candidate.CloneConfiguration(iv)}
				d.Bindings[Key("Port", pid)] = Binding{ManagementID: repository.NewID(), UUID: pid, Table: "Port", State: "active"}
				d.Bindings[Key("Interface", iid)] = Binding{ManagementID: repository.NewID(), UUID: iid, Table: "Interface", State: "active"}
				owner.Values["ports"] = append(owner.Values["ports"].([]any), pid)
			}
			owner.Configuration = candidate.CloneConfiguration(owner.Values)
			o.Rows["Bridge"][bridge.OVSUUID] = owner
			if scenario == "byte-budget" {
				for _, id := range refs(owner.Values["ports"]) {
					row := o.Rows["Port"][id]
					trunks := []any{}
					for vlan := 1; vlan <= 1700; vlan++ {
						trunks = append(trunks, strconv.Itoa(vlan))
					}
					row.Values["trunks"], row.Values["vlan_mode"] = trunks, []any{"trunk"}
					row.Configuration = candidate.CloneConfiguration(row.Values)
					o.Rows["Port"][id] = row
				}
			}
			s.install(o, d)
			grantTunnelScope(t, s, d, bridge.ManagementID)
			private, err := s.CandidateSnapshot(context.Background(), nil)
			if err != nil || !private.Topology.TunnelAuthority[bridge.ManagementID] {
				t.Fatal("fixture lost eligible native graph", scenario, err)
			}
			scoped := readTunnelScope(t, s, tunnelScopeClaims())
			if scoped["truncated"] != true || scoped["tunnel_editable"] != false || len(scoped["nodes"].([]candidate.TopologyNode)) != 0 || len(scoped["tunnel_creation_targets"].(map[string]bool)) != 0 || len(mustJSON(t, scoped)) > 48<<10 {
				t.Fatal("scoped budget yielded a partial editable graph", scenario)
			}
		})
	}
}

func TestTunnelCreationScopeRetainsAuthorityFreshnessAndRootCapacityGates(t *testing.T) {
	for _, scenario := range []string{"empty-targets", "ungranted-bridge", "missing-member", "no-runtime", "no-schema", "stale", "no-workspace-capability", "core-capability-only", "root-capacity"} {
		t.Run(scenario, func(t *testing.T) {
			s, o, d, bridge, iface := tunnelScopeFixture(t)
			claims := tunnelScopeClaims()
			switch scenario {
			case "empty-targets":
				if err := s.SetLocalTunnelCreates(nil); err != nil {
					t.Fatal(err)
				}
			case "ungranted-bridge":
				if err := s.SetLocalTunnelObjects([]string{iface.ManagementID}); err != nil {
					t.Fatal(err)
				}
			case "missing-member":
				delete(d.Bindings, Key("Interface", iface.OVSUUID))
				s.install(o, d)
			case "no-runtime":
				root := o.Rows["Open_vSwitch"][o.Evidence.Root]
				root.Values["iface_types"] = []any{"system", "internal"}
				root.Configuration = candidate.CloneConfiguration(root.Values)
				o.Rows["Open_vSwitch"][root.UUID] = root
				s.install(o, d)
			case "no-schema":
				o.Schema.TunnelConfiguration = false
				s.install(o, d)
			case "stale":
				s.now = func() time.Time { return o.Evidence.ObservedAt.Add(FreshFor + time.Second) }
			case "no-workspace-capability":
				claims.Capabilities = []string{"inventory.read", "configuration.read", candidate.TunnelCapability}
			case "core-capability-only":
				claims.Capabilities = []string{"inventory.read", "configuration.read", "workspace.write", "ovs.topology.write"}
			case "root-capacity":
				o.Rows["Queue"] = map[string]Row{}
				for i := 0; i < MaxRows-candidate.MaxTopologyNodes; i++ {
					id := repository.NewID()
					o.Rows["Queue"][id] = Row{UUID: id, Values: map[string]any{}}
				}
				s.install(o, d)
				private, err := s.CandidateSnapshot(context.Background(), nil)
				if err != nil || private.Topology.Capacity || !private.Topology.TunnelAuthority[bridge.ManagementID] {
					t.Fatal("fixture did not isolate root capacity", err)
				}
			}
			if scoped := readTunnelScope(t, s, claims); scoped["tunnel_editable"] != false {
				t.Fatal("scope bypassed existing gate", scenario)
			}
		})
	}
}

func TestTunnelCreationSelectionRefusesIncompleteAndAmbiguousGraphs(t *testing.T) {
	for _, scenario := range []string{"missing-bridge", "missing-interface", "different-binding", "duplicate-member", "second-parent", "native-alias", "different-generation"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, _, bridge, iface := tunnelScopeFixture(t)
			snapshot, err := s.CandidateSnapshot(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			topology := snapshot.Topology
			switch scenario {
			case "missing-bridge":
				delete(topology.Nodes, bridge.ManagementID)
			case "missing-interface":
				delete(topology.Nodes, iface.ManagementID)
			case "different-binding":
				node := topology.Nodes[iface.ManagementID]
				node.Binding.OVSUUID = repository.NewID()
				topology.Nodes[iface.ManagementID] = node
			case "different-generation":
				node := topology.Nodes[iface.ManagementID]
				node.Binding.Generation = repository.NewID()
				topology.Nodes[iface.ManagementID] = node
			case "native-alias":
				node := topology.Nodes[iface.ManagementID]
				node.Binding.ManagementID = repository.NewID()
				topology.Nodes[node.Binding.ManagementID] = node
			case "second-parent":
				node := candidate.TopologyNode{Binding: candidate.Binding{ManagementID: repository.NewID(), OVSUUID: repository.NewID(), Table: "Port", Generation: bridge.Generation}, Links: []candidate.Binding{iface}}
				topology.Nodes[node.Binding.ManagementID] = node
			case "duplicate-member":
				for id, node := range topology.Nodes {
					if node.Binding.Table == "Port" && len(node.Links) == 1 && node.Links[0] == iface {
						node.Links = append(append([]candidate.Binding{}, node.Links...), iface)
						topology.Nodes[id] = node
					}
				}
			}
			selected, targets, complete := tunnelCreationSelection(topology)
			if complete || len(selected) != 0 || len(targets) != 0 {
				t.Fatal("incomplete graph was advertised as complete", scenario, complete)
			}
		})
	}
}
