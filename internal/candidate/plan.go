package candidate

import (
	"encoding/json"
	"slices"
	"sort"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func normalize(v VLAN) VLAN {
	v.Trunks = append([]int{}, v.Trunks...)
	v.CVLANs = append([]int{}, v.CVLANs...)
	sort.Ints(v.Trunks)
	sort.Ints(v.CVLANs)
	return v
}
func inputValid(v VLAN) bool {
	if v.Mode == nil || !slices.Contains([]string{"access", "trunk", "native-tagged", "native-untagged", "dot1q-tunnel"}, *v.Mode) {
		return false
	}
	if (*v.Mode == "trunk") != (v.Tag == nil) {
		return false
	}
	if v.Tag != nil && (*v.Tag < 1 || *v.Tag > 4094) {
		return false
	}
	for _, list := range [][]int{v.Trunks, v.CVLANs} {
		seen := map[int]bool{}
		for _, n := range list {
			if n < 1 || n > 4094 || seen[n] {
				return false
			}
			seen[n] = true
		}
	}
	if (*v.Mode == "access" || *v.Mode == "dot1q-tunnel") && len(v.Trunks) != 0 {
		return false
	}
	return *v.Mode == "dot1q-tunnel" || len(v.CVLANs) == 0
}
func equal(a, b VLAN) bool { return Digest(normalize(a)) == Digest(normalize(b)) }
func ConflictID(c Candidate, s Snapshot) string {
	h := Digest([]any{c.ID, c.Revision, s.Generation, s.Revision})
	return h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
}
func gate(code, state, id string) Gate {
	return Gate{Code: code, State: state, Reason: code, IntentID: id}
}
func comparison(i StoredIntent, s Snapshot) (Port, string) {
	if i.Object.Generation != s.Generation {
		return Port{}, "GENERATION_RECONCILIATION_REQUIRED"
	}
	p, ok := s.Ports[i.Object.ManagementID]
	if !ok || p.Binding != i.Object {
		return Port{}, "OBJECT_BINDING_CHANGED"
	}
	if i.Operation != "port.vlan.set" && !IsBondOperation(i.Operation) {
		return p, "UNSUPPORTED_CONFIGURATION"
	}
	if i.Operation == "port.vlan.set" && !p.Known || IsBondOperation(i.Operation) && !p.BondKnown {
		return p, "NATIVE_CONFIGURATION_UNKNOWN"
	}
	if i.Schema != s.Schema {
		return p, "SCHEMA_CHANGED"
	}
	if !matchesVLANMigration(i.VLANMigration, p.VLANMigration) {
		return p, "CONFIG_MIGRATION_TARGET_CHANGED"
	}
	if IsBondOperation(i.Operation) && !slices.Equal(i.BondMembers, p.Members) {
		return p, "BOND_MEMBER_BINDINGS_CHANGED"
	}
	dependency := p.Dependency
	if IsBondOperation(i.Operation) {
		dependency = p.BondDependency
	}
	if UsesQinQ(i) && (i.QinQ == nil || p.QinQ == nil || Digest(i.QinQ) != Digest(p.QinQ)) {
		return p, "QINQ_DEPENDENCY_CHANGED"
	}
	if dependency != i.Dependency {
		return p, "DEPENDENCY_CHANGED"
	}
	if IsBondOperation(i.Operation) {
		if i.BeforeBond == nil || i.Bond == nil || Digest(p.Bond) != Digest(i.BeforeBond) {
			return p, "FIELD_CONFLICT"
		}
	} else if !equal(p.VLAN, i.Before) {
		return p, "FIELD_CONFLICT"
	}
	return p, ""
}
func Compare(c Candidate, s Snapshot) View {
	v := View{Candidate: c, CurrentGeneration: &s.Generation, CurrentRevision: &s.Revision, Diff: []Diff{}, Checks: []Gate{}}
	id := ConflictID(c, s)
	v.ConflictSnapshot = &id
	for _, i := range c.Intents {
		if i.Operation == BridgeMulticastSet {
			if problem := multicastProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, multicastDiff(i, s)...)
			continue
		}
		if i.Operation == PortIsolationSet {
			if problem := isolationProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, isolationDiff(i, s))
			continue
		}
		if IsSpanningTreeOperation(i.Operation) {
			if problem := spanningTreeProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, spanningTreeDiff(i, s)...)
			continue
		}
		if IsTopologyOperation(i.Operation) {
			if problem := topologyProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, topologyDiff(i, s))
			continue
		}
		if IsTelemetryOperation(i.Operation) {
			if problem := telemetryProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, telemetryDiff(i, s)...)
			continue
		}
		if i.Operation == QoSCreate {
			if problem := qosCreationProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, qosCreationDiff(i, s)...)
			continue
		}
		if IsQoSOperation(i.Operation) {
			if problem := qosProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, qosDiff(i, s)...)
			continue
		}
		if i.Operation == InterfacePolicingSet {
			if problem := policingProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, policingDiff(i, s)...)
			continue
		}
		if IsMTUOperation(i.Operation) {
			if problem := mtuProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, mtuDiff(i, s))
			if i.MTU != nil && i.MTU.Default != nil {
				v.Diff = append(v.Diff, mtuDefaultDiff(i, s))
			}
			continue
		}
		if i.Operation == InternalPortDelete {
			if problem := portDeletionProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, portDeletionDiff(i, s))
			continue
		}
		if i.Operation == InternalPortCreate {
			if problem := internalPortProblem(i, s); problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, internalPortDiff(i, s))
			continue
		}
		if i.Operation == BridgeDelete {
			problem := deletionProblem(i, s)
			if problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			v.Diff = append(v.Diff, deletionDiff(i, s))
			continue
		}
		if i.Operation == BridgeCreate {
			problem := creationProblem(i, s)
			if problem != "" {
				v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
				v.State = "reconciliation-required"
			}
			var after any
			current := "absent"
			if i.Creation != nil {
				after = map[string]any{"name": i.Creation.Name, "datapath_type": "system", "local_port": i.Creation.Name, "interface_type": "internal", "uplinks": 0, "fail_mode": "secure"}
				if s.Creation.Names[i.Creation.Name] {
					current = "name occupied"
				}
			}
			v.Diff = append(v.Diff, Diff{Object: i.Object, Field: "isolated_bridge_graph", Before: "absent", After: after, Current: current, Authority: "ovsdb-configuration", Operation: i.Operation, IntentID: i.ID, Conflict: problem != ""})
			continue
		}
		p, problem := comparison(i, s)
		if problem != "" {
			v.Checks = append(v.Checks, gate(problem, "blocked", i.ID))
			if v.State != "reconciliation-required" {
				v.State = "conflict"
			}
			if problem == "GENERATION_RECONCILIATION_REQUIRED" || problem == "OBJECT_BINDING_CHANGED" || problem == "BOND_MEMBER_BINDINGS_CHANGED" {
				v.State = "reconciliation-required"
			}
		}
		before := []any{i.Before.Mode, i.Before.Tag, i.Before.Trunks, i.Before.CVLANs}
		after := []any{i.Value.Mode, i.Value.Tag, i.Value.Trunks, i.Value.CVLANs}
		current := []any{p.VLAN.Mode, p.VLAN.Tag, p.VLAN.Trunks, p.VLAN.CVLANs}
		fields := []string{"vlan_mode", "tag", "trunks", "cvlans"}
		known := p.Known
		if IsBondOperation(i.Operation) {
			fields = []string{"lacp", "bond_mode", "other_config.lacp-fallback-ab"}
			before, after, current = []any{nil, nil, nil}, []any{nil, nil, nil}, []any{p.Bond.LACP, p.Bond.Mode, p.Bond.Fallback}
			if i.BeforeBond != nil {
				before = []any{i.BeforeBond.LACP, i.BeforeBond.Mode, i.BeforeBond.Fallback}
			}
			if i.Bond != nil {
				after = []any{i.Bond.LACP, i.Bond.Mode, i.Bond.Fallback}
			}
			known = p.BondKnown
		}
		if UsesQinQ(i) {
			fields = append(fields, "qinq_context")
			before, after, current = append(before, i.QinQ), append(after, i.QinQ), append(current, p.QinQ)
		}
		for n, field := range fields {
			var now any
			if known {
				now = current[n]
			}
			v.Diff = append(v.Diff, Diff{Object: i.Object, Field: field, Before: before[n], After: after[n], Current: now, Authority: "ovsdb-configuration", Operation: i.Operation, IntentID: i.ID, Conflict: problem != ""})
		}
	}
	return v
}

// Native Current may grow after a small draft was saved. Keep that draft
// readable/removable without presenting a truncated comparison as complete.
func Review(c Candidate, s Snapshot) View {
	v := Compare(c, s)
	b, _ := json.Marshal(v)
	if len(b) > 47<<10 {
		omittedDiffNames := OmitTopologyDiffMemberNames(v.Diff)
		omittedDraftNames := omitTopologyDraftMemberNames(&v.Candidate)
		if omittedDiffNames || omittedDraftNames {
			b, _ = json.Marshal(v)
		}
	}
	if len(b) > 47<<10 {
		v.Diff = []Diff{}
		v.DiffTruncated = true
		v.ConflictSnapshot = nil
		v.State = "review-limited"
		v.Checks = []Gate{gate("DIFF_BUDGET_EXCEEDED", "blocked", "")}
	}
	return v
}

// Prepare preserves original values when editing an already-staged intent.
// Rebase is the only operation that replaces a captured original; every changed
// field group/dependency requires an explicit, snapshot-bound user choice.
func Prepare(e Envelope, cmd Command, s Snapshot) (Envelope, error) {
	c := e.Candidate
	if cmd.Operation == StageVLANMembership {
		var err error
		cmd, err = prepareVLANMembership(c, cmd, s)
		if err != nil {
			return e, err
		}
	}
	c.Intents = append([]StoredIntent{}, c.Intents...)
	// Any ordinary Candidate change invalidates Profile attribution. The
	// dedicated stage path may attach new provenance after checking the recipe
	// and target. Retain the old envelope's proof for already admitted records.
	for i := range c.Intents {
		if origin := c.Intents[i].AccessVLANProfile; origin != nil && origin.BindingRevision != "" {
			if cmd.Operation != "remove" && cmd.Operation != "discard" {
				return e, apitypes.Fail(409, "PROFILE_REAPPLY_RESTAGE_REQUIRED")
			}
			continue
		}
		c.Intents[i].AccessVLANProfile = nil
	}
	if c.Consumed != nil {
		return e, apitypes.Fail(409, "CANDIDATE_CONSUMED")
	}
	switch cmd.Operation {
	case "stage":
		if len(cmd.Intents) == 0 || len(cmd.Intents) > MaxIntents {
			return e, apitypes.Fail(422, "INVALID_INTENT")
		}
		for _, in := range cmd.Intents {
			if IsTelemetryOperation(in.Operation) && len(cmd.Intents) != 1 {
				return e, apitypes.Fail(409, "TELEMETRY_RESTAGE_REQUIRED")
			}
			if !IsTelemetryOperation(in.Operation) && (in.TelemetryProtocol != "" || in.TelemetryTargets != nil || in.TelemetrySettings != nil) {
				return e, apitypes.Fail(422, "INVALID_TELEMETRY_EXPORTER")
			}
			if (in.QoSType != "" || in.QoSMaximum != 0 || in.QoSQueues != nil) && in.Operation != QoSConfigure && in.Operation != QoSCreate ||
				in.QoSGeneration != "" && in.Operation != QoSCreate ||
				in.QoSBinding != nil && !IsQoSBindingOperation(in.Operation) {
				return e, apitypes.Fail(422, "INVALID_QOS_RATES")
			}
			if in.Multicast != nil && in.Operation != BridgeMulticastSet {
				return e, apitypes.Fail(422, "INVALID_MULTICAST_REQUEST")
			}
			if in.Protected != nil && in.Operation != PortIsolationSet {
				return e, apitypes.Fail(422, "INVALID_PORT_ISOLATION")
			}
			if in.SpanningTree != nil && !IsSpanningTreeOperation(in.Operation) {
				return e, apitypes.Fail(422, "INVALID_SPANNING_TREE_DRAFT")
			}
			if in.Topology != nil && !IsTopologyOperation(in.Operation) {
				return e, apitypes.Fail(422, "INVALID_TOPOLOGY_INTENT")
			}
			if in.Policing != nil && in.Operation != InterfacePolicingSet {
				return e, apitypes.Fail(422, "INVALID_INTERFACE_POLICING")
			}
		}
		if slices.ContainsFunc(c.Intents, func(i StoredIntent) bool { return i.Operation == BridgeMulticastSet }) || cmd.Intents[0].Operation == BridgeMulticastSet {
			var err error
			c, err = stageMulticast(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if slices.ContainsFunc(c.Intents, func(i StoredIntent) bool { return i.Operation == PortIsolationSet }) || cmd.Intents[0].Operation == PortIsolationSet {
			var err error
			c, err = stageIsolation(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if hasSpanningTree(c.Intents) || IsSpanningTreeOperation(cmd.Intents[0].Operation) {
			var err error
			c, err = stageSpanningTree(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if slices.ContainsFunc(c.Intents, func(i StoredIntent) bool { return IsTopologyOperation(i.Operation) }) || IsTopologyOperation(cmd.Intents[0].Operation) {
			var err error
			c, err = stageTopology(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if slices.ContainsFunc(c.Intents, func(i StoredIntent) bool { return IsTelemetryOperation(i.Operation) }) || IsTelemetryOperation(cmd.Intents[0].Operation) {
			var err error
			c, err = stageTelemetry(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if slices.ContainsFunc(c.Intents, func(i StoredIntent) bool { return i.Operation == QoSCreate }) || cmd.Intents[0].Operation == QoSCreate {
			var err error
			c, err = stageQoSCreation(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if slices.ContainsFunc(c.Intents, func(i StoredIntent) bool { return IsQoSOperation(i.Operation) }) || IsQoSOperation(cmd.Intents[0].Operation) {
			var err error
			c, err = stageQoS(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if hasPolicing(c.Intents) || cmd.Intents[0].Operation == InterfacePolicingSet {
			var err error
			c, err = stagePolicing(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if hasMTU(c.Intents) || IsMTUOperation(cmd.Intents[0].Operation) {
			var err error
			c, err = stageMTU(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if hasPortDeletion(c.Intents) || cmd.Intents[0].Operation == InternalPortDelete {
			var err error
			c, err = stagePortDeletion(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if slices.ContainsFunc(c.Intents, func(i StoredIntent) bool { return i.Operation == InternalPortCreate }) || cmd.Intents[0].Operation == InternalPortCreate {
			var err error
			c, err = stageInternalPort(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if hasDeletion(c.Intents) || cmd.Intents[0].Operation == BridgeDelete {
			var err error
			c, err = stageDeletion(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		if hasCreation(c.Intents) || cmd.Intents[0].Operation == BridgeCreate {
			var err error
			c, err = stageCreation(c, cmd, s)
			if err != nil {
				return e, err
			}
			break
		}
		seen := map[string]bool{}
		for _, in := range cmd.Intents {
			if seen[in.ID] || !apitypes.ManagementID(in.ID) || in.Object.Table != "Port" || in.Operation != "port.vlan.set" && !IsBondOperation(in.Operation) {
				return e, apitypes.Fail(422, "UNSUPPORTED_CONFIGURATION")
			}
			seen[in.ID] = true
			p, ok := s.Ports[in.Object.ManagementID]
			if in.Object.Generation != s.Generation || c.Generation != nil && *c.Generation != s.Generation {
				return e, apitypes.Fail(409, "GENERATION_RECONCILIATION_REQUIRED")
			}
			if !ok || p.Binding != in.Object {
				return e, apitypes.Fail(409, "OBJECT_BINDING_CHANGED")
			}
			if in.VLANMigration != nil && (in.Operation != "port.vlan.set" || in.VLANMigration.Revision == "" ||
				!matchesVLANMigration(in.VLANMigration, p.VLANMigration)) {
				return e, apitypes.Fail(409, "CONFIG_MIGRATION_TARGET_CHANGED")
			}
			if in.Operation == "port.vlan.set" && !p.Known || IsBondOperation(in.Operation) && !p.BondKnown {
				return e, apitypes.Fail(409, "NATIVE_CONFIGURATION_UNKNOWN")
			}
			var desired *Bond
			if IsBondOperation(in.Operation) {
				var err error
				desired, err = bondDesired(in, p)
				if err != nil {
					return e, err
				}
			} else {
				if !inputValid(in.Value) || in.Mode != "" || in.LACP != "" || in.Fallback != "" || len(in.Members) != 0 {
					return e, apitypes.Fail(422, "UNSUPPORTED_CONFIGURATION")
				}
				in.Value = normalize(in.Value)
			}
			index := -1
			for n, prior := range c.Intents {
				if prior.ID == in.ID {
					index = n
					if prior.Object != in.Object || prior.Operation != in.Operation {
						return e, apitypes.Fail(422, "INTENT_BINDING_MISMATCH")
					}
				} else if prior.Object.ManagementID == in.Object.ManagementID {
					return e, apitypes.Fail(409, "DUPLICATE_FIELD_INTENT")
				}
			}
			if index >= 0 {
				// Identity and operation already match; editing keeps the
				// original native values and their captured dependencies.
				if IsBondOperation(in.Operation) {
					prior := c.Intents[index].Bond
					if prior == nil {
						return e, apitypes.Fail(409, "NATIVE_CONFIGURATION_UNKNOWN")
					}
					preserved := p
					preserved.Bond = *CloneBond(prior)
					var err error
					desired, err = bondDesired(in, preserved)
					if err != nil {
						return e, err
					}
				}
				c.Intents[index].Value = normalize(in.Value)
				if UsesQinQ(c.Intents[index]) && c.Intents[index].QinQ == nil {
					c.Intents[index].QinQ = cloneQinQ(p.QinQ)
				}
				c.Intents[index].Bond = desired
			} else {
				i := StoredIntent{ID: in.ID, Operation: in.Operation, Object: in.Object, Value: normalize(in.Value), Bond: desired, Schema: s.Schema}
				if in.VLANMigration != nil {
					review := *in.VLANMigration
					i.VLANMigration = &review
				}
				currentOriginal(&i, p)
				c.Intents = append(c.Intents, i)
			}
		}
		if len(c.Intents) > MaxIntents {
			return e, apitypes.Fail(429, "CANDIDATE_INTENT_LIMIT")
		}
		if c.Generation == nil {
			c.Generation = &s.Generation
			c.BaseRevision = &s.Revision
		}
	case "remove":
		seen := map[string]bool{}
		for _, id := range cmd.IntentIDs {
			if seen[id] {
				return e, apitypes.Fail(422, "INVALID_INTENT")
			}
			seen[id] = true
			index := slices.IndexFunc(c.Intents, func(i StoredIntent) bool { return i.ID == id })
			if index < 0 {
				return e, apitypes.Fail(404, "INTENT_NOT_FOUND")
			}
			c.Intents = slices.Delete(c.Intents, index, index+1)
		}
	case "discard":
		c.Intents = []StoredIntent{}
	case "rebase":
		if Review(c, s).DiffTruncated {
			return e, apitypes.Fail(429, "DIFF_BUDGET_EXCEEDED")
		}
		if c.Generation == nil || *c.Generation != s.Generation || cmd.Generation != s.Generation {
			return e, apitypes.Fail(409, "GENERATION_RECONCILIATION_REQUIRED")
		}
		if cmd.ConfigRevision != s.Revision || cmd.ConflictSnapshot == nil || *cmd.ConflictSnapshot != ConflictID(c, s) {
			return e, apitypes.Fail(409, "CONFLICT_SNAPSHOT_CHANGED")
		}
		resolutions := map[string]string{}
		for _, r := range cmd.Resolutions {
			if resolutions[r.IntentID] != "" || r.Choice != "keep-current" && r.Choice != "keep-mine" {
				return e, apitypes.Fail(422, "INVALID_RESOLUTION")
			}
			resolutions[r.IntentID] = r.Choice
		}
		next := []StoredIntent{}
		for _, i := range c.Intents {
			if IsTelemetryOperation(i.Operation) {
				return e, apitypes.Fail(409, "TELEMETRY_RESTAGE_REQUIRED")
			}
			if IsQoSOperation(i.Operation) {
				return e, apitypes.Fail(409, "QOS_RESTAGE_REQUIRED")
			}
			if i.Operation == SpanningTreePrepare {
				return e, apitypes.Fail(409, "SPANNING_TREE_RESTAGE_REQUIRED")
			}
			if IsTopologyOperation(i.Operation) {
				return e, apitypes.Fail(409, "TOPOLOGY_RESTAGE_REQUIRED")
			}
			if i.Operation == InterfacePolicingSet {
				return e, apitypes.Fail(409, "POLICING_RESTAGE_REQUIRED")
			}
			if i.Operation == BridgeMulticastSet {
				return e, apitypes.Fail(409, "MULTICAST_RESTAGE_REQUIRED")
			}
			if i.Operation == PortIsolationSet {
				return e, apitypes.Fail(409, "ISOLATION_RESTAGE_REQUIRED")
			}
			if IsMTUOperation(i.Operation) {
				return e, apitypes.Fail(409, "MTU_RESTAGE_REQUIRED")
			}
			if i.Operation == BridgeDelete || i.Operation == InternalPortDelete {
				return e, apitypes.Fail(409, "DELETION_RESTAGE_REQUIRED")
			}
			if i.Operation == BridgeCreate || i.Operation == InternalPortCreate {
				return e, apitypes.Fail(409, "CREATION_RESTAGE_REQUIRED")
			}
			p, reason := comparison(i, s)
			if i.VLANMigration != nil && reason != "" && resolutions[i.ID] != "keep-current" {
				return e, apitypes.Fail(409, "CONFIG_MIGRATION_RESTAGE_REQUIRED")
			}
			if reason == "GENERATION_RECONCILIATION_REQUIRED" || reason == "OBJECT_BINDING_CHANGED" || reason == "NATIVE_CONFIGURATION_UNKNOWN" || reason == "SCHEMA_CHANGED" || reason == "BOND_MEMBER_BINDINGS_CHANGED" {
				return e, apitypes.Fail(409, reason)
			}
			choice := resolutions[i.ID]
			delete(resolutions, i.ID)
			if reason != "" && choice == "" {
				return e, apitypes.Fail(409, "RESOLUTION_REQUIRED")
			}
			if choice == "keep-current" {
				continue
			}
			currentOriginal(&i, p)
			next = append(next, i)
		}
		if len(resolutions) != 0 {
			return e, apitypes.Fail(422, "INVALID_RESOLUTION")
		}
		c.Intents = next
		c.BaseRevision = &s.Revision
	default:
		return e, apitypes.Fail(422, "UNSUPPORTED_CONFIGURATION")
	}
	c.Revision = repository.NewID()
	c.State = "dirty"
	if len(c.Intents) == 0 {
		c.State = "empty"
		c.Generation = nil
		c.BaseRevision = nil
	}
	e.Candidate = c
	e.Sequence++
	e.Seal = ""
	if e.Sequence <= 0 {
		return e, apitypes.Fail(429, "CANDIDATE_REVISION_LIMIT")
	}
	if cmd.Operation == "stage" && len(c.Intents) == 1 {
		if graph := c.Intents[0].Topology; graph != nil {
			graph.MemberNames = topologyMemberNames(s.Topology, graph.Before, graph.After)
			// Leave space for the 64-character envelope seal added by Manager.
			if len(graph.MemberNames) != 0 {
				document, _ := json.Marshal(e)
				if len(document) > MaxDocument-64 {
					graph.MemberNames = nil
				}
			}
		}
	}
	return e, Budget(e)
}

func Checks(c Candidate, s Snapshot) ([]Gate, []Diff) {
	v := Compare(c, s)
	checks := append([]Gate{}, v.Checks...)
	if len(c.Intents) == 0 {
		checks = append(checks, gate("EMPTY_CANDIDATE", "blocked", ""))
	}
	for _, i := range c.Intents {
		if IsTelemetryOperation(i.Operation) {
			checks = append(checks, gate("TELEMETRY_EXPORTER_SAFE_APPLY", "allowed", i.ID))
			continue
		}
		if i.Operation == QoSCreate {
			checks = append(checks, gate("QOS_CREATION_UNBOUND_SAFE_APPLY", "allowed", i.ID))
			continue
		}
		if i.Operation == QoSAttach {
			checks = append(checks, gate("QOS_ATTACHMENT_CHECK_AT_DISPATCH", "allowed", i.ID))
			continue
		}
		if i.Operation == QoSDetach {
			checks = append(checks, gate("QOS_DETACHMENT_CHECK_AT_DISPATCH", "allowed", i.ID))
			continue
		}
		if i.Operation == QoSConfigure {
			checks = append(checks, gate("QOS_INSTALLED_RATES_CHECK_AT_DISPATCH", "allowed", i.ID))
			continue
		}
		if i.Operation == BridgeMulticastSet {
			checks = append(checks, multicastChecks(i, s)...)
			continue
		}
		if i.Operation == PortIsolationSet {
			checks = append(checks, isolationChecks(i, s)...)
			continue
		}
		if IsSpanningTreeOperation(i.Operation) {
			checks = append(checks, spanningTreeChecks(i, s)...)
			continue
		}
		if IsTopologyOperation(i.Operation) {
			checks = append(checks, topologyChecks(i, s)...)
			continue
		}
		if i.Operation == InterfacePolicingSet {
			checks = append(checks, policingChecks(i, s)...)
			continue
		}
		if IsMTUOperation(i.Operation) {
			checks = append(checks, mtuChecks(i, s)...)
			continue
		}
		if i.Operation == InternalPortDelete {
			checks = append(checks, portDeletionChecks(i, s)...)
			continue
		}
		if i.Operation == InternalPortCreate {
			checks = append(checks, internalPortChecks(i, s)...)
			continue
		}
		if i.Operation == BridgeDelete {
			checks = append(checks, deletionChecks(i, s)...)
			continue
		}
		if i.Operation == BridgeCreate {
			checks = append(checks, creationChecks(i, s)...)
			continue
		}
		p, ok := s.Ports[i.Object.ManagementID]
		if !ok {
			continue
		}
		if IsBondOperation(i.Operation) {
			checks = append(checks, bondChecks(i, p)...)
			continue
		}
		mode := i.Value.Mode
		if mode == nil && UsesQinQ(i) {
			implicit := "trunk"
			if i.Value.Tag != nil {
				implicit = "access"
			}
			mode = &implicit
		}
		if !p.SchemaSupported || mode == nil || !slices.Contains(p.Modes, *mode) {
			checks = append(checks, gate("SCHEMA_UNSUPPORTED", "blocked", i.ID))
		}
		if p.Authority != "local-managed" {
			code := "OWNERSHIP_UNKNOWN"
			if p.Authority == "externally-controlled" {
				code = "EXTERNALLY_CONTROLLED"
			}
			checks = append(checks, gate(code, "blocked", i.ID))
		}
		if UsesQinQ(i) {
			checks = append(checks, qinqChecks(i, p)...)
		} else if i.Before.Mode != nil && !slices.Contains([]string{"access", "trunk", "native-tagged", "native-untagged"}, *i.Before.Mode) || len(i.Before.CVLANs) != 0 {
			checks = append(checks, gate("NATIVE_SEMANTICS_UNPROVEN", "blocked", i.ID))
		}
		if i.Before.Mode == nil {
			checks = append(checks, gate("NATIVE_DEFAULT_MODE_PRESERVED", "allowed", i.ID))
		}
		for _, n := range append(append([]int{}, i.Before.Trunks...), i.Before.CVLANs...) {
			if n == 0 || n == 4095 {
				checks = append(checks, gate("RESERVED_VLAN_OBSERVED", "blocked", i.ID))
				break
			}
		}
		if i.Before.Tag != nil && (*i.Before.Tag == 0 || *i.Before.Tag == 4095) {
			checks = append(checks, gate("RESERVED_VLAN_OBSERVED", "blocked", i.ID))
		}
		if len(i.Value.Trunks) == 0 && i.Value.Mode != nil && *i.Value.Mode != "access" && *i.Value.Mode != "dot1q-tunnel" {
			checks = append(checks, gate("EMPTY_TRUNKS_MEANS_ALL_VLANS", "allowed", i.ID))
		}
	}
	checks = append(checks, gate("SAFE_APPLY_REQUIRED", "allowed", ""))
	return checks, v.Diff
}
func Passed(checks []Gate) bool {
	for _, g := range checks {
		if g.State != "allowed" {
			return false
		}
	}
	return true
}
