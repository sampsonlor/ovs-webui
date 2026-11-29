package inventory

import (
	"slices"
	"strings"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/tunnel"
)

func (s *Service) SetLocalTunnelObjects(ids []string) error {
	if len(ids) > 256 {
		return apitypes.Fail(422, "INVALID_TUNNEL_AUTHORITY")
	}
	allow := map[string]bool{}
	for _, id := range ids {
		if !apitypes.ManagementID(id) || allow[id] {
			return apitypes.Fail(422, "INVALID_TUNNEL_AUTHORITY")
		}
		allow[id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tunnelAuthorityRevision == "" || Digest(allow) != Digest(s.localTunnelObjects) {
		s.tunnelAuthorityRevision = repository.NewID()
	}
	s.localTunnelObjects = allow
	return nil
}

func (s *Service) SetLocalTunnelCreates(targets []string) error {
	if len(targets) > 128 {
		return apitypes.Fail(422, "INVALID_TUNNEL_CREATION_AUTHORITY")
	}
	allow := map[string]bool{}
	for _, target := range targets {
		parts := strings.Split(target, ":")
		if len(parts) != 2 || !apitypes.ManagementID(parts[0]) || !candidate.ValidBridgeName(parts[1]) || allow[target] {
			return apitypes.Fail(422, "INVALID_TUNNEL_CREATION_AUTHORITY")
		}
		allow[target] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tunnelAuthorityRevision == "" || Digest(allow) != Digest(s.localTunnelCreates) {
		s.tunnelAuthorityRevision = repository.NewID()
	}
	s.localTunnelCreates = allow
	return nil
}

// Select only complete creation graphs for the public tunnel selector. The
// private snapshot, including unrelated receive identities, is never changed.
func tunnelCreationSelection(t candidate.TopologySnapshot) (map[string]bool, map[string]bool, bool) {
	selected, targets := map[string]bool{}, map[string]bool{}
	parents := map[candidate.Binding]int{}
	native := map[string]int{}
	for _, node := range t.Nodes {
		native[Key(node.Binding.Table, node.Binding.OVSUUID)]++
		if node.Binding.Table == "Bridge" || node.Binding.Table == "Port" {
			for _, child := range node.Links {
				parents[child]++
			}
		}
	}
	complete := true
	for target, allowed := range t.TunnelCreates {
		id, name, split := strings.Cut(target, ":")
		if !allowed || !split || !candidate.ValidBridgeName(name) || !t.TunnelAuthority[id] {
			continue
		}
		bridge, known := t.Nodes[id]
		if !known || bridge.Binding.Table != "Bridge" || bridge.Binding.ManagementID != id || !apitypes.ManagementID(bridge.Binding.Generation) ||
			!apitypes.UUID(bridge.Binding.OVSUUID) || native[Key("Bridge", bridge.Binding.OVSUUID)] != 1 {
			complete = false
			continue
		}
		graph := map[string]bool{id: true}
		valid := len(bridge.Links) != 0
		load := func(binding candidate.Binding, table string) (candidate.TopologyNode, bool) {
			node, ok := t.Nodes[binding.ManagementID]
			return node, ok && node.Binding == binding && binding.Table == table &&
				binding.Generation == bridge.Binding.Generation && apitypes.ManagementID(binding.ManagementID) && apitypes.UUID(binding.OVSUUID) &&
				parents[binding] == 1 && native[Key(table, binding.OVSUUID)] == 1 && !graph[binding.ManagementID]
		}
		for _, portBinding := range bridge.Links {
			port, ok := load(portBinding, "Port")
			if !ok || len(port.Links) == 0 {
				valid = false
				break
			}
			graph[portBinding.ManagementID] = true
			for _, member := range port.Links {
				if _, ok := load(member, "Interface"); !ok {
					valid = false
					break
				}
				graph[member.ManagementID] = true
			}
			if !valid {
				break
			}
		}
		if !valid {
			complete = false
			continue
		}
		for member := range graph {
			selected[member] = true
		}
		targets[target] = true
	}
	return selected, targets, complete
}

func projectTunnel(v *view, allow, creates map[string]bool, revision string, out *candidate.Snapshot) {
	t := &out.Topology
	t.TunnelAuthority, t.TunnelCreates = map[string]bool{}, map[string]bool{}
	t.TunnelAuthorityRevision = revision
	t.TunnelSupported = t.Supported && v.observation.Schema.TunnelConfiguration
	for name, value := range creates {
		t.TunnelCreates[name] = value
	}
	root := v.observation.Rows["Open_vSwitch"][v.observation.Evidence.Root]
	other, known := root.Configuration["other_config"].(map[string]any)
	if !known || other["hw-offload"] != nil && other["hw-offload"] != "false" || other["dpdk-init"] != nil && other["dpdk-init"] != "false" || externalControl(root.Values["external_ids"]) {
		t.TunnelSupported = false
	}
	advertised, known := root.Values["iface_types"].([]any)
	seen := map[string]bool{}
	if !known || len(advertised) == 0 || len(advertised) > 128 {
		t.TunnelSupported = false
	}
	for _, value := range advertised {
		name, ok := value.(string)
		if !ok || name == "" || seen[name] {
			t.TunnelSupported = false
		}
		seen[name] = true
		if slices.Contains(tunnel.Types, name) {
			t.TunnelTypes = append(t.TunnelTypes, name)
		}
	}
	slices.Sort(t.TunnelTypes)
	if len(t.TunnelTypes) == 0 {
		t.TunnelSupported = false
	}
	for id, node := range t.Nodes {
		t.TunnelAuthority[id] = t.TunnelSupported && allow[id] && tunnelNodeEligible(v, node.Binding.Table, node.Binding.OVSUUID)
	}
	out.Policy = Digest([]any{out.Policy, allow, creates, revision})
	out.Revision = Digest([]any{out.Revision, t.TunnelAuthority, t.TunnelTypes})
}

func tunnelNoForeignReferences(v *view, table string, row Row) bool {
	if len(row.Configuration) == 0 || externalControl(row.Values["external_ids"]) {
		return false
	}
	for _, schema := range v.observation.Schema.Tables {
		if schema.Name != table {
			continue
		}
		for _, col := range schema.Columns {
			if len(col.References) == 0 || table == "Bridge" && col.Name == "ports" || table == "Port" && col.Name == "interfaces" {
				continue
			}
			switch value := row.Configuration[col.Name].(type) {
			case []any:
				if len(value) != 0 {
					return false
				}
			case map[string]any:
				if len(value) != 0 {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

func tunnelNodeEligible(v *view, table, uuid string) bool {
	row := v.observation.Rows[table][uuid]
	if v.decision.Bindings[Key(table, uuid)].State != "active" || !tunnelNoForeignReferences(v, table, row) {
		return false
	}
	cfg := row.Configuration
	switch table {
	case "Interface":
		typ, ok := cfg["type"].(string)
		if !ok {
			return false
		}
		options, known := cfg["options"].(map[string]any)
		if !known {
			return false
		}
		if slices.Contains(tunnel.Types, typ) {
			_, err := tunnel.Decode(typ, options)
			return err == nil
		}
		return slices.Contains([]string{"", "system", "internal"}, typ) && len(options) == 0
	case "Port":
		members, ok := cfg["interfaces"].([]any)
		if !ok || len(members) != 1 || cfg["protected"] != false {
			return false
		}
		for _, name := range []string{"qos", "cvlans", "bond_mode"} {
			if values, ok := cfg[name].([]any); !ok || len(values) != 0 {
				return false
			}
		}
		lacp, ok := cfg["lacp"].([]any)
		if !ok || len(lacp) > 1 || len(lacp) == 1 && lacp[0] != "off" {
			return false
		}
		mode, ok := cfg["vlan_mode"].([]any)
		if !ok || len(mode) > 1 || len(mode) == 1 && !slices.Contains([]any{"access", "trunk", "native-tagged", "native-untagged"}, mode[0]) {
			return false
		}
		child, ok := members[0].(string)
		if !ok || !tunnelNodeEligible(v, "Interface", child) {
			return false
		}
		parent, found := parent(v, "Port", "interfaces", child)
		return found && parent.UUID == uuid
	case "Bridge":
		if cfg["datapath_type"] != "" && cfg["datapath_type"] != "system" || cfg["stp_enable"] != false || cfg["rstp_enable"] != false || cfg["mcast_snooping_enable"] != false {
			return false
		}
		for _, name := range []string{"controller", "mirrors", "sflow", "netflow", "ipfix", "flood_vlans"} {
			if values, ok := cfg[name].([]any); !ok || len(values) != 0 {
				return false
			}
		}
		ports, ok := cfg["ports"].([]any)
		if !ok || len(ports) == 0 || len(ports) > candidate.MaxTopologyNodes {
			return false
		}
		local := 0
		for _, id := range ports {
			child, ok := id.(string)
			if !ok || !tunnelNodeEligible(v, "Port", child) {
				return false
			}
			p, found := parent(v, "Bridge", "ports", child)
			if !found || p.UUID != uuid {
				return false
			}
			port := v.observation.Rows["Port"][child]
			if port.Values["name"] == row.Values["name"] {
				member := refs(port.Values["interfaces"])
				if len(member) != 1 || v.observation.Rows["Interface"][member[0]].Values["type"] != "internal" {
					return false
				}
				local++
			}
		}
		return local == 1
	}
	return false
}
