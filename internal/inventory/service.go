package inventory

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

type view struct {
	observation   Observation
	decision      Decision
	neighborScope neighborScope
	id            string
	digest        string
	sequence      uint64
}
type Service struct {
	managementNetworkScope         candidate.Binding
	fdb                            fdbCache
	lldp                           lldpCache
	neighbors                      neighborCache
	statisticsMu                   sync.Mutex
	statistics                     statisticsCache
	statisticsEpoch                uint64
	localTelemetry                 map[string]bool
	localMirrorObjects             map[string]bool
	localMirrorCreates             map[string]bool
	mirrorAuthorityRevision        string
	localTunnelObjects             map[string]bool
	localTunnelCreates             map[string]bool
	tunnelAuthorityRevision        string
	multicastGroupObserver         MulticastGroupObserver
	localMulticast                 map[string]bool
	multicastAuthorityRevision     string
	localIsolation                 map[string]bool
	isolationAuthorityRevision     string
	spanningTreeAuthorityRevision  string
	localSpanningTreeExecution     map[string]bool
	localSpanningTree              map[string]bool
	localTopology                  map[string]bool
	localTopologyCreates           map[string]bool
	registry                       Registry
	mu                             sync.RWMutex
	current                        *view
	failure                        string
	id                             string
	key                            []byte
	now                            func() time.Time
	localVLAN                      map[string]bool
	localBond                      map[string]bool
	localMTU                       map[string]bool
	localPolicing                  map[string]bool
	localQoS                       map[string]string
	localQoSDetach                 map[string]string
	localQoSAttach                 map[string]string
	localQoSCreateNames            map[string]bool
	localBridgeNames               map[string]bool
	localBridgeDeleteNames         map[string]bool
	localInternalPortTargets       map[string]bool
	localInternalPortDeleteTargets map[string]bool
	devices                        deviceCache
	policingObserver               PolicingObserver
	qosObserver                    QoSObserver
}

func New(r Registry) *Service {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic("system randomness unavailable")
	}
	return &Service{registry: r, id: repository.NewID(), key: key, now: time.Now, failure: "OVSDB_RESYNCING"}
}
func (s *Service) Previous(ctx context.Context) (Evidence, error) {
	d, err := s.registry.Previous(ctx)
	return d.Evidence, err
}
func (s *Service) Publish(ctx context.Context, o Observation) error {
	d, err := s.registry.Reconcile(ctx, o)
	if err != nil {
		s.Unavailable("INVENTORY_STORAGE_UNAVAILABLE")
		return err
	}
	s.install(o, d)
	return nil
}
func (s *Service) install(o Observation, d Decision) {
	digest := Digest(struct {
		Rows                                     Rows
		Schema, Generation, State, MirrorRuntime string
	}{o.Rows, o.Schema.Digest, d.Generation, d.State, o.MirrorRuntime})
	v := &view{observation: o, decision: d, id: repository.NewID(), digest: digest, sequence: 1}
	v.neighborScope = indexNeighbors(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil {
		v.sequence = s.current.sequence + 1
		if s.current.digest == digest {
			v.id = s.current.id
			v.sequence = s.current.sequence
		}
		if !s.current.neighborScope.equal(v.neighborScope) {
			s.neighbors.invalidate("NEIGHBORS_SCOPE_CHANGED")
			if len(s.lldp.grants) != 0 && !slices.Equal(lldpBindings(s.current, s.lldp.grants), lldpBindings(v, s.lldp.grants)) {
				s.lldp.invalidate("LLDP_RESYNCING")
			}
		}
	}
	s.fdb.install(v)
	s.current = v
	s.failure = ""
	s.devices.prune(v)
}
func (s *Service) Unavailable(code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failure = code
	s.statisticsEpoch++
	s.devices.invalidate()
	s.neighbors.invalidate("NEIGHBORS_RESYNCING")
	s.lldp.invalidate("OVS_ASSOCIATION_STALE")
	s.fdb.invalidate()
}
func (s *Service) Accept(ctx context.Context, digest, reason string) error {
	s.mu.RLock()
	v := s.current
	failure := s.failure
	s.mu.RUnlock()
	if v == nil || failure != "" || s.now().Sub(v.observation.Evidence.ObservedAt) > FreshFor {
		return apitypes.Fail(503, "INVENTORY_NOT_FRESH")
	}
	d, err := s.registry.Accept(ctx, v.observation, digest, reason)
	if err != nil {
		return err
	}
	s.install(v.observation, d)
	return nil
}
func (s *Service) PendingDigest() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.current == nil {
		return ""
	}
	return s.current.decision.PendingDigest
}
func (s *Service) Observed() bool { s.mu.RLock(); defer s.mu.RUnlock(); return s.current != nil }

type cursor struct {
	Principal, Permission, Operation, Filter, Generation, Snapshot, After string
	Selection, Order                                                      string
	Limit                                                                 int
	Expires                                                               int64
}

func (s *Service) Read(ctx context.Context, op string, path map[string]string, q url.Values, c authn.Claims) (any, error) {
	return s.read(ctx, op, path, q, c, nil, nil)
}

func (s *Service) read(ctx context.Context, op string, path map[string]string, q url.Values, c authn.Claims, portLabels *authn.PortLabelSelection, profile *ConfirmedProfilePortSelection) (any, error) {
	if !Operation(op) {
		return nil, apitypes.Fail(403, "OPERATION_DENIED")
	}
	if !slices.Contains(c.Capabilities, "inventory.read") {
		return nil, apitypes.Fail(403, "CAPABILITY_DENIED")
	}
	if op == "listStatistics" || op == "readStatistic" {
		return s.readStatistics(op, path, q, c)
	}
	if op == "listNeighbors" || op == "readNeighbor" {
		return s.readNeighbors(op, path, q, c)
	}
	if op == "listEndpoints" || op == "readEndpoint" {
		return s.readEndpoints(op, path, q, c)
	}
	if op == "listFdb" || op == "readFdbEntry" {
		return s.readFDB(op, path, q, c)
	}
	if op == "listLldp" || op == "readLldpNeighbor" {
		return s.readLLDP(op, path, q, c)
	}
	s.mu.RLock()
	v, failure, localVLAN, localBond, localMTU, localPolicing := s.current, s.failure, s.localVLAN, s.localBond, s.localMTU, s.localPolicing
	localSpanningTree := s.localSpanningTree
	localQoS, localQoSDetach, localQoSAttach := s.localQoS, s.localQoSDetach, s.localQoSAttach
	localQoSCreateNames := s.localQoSCreateNames
	localTelemetry := s.localTelemetry
	localIsolation := s.localIsolation
	localMulticast := s.localMulticast
	localTunnelObjects, localTunnelCreates, tunnelRevision := s.localTunnelObjects, s.localTunnelCreates, s.tunnelAuthorityRevision
	localMirrorObjects, localMirrorCreates, mirrorRevision := s.localMirrorObjects, s.localMirrorCreates, s.mirrorAuthorityRevision
	localSpanningTreeExecution := s.localSpanningTreeExecution
	localTopology, localTopologyCreates, localBridgeNames := s.localTopology, s.localTopologyCreates, s.localBridgeNames
	deviceEpoch := s.devices.epoch
	s.mu.RUnlock()
	now := s.now()
	fresh := "unknown"
	availability := "unavailable"
	reason := failure
	if v != nil {
		fresh = "fresh"
		availability = "complete"
		age := now.Sub(v.observation.Evidence.ObservedAt)
		if failure != "" || age < 0 || age > FreshFor {
			fresh = "stale"
			availability = "degraded"
			if reason == "" {
				reason = "OVSDB_OBSERVATION_EXPIRED"
			}
		}
		if v.decision.State != "confirmed" {
			availability = "degraded"
			reason = v.decision.Reason
		}
	}
	if op == "readInventory" {
		return s.status(v, fresh, availability, reason), nil
	}
	if profile != nil && (v == nil || fresh != "fresh" || availability != "complete" || profile.Generation != v.decision.Generation) {
		if q.Get("cursor") != "" {
			return nil, apitypes.Fail(410, "CURSOR_EXPIRED")
		}
		return nil, apitypes.Fail(503, "PROFILE_PORT_SCOPE_UNAVAILABLE")
	}
	if v == nil {
		return nil, apitypes.Fail(503, "OVSDB_RESYNCING")
	}
	if op != "readInventorySchema" && v.decision.State != "confirmed" {
		return nil, apitypes.Fail(503, "INSTANCE_RECONCILIATION_REQUIRED")
	}
	if portLabels != nil {
		if fresh != "fresh" || availability != "complete" {
			return nil, apitypes.Fail(503, "PORT_LABEL_SCOPE_UNAVAILABLE")
		}
		if portLabels.Generation != v.decision.Generation {
			if q.Get("cursor") != "" {
				return nil, apitypes.Fail(410, "CURSOR_EXPIRED")
			}
			return nil, apitypes.Fail(409, "PORT_LABEL_SCOPE_CHANGED")
		}
	}
	allowedConfig := slices.Contains(c.Capabilities, "configuration.read")
	bindingIndex := v.decision.Bindings
	var controllers map[string]controllerObservation
	if op == "listOpenflowControllers" || op == "readController" {
		var err error
		bindingIndex, controllers, err = readControllerObservations(ctx, v, fresh, allowedConfig)
		if err != nil {
			return nil, err
		}
	}
	qos := op == "listQos" || op == "readQos"
	telemetry := op == "listTelemetry" || op == "readTelemetry"
	if (qos || telemetry || slices.Contains([]string{"listTunnels", "readTunnel", "listMirrors", "readMirror"}, op)) && !allowedConfig {
		return nil, apitypes.Fail(403, "CAPABILITY_DENIED")
	}
	var qosPorts qosBindings
	if qos {
		if !v.observation.Schema.QoSConfiguration {
			return nil, apitypes.Fail(503, "QOS_SCHEMA_UNSUPPORTED")
		}
		qosPorts = indexQoSPorts(v)
	}
	if op == "readInventoryTopology" {
		if !allowedConfig {
			return nil, apitypes.Fail(403, "CAPABILITY_DENIED")
		}
		snapshot := candidate.Snapshot{Generation: v.decision.Generation}
		projectTopology(v, localTopology, localTopologyCreates, &snapshot)
		projectTunnel(v, localTunnelObjects, localTunnelCreates, tunnelRevision, &snapshot)
		projectMirror(v, localMirrorObjects, localMirrorCreates, mirrorRevision, &snapshot)
		var mirrorSelection map[string]bool
		if q.Get("domain") == "mirror" {
			mirrorSelection = mirrorCreationSelection(snapshot.Topology)
		}
		var tunnelSelection, tunnelTargets map[string]bool
		tunnelComplete := true
		if q.Get("domain") == "tunnel" {
			tunnelSelection, tunnelTargets, tunnelComplete = tunnelCreationSelection(snapshot.Topology)
		}
		nodes := []candidate.TopologyNode{}
		authority := map[string]bool{}
		for id, n := range snapshot.Topology.Nodes {
			if mirrorSelection != nil && !mirrorSelection[id] || tunnelSelection != nil && !tunnelSelection[id] {
				continue
			}
			nodes = append(nodes, n)
			authority[id] = snapshot.Topology.Authority[id]
		}
		slices.SortFunc(nodes, func(a, b candidate.TopologyNode) int {
			if a.Name < b.Name {
				return -1
			}
			if a.Name > b.Name {
				return 1
			}
			if a.Binding.ManagementID < b.Binding.ManagementID {
				return -1
			}
			return 1
		})
		truncated := len(nodes) > 64
		if truncated {
			if tunnelSelection != nil {
				// Never return dangling membership as a complete scoped graph.
				nodes = []candidate.TopologyNode{}
				tunnelTargets = map[string]bool{}
			} else {
				nodes = nodes[:64]
			}
		}
		authority = map[string]bool{}
		for _, node := range nodes {
			authority[node.Binding.ManagementID] = snapshot.Topology.Authority[node.Binding.ManagementID]
		}
		can := fresh == "fresh" && !truncated && snapshot.Topology.Supported && slices.Contains(c.Capabilities, "workspace.write") && slices.Contains(c.Capabilities, "ovs.topology.write")
		out := base(v.id, "inventory-topology", fresh, v)
		out["nodes"] = nodes
		out["authority"] = authority
		out["truncated"] = truncated
		out["availability"] = availability
		out["reason"] = reason
		out["editable"] = can
		out["creation_targets"] = localTopologyCreates
		out["tunnel_authority"] = snapshot.Topology.TunnelAuthority
		out["tunnel_creation_targets"] = localTunnelCreates
		out["tunnel_runtime_types"] = snapshot.Topology.TunnelTypes
		out["tunnel_editable"] = fresh == "fresh" && !truncated && snapshot.Topology.TunnelSupported && slices.Contains(c.Capabilities, "workspace.write") && slices.Contains(c.Capabilities, candidate.TunnelCapability)
		mirrorAuthority := map[string]bool{}
		for _, node := range nodes {
			if snapshot.Topology.MirrorAuthority[node.Binding.ManagementID] {
				mirrorAuthority[node.Binding.ManagementID] = true
			}
		}
		out["mirror_authority"] = mirrorAuthority
		out["mirror_creation_targets"] = localMirrorCreates
		out["mirror_editable"] = fresh == "fresh" && !truncated && snapshot.Topology.MirrorSupported && snapshot.Topology.MirrorRuntime != "" && slices.Contains(c.Capabilities, "workspace.write") && slices.Contains(c.Capabilities, candidate.MirrorCapability)
		if mirrorSelection != nil {
			out["scope"] = "Locally provisioned Mirror Bridges and their observed Port/Interface/Mirror graph; server validation retains the whole native graph."
			bounded := func(values map[string]bool) map[string]bool {
				out := map[string]bool{}
				for _, n := range nodes {
					if values[n.Binding.ManagementID] {
						out[n.Binding.ManagementID] = true
					}
				}
				return out
			}
			out["mirror_authority"] = bounded(snapshot.Topology.MirrorAuthority)
			out["tunnel_authority"] = bounded(snapshot.Topology.TunnelAuthority)
		}
		out["bridge_create_names"] = localBridgeNames
		out["review_policy"] = "High risk: review management connectivity and sole uplinks. New changes require desktop, current root object/name grants, native schema and Safe Apply. Foreign references, unsupported domains and host network dependencies block execution."
		if tunnelSelection != nil {
			for _, key := range []string{"authority", "editable", "creation_targets", "bridge_create_names", "mirror_authority", "mirror_creation_targets", "mirror_editable"} {
				delete(out, key)
			}
			out["scope"] = "Locally provisioned Tunnel creation Bridges and their complete observed Port/Interface graph; server validation retains the whole native graph."
			out["tunnel_creation_targets"] = tunnelTargets
			tunnelAuthority := map[string]bool{}
			for _, node := range nodes {
				tunnelAuthority[node.Binding.ManagementID] = snapshot.Topology.TunnelAuthority[node.Binding.ManagementID]
			}
			out["tunnel_authority"] = tunnelAuthority
			out["tunnel_editable"] = fresh == "fresh" && !truncated && tunnelComplete && len(tunnelTargets) != 0 &&
				snapshot.Topology.Capacity && snapshot.Topology.TunnelSupported && slices.Contains(c.Capabilities, "workspace.write") && slices.Contains(c.Capabilities, candidate.TunnelCapability)
			if !tunnelComplete {
				out["availability"], out["reason"] = "degraded", "TUNNEL_CREATION_TOPOLOGY_INCOMPLETE"
			}
		}
		for {
			body, err := json.Marshal(out)
			// The authenticated reader's existing response ceiling is 48 KiB.
			if err == nil && len(body) <= 48<<10 {
				break
			}
			if tunnelSelection != nil && len(nodes) != 0 {
				// Keep every returned scoped graph complete and all policy maps
				// bounded to those nodes. Private validation is unaffected.
				nodes = []candidate.TopologyNode{}
				out["nodes"] = nodes
				out["tunnel_authority"], out["tunnel_creation_targets"] = map[string]bool{}, map[string]bool{}
				out["truncated"], out["tunnel_editable"] = true, false
				continue
			}
			if len(nodes) == 0 {
				return nil, apitypes.Fail(429, "TOPOLOGY_VIEW_BUDGET_EXCEEDED")
			}
			delete(authority, nodes[len(nodes)-1].Binding.ManagementID)
			nodes = nodes[:len(nodes)-1]
			out["nodes"] = nodes
			out["truncated"] = true
			out["editable"] = false
			out["tunnel_editable"] = false
			out["mirror_editable"] = false
		}
		return out, nil
	}
	// SetLocalVLANPorts replaces the map; published observations are immutable.
	var tunnelSnapshot *candidate.Snapshot
	getTunnel := func() candidate.TopologySnapshot {
		if tunnelSnapshot == nil {
			snapshot := candidate.Snapshot{Generation: v.decision.Generation}
			projectTopology(v, localTopology, localTopologyCreates, &snapshot)
			projectTunnel(v, localTunnelObjects, localTunnelCreates, tunnelRevision, &snapshot)
			tunnelSnapshot = &snapshot
		}
		return tunnelSnapshot.Topology
	}
	var mirrorSnapshot *candidate.Snapshot
	getMirror := func() candidate.TopologySnapshot {
		if mirrorSnapshot == nil {
			snapshot := candidate.Snapshot{Generation: v.decision.Generation}
			projectTopology(v, localTopology, localTopologyCreates, &snapshot)
			projectMirror(v, localMirrorObjects, localMirrorCreates, mirrorRevision, &snapshot)
			mirrorSnapshot = &snapshot
		}
		return mirrorSnapshot.Topology
	}
	project := func(b Binding, kind string) (map[string]any, error) {
		if kind == "controller" {
			return controllers[b.ManagementID].resource(v, b, observationValidityMS(now, v.observation.Evidence.ObservedAt)), nil
		}
		if kind == "telemetry" {
			item, err := telemetryResource(v, b, fresh, op == "readTelemetry")
			if err == nil && op == "readTelemetry" {
				if status := telemetryWriteStatus(v, b, fresh, localTelemetry, c); status != nil {
					item["telemetry_write"] = status
				}
			}
			return item, err
		}
		if kind == "qos" {
			item, err := qosResource(v, b, fresh, qosPorts, op == "readQos")
			if err == nil && op == "readQos" {
				item["linux_qos"] = s.readQoSRuntime(ctx, v, b, fresh, qosPorts)
				item["qos_rate_edit"] = s.qosEditStatus(ctx, v, b, fresh, localQoS, qosPorts, c, false)
				item["qos_detach"] = s.qosEditStatus(ctx, v, b, fresh, localQoSDetach, qosPorts, c, true)
				item["qos_attach"] = s.qosAttachStatus(ctx, v, b, fresh, localQoSAttach, qosPorts, c)
			}
			return item, err
		}
		if kind == "tunnel" && (b.Table != "Port" || !portHasTunnel(v, v.observation.Rows["Port"][b.UUID])) {
			return nil, apitypes.Fail(404, "NOT_FOUND")
		}
		if kind == "spanning_tree" {
			var detail *spanningTreeDetail
			if op == "readSpanningTreeObservation" {
				detail = &spanningTreeDetail{prepare: localSpanningTree, execute: localSpanningTreeExecution, claims: c}
			}
			return spanningTreeResource(v, b, fresh, allowedConfig, detail)
		}
		item, err := resource(v, b, fresh, allowedConfig, kind)
		if err == nil && op == "readPort" {
			item["qos_binding"] = portQoSBinding(v, v.observation.Rows["Port"][b.UUID], allowedConfig)
		}
		if err == nil && kind == "tunnel" {
			item["native_tunnel"] = tunnelObservation(v, b, fresh, c, getTunnel())
		}
		if err == nil && kind == "mirror" {
			item["native_mirror"] = mirrorObservation(v, b, fresh, c, getMirror())
		}
		if err == nil && b.Table == "Bridge" {
			reason, authority := "CONFIGURATION_WITHHELD", "withheld"
			item["multicast_config"] = nil
			if allowedConfig {
				binding := candidate.Binding{ManagementID: b.ManagementID, OVSUUID: b.UUID, Table: "Bridge", Generation: v.decision.Generation}
				snapshot := candidate.Snapshot{Generation: v.decision.Generation}
				projectMulticast(v, localMulticast, &snapshot, []candidate.Binding{binding})
				p := snapshot.Multicasts[b.ManagementID]
				reason, authority = p.Gate, p.Authority
				if p.Known {
					item["multicast_config"] = p.Configuration
				} else {
					reason = "NATIVE_CONFIGURATION_UNKNOWN"
				}
				if !p.Supported {
					reason = "MULTICAST_SCHEMA_UNSUPPORTED"
				} else if p.Authority != "local-managed" {
					reason = "MULTICAST_AUTHORITY_REQUIRED"
				}
				if fresh != "fresh" {
					reason = "MULTICAST_OBSERVATION_STALE"
				} else if !slices.Contains(c.Capabilities, "workspace.write") || !slices.Contains(c.Capabilities, candidate.BridgeMulticastCapability) {
					reason = "CAPABILITY_DENIED"
				}
			}
			item["multicast_execution"] = map[string]any{"available": reason == "", "reason": reason, "authority": authority, "capability": candidate.BridgeMulticastCapability}
			if op == "readBridge" {
				item["multicast_groups"] = s.readMulticastGroups(ctx, v, b, fresh, allowedConfig)
			}
		}
		if err == nil && b.Table == "Port" {
			reason, authority := "CONFIGURATION_WITHHELD", "withheld"
			if allowedConfig {
				binding := candidate.Binding{ManagementID: b.ManagementID, OVSUUID: b.UUID, Table: "Port", Generation: v.decision.Generation}
				snapshot := candidate.Snapshot{Generation: v.decision.Generation}
				projectIsolation(v, localIsolation, &snapshot, []candidate.Binding{binding})
				p := snapshot.Isolations[b.ManagementID]
				reason, authority = p.Gate, p.Authority
				if !p.Known {
					reason = "NATIVE_CONFIGURATION_UNKNOWN"
				} else if !p.Supported {
					reason = "ISOLATION_SCHEMA_UNSUPPORTED"
				} else if p.Authority != "local-managed" {
					reason = "ISOLATION_AUTHORITY_REQUIRED"
				}
				if fresh != "fresh" {
					reason = "ISOLATION_OBSERVATION_STALE"
				} else if !slices.Contains(c.Capabilities, "workspace.write") || !slices.Contains(c.Capabilities, candidate.PortIsolationCapability) {
					reason = "CAPABILITY_DENIED"
				}
			}
			item["isolation_execution"] = map[string]any{"available": reason == "", "reason": reason, "authority": authority, "capability": candidate.PortIsolationCapability}
		}
		if err == nil && (op == "listPorts" || op == "listBridges" || op == "listBonds") {
			// Detail carries the shared projection. Avoid repeating it alongside
			// native fields in ordinary bounded inventory pages.
			delete(item, "spanning_tree")
		}
		if err == nil && b.Table == "Interface" && allowedConfig {
			binding := candidate.Binding{ManagementID: b.ManagementID, OVSUUID: b.UUID, Table: "Interface", Generation: v.decision.Generation}
			snapshot := candidate.Snapshot{Generation: v.decision.Generation}
			projectMTU(v, localMTU, &snapshot, []candidate.Binding{binding})
			projectPolicing(v, localPolicing, &snapshot, []candidate.Binding{binding})
			policing := snapshot.Policings[b.ManagementID]
			policingEditable := fresh == "fresh" && candidate.PolicingEditable(policing) && slices.Contains(c.Capabilities, "workspace.write") && slices.Contains(c.Capabilities, "ovs.interface.policing.write")
			item["policing_ownership"], item["policing_editable"] = policing.Authority, policingEditable
			p := snapshot.Interfaces[b.ManagementID]
			editable := fresh == "fresh" && candidate.MTUEditable(p) && slices.Contains(c.Capabilities, "workspace.write") && slices.Contains(c.Capabilities, "ovs.interface.mtu.write")
			item["mtu_ownership"], item["mtu_editable"] = p.Authority, editable
			item["mtu_clearable"] = editable && candidate.MTUClearable(p)
			if p.Default != nil {
				item["mtu_default"] = p.Default.MTU
			}
			item["mtu_default_reason"] = "Default MTU needs proven, stable Bridge devices and at least one contributor."
			if p.Default != nil {
				item["mtu_default_reason"] = ""
				if p.Requested != nil && p.Observed != *p.Requested {
					item["mtu_default_reason"] = "Wait for the current explicit MTU to be applied before switching to automatic MTU."
				} else if p.Requested == nil && p.Observed != p.Default.MTU {
					item["mtu_default_reason"] = "Automatic MTU is not yet proven by the observed device value."
				}
			}
			if field, ok := item["fields"].(map[string]any)["mtu_request"].(map[string]any); ok {
				field["ownership"], field["editable"] = p.Authority, editable
			}
			if editable {
				item["allowed_operations"] = []string{candidate.InterfaceMTUSet}
				if candidate.MTUClearable(p) {
					item["allowed_operations"] = []string{candidate.InterfaceMTUSet, candidate.InterfaceMTUClear}
				}
			}
			if policingEditable {
				ops, _ := item["allowed_operations"].([]string)
				item["allowed_operations"] = append(ops, candidate.InterfacePolicingSet)
				for _, name := range []string{"ingress_policing_rate", "ingress_policing_kpkts_rate"} {
					if field, ok := item["fields"].(map[string]any)[name].(map[string]any); ok {
						field["ownership"], field["editable"] = policing.Authority, true
					}
				}
			}
		}
		if err != nil || b.Table != "Port" || !allowedConfig {
			return item, err
		}
		binding := candidate.Binding{ManagementID: b.ManagementID, OVSUUID: b.UUID, Table: "Port", Generation: v.decision.Generation}
		p := candidateSnapshot(v, localVLAN, localBond, []candidate.Binding{binding}).Ports[b.ManagementID]
		editable := fresh == "fresh" && p.Known && p.SchemaSupported && p.Authority == "local-managed" && slices.Contains(c.Capabilities, "workspace.write") && slices.Contains(c.Capabilities, "ovs.port.vlan.write")
		for _, name := range []string{"vlan_mode", "tag", "trunks", "cvlans"} {
			if field, ok := item["fields"].(map[string]any)[name].(map[string]any); ok {
				field["ownership"], field["editable"] = p.Authority, editable
			}
		}
		item["vlan_ownership"], item["vlan_modes"] = p.Authority, p.Modes
		item["qinq_editable"] = editable && candidate.QinQEditable(p)
		if p.QinQ != nil {
			item["qinq_ethertype"] = p.QinQ.EtherType
		}
		if editable {
			item["allowed_operations"] = []string{"port.vlan.set"}
			if target, ok := candidate.AccessVLANProfileTargetFor(p, v.observation.Schema.Digest); ok {
				item["access_vlan_profile_target"] = target
			}
			if op == "readPort" && slices.Contains(c.Capabilities, "workspace.read") {
				if revision := candidate.VLANMembershipRevision(p, v.observation.Schema.Digest); revision != "" {
					item["vlan_membership_review_revision"] = revision
				}
			}
		}
		bondEditable := fresh == "fresh" && candidate.BondFieldsEditable(p) && slices.Contains(c.Capabilities, "workspace.write") && slices.Contains(c.Capabilities, "ovs.port.bond.write")
		item["bond_configuration"], item["bond_ownership"], item["bond_editable"] = p.Bond, p.BondAuthority, bondEditable
		if bondEditable {
			ops, _ := item["allowed_operations"].([]string)
			ops = append(ops, "port.lacp.set")
			if len(p.Members) >= 2 {
				ops = append(ops, "bond.configure")
			}
			item["allowed_operations"] = ops
		}
		return item, nil
	}
	if len(path) > 0 {
		kind := map[string]string{"readPort": "port", "readBridge": "bridge", "readInterface": "interface", "readBond": "bond", "readSpanningTreeObservation": "spanning_tree", "readTunnel": "tunnel", "readMirror": "mirror", "readQos": "qos", "readTelemetry": "telemetry", "readController": "controller"}[op]
		for _, b := range bindingIndex {
			for _, id := range path {
				if b.ManagementID == id && kindFor(b.Table) == tableKind(kind) {
					item, err := project(b, kind)
					if err != nil {
						return nil, err
					}
					if op == "readInterface" {
						item["linux_device"] = s.readDevice(v, b, fresh, deviceEpoch)
						item["linux_ingress_policing"] = s.readPolicing(ctx, v, b, fresh, allowedConfig)
					}
					return item, nil
				}
			}
		}
		return nil, apitypes.Fail(404, "NOT_FOUND")
	}
	limit := 100
	if q.Get("limit") != "" {
		var err error
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 || limit > 500 {
			return nil, apitypes.Fail(422, "INVALID_LIMIT")
		}
	}
	filter := q.Get("filter")
	if len(filter) > 1024 {
		return nil, apitypes.Fail(422, "INVALID_FILTER")
	}
	cur := cursor{Principal: c.PrincipalID, Permission: c.Revision, Operation: op, Filter: filter, Generation: v.decision.Generation, Snapshot: v.id, Limit: limit, Expires: now.Add(30 * time.Second).UnixMilli()}
	selection := interfaceSelection{}
	if op == "listInterfaces" {
		var err error
		selection, err = selectInterfaces(v, q, allowedConfig)
		if err != nil {
			return nil, err
		}
		cur.Selection, cur.Order = Digest(selection), "name-natural-v1"
	}
	if profile != nil {
		cur.Selection, cur.Order = Digest(struct {
			Profile *ConfirmedProfilePortSelection
			Labels  *authn.PortLabelSelection
		}{profile, portLabels}), "name-natural-v1"
	} else if portLabels != nil {
		cur.Selection, cur.Order = Digest(portLabels), "name-natural-v1"
	}
	if token := q.Get("cursor"); token != "" {
		if len(token) > 4096 {
			return nil, apitypes.Fail(410, "CURSOR_EXPIRED")
		}
		b, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil {
			return nil, apitypes.Fail(410, "CURSOR_EXPIRED")
		}
		b, err = authn.Unseal(s.key, b, []byte("inventory-page-v1"))
		if err != nil {
			return nil, apitypes.Fail(410, "CURSOR_EXPIRED")
		}
		var old cursor
		if json.Unmarshal(b, &old) != nil || old.Principal != cur.Principal || old.Permission != cur.Permission || old.Operation != cur.Operation || old.Filter != cur.Filter || old.Selection != cur.Selection || old.Order != cur.Order || old.Generation != cur.Generation || old.Snapshot != cur.Snapshot || old.Limit != cur.Limit || old.Expires <= now.UnixMilli() {
			return nil, apitypes.Fail(410, "CURSOR_EXPIRED")
		}
		cur = old
	}
	items := []map[string]any{}
	kind := map[string]string{"listPorts": "port", "listBridges": "bridge", "listInterfaces": "interface", "listBonds": "bond", "listSpanningTreeObservations": "spanning_tree", "listTunnels": "tunnel", "listMirrors": "mirror", "listQos": "qos", "listTelemetry": "telemetry", "listOpenflowControllers": "controller"}[op]
	ids := []string{}
	bindings := map[string]Binding{}
	if op == "readInventorySchema" {
		for _, table := range v.observation.Schema.Tables {
			if strings.Contains(strings.ToLower(table.Name), strings.ToLower(filter)) {
				ids = append(ids, table.Name)
			}
		}
	} else {
		for _, b := range bindingIndex {
			if kindFor(b.Table) != tableKind(kind) {
				continue
			}
			if profile != nil && (b.State != "active" || profile.Ports[b.ManagementID] != b.UUID) {
				continue
			}
			if portLabels != nil && (b.State != "active" || !slices.Contains(portLabels.PortIDs, b.ManagementID)) {
				continue
			}
			row := v.observation.Rows[b.Table][b.UUID]
			if kind == "tunnel" && !portHasTunnel(v, row) {
				continue
			}
			if kind == "bond" && len(refs(row.Values["interfaces"])) < 2 {
				continue
			}
			name := textValue(row.Values["name"])
			if qos {
				name = qosProfileAlias(row) + " " + textValue(row.Values["type"]) + " " + b.ManagementID
			}
			if kind == "controller" {
				name = controllers[b.ManagementID].target + " " + b.ManagementID
			}
			if !strings.Contains(strings.ToLower(name), strings.ToLower(filter)) {
				continue
			}
			if op == "listInterfaces" {
				matched, err := selection.matches(v, b, row)
				if err != nil {
					return nil, err
				}
				if !matched {
					continue
				}
			}
			ids = append(ids, b.ManagementID)
			bindings[b.ManagementID] = b
		}
	}
	sort.Strings(ids)
	if op == "listInterfaces" || portLabels != nil || profile != nil {
		slices.SortFunc(ids, func(a, b string) int {
			nameA := textValue(v.observation.Rows[bindings[a].Table][bindings[a].UUID].Values["name"])
			nameB := textValue(v.observation.Rows[bindings[b].Table][bindings[b].UUID].Values["name"])
			if n := naturalNameCompare(nameA, nameB); n != 0 {
				return n
			}
			return strings.Compare(a, b)
		})
	}
	start := 0
	if cur.After != "" {
		position := slices.Index(ids, cur.After)
		if position < 0 {
			return nil, apitypes.Fail(410, "CURSOR_EXPIRED")
		}
		start = position + 1
	}
	size := 0
	more := false
	for _, id := range ids[start:] {
		if len(items) >= limit {
			more = true
			break
		}
		var item map[string]any
		var err error
		if op == "readInventorySchema" {
			for _, table := range v.observation.Schema.Tables {
				if table.Name == id {
					item = base(schemaID(v.observation.Schema.Digest, table.Name), "schema_table", fresh, v)
					item["name"] = table.Name
					item["columns"] = table.Columns
					item["indexes"] = table.Indexes
					item["is_root"] = table.Root
					item["schema_digest"] = v.observation.Schema.Digest
					break
				}
			}
		} else {
			item, err = project(bindings[id], kind)
			if err != nil {
				return nil, err
			}
		}
		b, _ := json.Marshal(item)
		if len(b) > 40<<10 {
			return nil, apitypes.Fail(503, "INVENTORY_REPRESENTATION_BUDGET")
		}
		if size+len(b) > 40<<10 {
			more = true
			break
		}
		size += len(b)
		items = append(items, item)
		cur.After = id
	}
	var next any
	if more {
		b, _ := json.Marshal(cur)
		sealed, err := authn.Seal(s.key, b, []byte("inventory-page-v1"))
		if err != nil {
			return nil, err
		}
		next = base64.RawURLEncoding.EncodeToString(sealed)
	}
	page := map[string]any{"snapshot_id": v.id, "instance_generation": v.decision.Generation, "source": source(v, fresh, "ovsdb"), "availability": availability, "reason": reason, "items": items, "next_cursor": next, "truncated": more, "coverage": coverage(v)}
	if op == "listOpenflowControllers" {
		page["valid_for_ms"] = observationValidityMS(now, v.observation.Evidence.ObservedAt)
	}
	if op == "listQos" {
		page["qos_create"] = qosCreateStatus(v, localQoSCreateNames, fresh, c)
	}
	return page, nil
}
func (s *Service) status(v *view, fresh, availability, reason string) map[string]any {
	out := base(s.id, "inventory", fresh, v)
	out["availability"] = availability
	out["reason"] = reason
	out["configuration_ready"] = false
	out["instance_generation"] = nil
	out["reconciliation_state"] = "unknown"
	out["reviewed_evidence_digest"] = nil
	out["coverage"] = map[string]any{"state": "unknown", "max_rows": MaxRows}
	out["schema_digest"] = nil
	if v != nil {
		out["snapshot_id"] = v.id
		out["instance_generation"] = v.decision.Generation
		out["reconciliation_state"] = v.decision.State
		out["lifecycle_reason"] = v.decision.Reason
		out["reviewed_evidence_digest"] = v.decision.PendingDigest
		out["coverage"] = coverage(v)
		out["schema_digest"] = v.observation.Schema.Digest
		out["continuity_evidence"] = map[string]any{"root_uuid": v.observation.Evidence.Root, "anchor_count": len(v.observation.Evidence.Anchors), "file_available": v.observation.Evidence.File.Available, "server_file_bound": v.observation.Evidence.File.ServerHasFile, "file_binding_method": v.observation.Evidence.File.ServerBinding, "file_prefix_continues": v.observation.Evidence.File.PriorMatches, "monitor_continuous": v.observation.Evidence.Continuous}
		for _, root := range v.observation.Rows["Open_vSwitch"] {
			out["ovs_progress"] = map[string]any{"next_cfg": one(root.Values["next_cfg"]), "cur_cfg": one(root.Values["cur_cfg"]), "source": source(v, fresh, "ovsdb-progress")}
		}
	}
	return out
}
func coverage(v *view) map[string]any {
	counts := map[string]int{}
	for table, rows := range v.observation.Rows {
		counts[table] = len(rows)
	}
	return map[string]any{"state": "complete-for-selected-columns", "row_counts": counts, "max_rows": MaxRows, "max_bytes": MaxSnapshotBytes, "includes_linux": false, "linux_observations": "bounded Interface detail samples only; not an inventory-wide hardware scan", "option_keys": "peer,remote_ip,local_ip,dst_port,key; remaining keys withheld", "interface_status_keys": "driver_name,driver_version,firmware_version,bus_info,numa_id,if_type; remaining keys withheld", "schema_columns": "see /api/v1/inventory/schema"}
}
func source(v *view, fresh, authority string) map[string]any {
	var at any
	confidence := "unknown"
	if v != nil {
		at = v.observation.Evidence.ObservedAt
		confidence = "proven"
		if v.decision.State != "confirmed" {
			confidence = "partial"
		}
	}
	return map[string]any{"provider_id": "ovsdb", "authority": authority, "observed_at": at, "freshness": fresh, "confidence": confidence}
}
func base(id, kind, fresh string, v *view) map[string]any {
	seq := "0"
	if v != nil {
		seq = strconv.FormatUint(v.sequence, 10)
	}
	return map[string]any{"id": id, "resource_kind": kind, "state": fresh, "sequence": seq, "source": source(v, fresh, "ovsdb"), "allowed_actions": []string{}}
}
func kindFor(t string) string {
	return map[string]string{"Bridge": "bridge", "Port": "port", "Interface": "interface", "Mirror": "mirror", "QoS": "qos", "Controller": "controller"}[t]
}
func tableKind(k string) string {
	if k == "spanning_tree" || k == "telemetry" {
		return "bridge"
	}
	if k == "bond" || k == "tunnel" {
		return "port"
	}
	return k
}
func schemaID(digest, name string) string {
	h := Digest([]string{digest, name})
	return h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
}
func refs(v any) []string {
	out := []string{}
	if s, ok := v.(string); ok {
		return []string{s}
	}
	if a, ok := v.([]any); ok {
		for _, v := range a {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}
func one(v any) any {
	if a, ok := v.([]any); ok {
		if len(a) == 1 {
			return a[0]
		}
		return nil
	}
	return v
}
func textValue(v any) string { s, _ := one(v).(string); return s }
func nativeType(row Row, column string, config bool) string {
	value, known := row.Values[column].(string)
	if !known || !config {
		return "unknown"
	}
	if value == "" {
		return "default"
	}
	return value
}
func ref(v *view, table, uuid string) map[string]any {
	b := v.decision.Bindings[Key(table, uuid)]
	return map[string]any{"kind": kindFor(table), "id": b.ManagementID}
}
func parent(v *view, table, column, uuid string) (Row, bool) {
	var found Row
	for _, row := range v.observation.Rows[table] {
		if slices.Contains(refs(row.Values[column]), uuid) {
			if found.UUID != "" {
				return Row{}, false
			}
			found = row
		}
	}
	return found, found.UUID != ""
}

func operational(table, column string) bool {
	if table == "Mirror" && column == "statistics" {
		return true
	}
	if (table == "Bridge" || table == "Port") && (column == "status" || column == "rstp_status") {
		return true
	}
	return table == "Interface" && slices.Contains([]string{"link_state", "admin_state", "ofport", "ifindex", "mtu", "link_speed", "duplex", "status", "error"}, column)
}
func resource(v *view, b Binding, fresh string, config bool, kind string) (map[string]any, error) {
	row, exists := v.observation.Rows[b.Table][b.UUID]
	if !exists {
		return nil, apitypes.Fail(404, "NOT_FOUND")
	}
	if kind == "bond" && len(refs(row.Values["interfaces"])) < 2 {
		return nil, apitypes.Fail(404, "NOT_FOUND")
	}
	out := base(b.ManagementID, kind, fresh, v)
	out["management_id"] = b.ManagementID
	out["ovs_uuid"] = b.UUID
	out["instance_generation"] = v.decision.Generation
	out["name"] = row.Values["name"]
	values := map[string]any{}
	fields := map[string]any{}
	for _, table := range v.observation.Schema.Tables {
		if table.Name != b.Table {
			continue
		}
		for _, col := range table.Columns {
			if !col.Monitored {
				continue
			}
			value, known := row.Values[col.Name]
			available := "known"
			authority := "ovsdb-configuration"
			if operational(b.Table, col.Name) {
				authority = "ovs-vswitchd-observation"
			}
			// Structural identity is inventory scope. Configuration values additionally
			// require configuration.read even when state.read has already been checked.
			restricted := !config && !operational(b.Table, col.Name) && !slices.Contains([]string{"name", "ports", "interfaces"}, col.Name)
			if !known || restricted {
				value = nil
				available = "unknown"
			}
			if restricted {
				available = "withheld"
			}
			fields[col.Name] = map[string]any{"value": value, "availability": available, "source": source(v, fresh, authority), "schema_mutable": col.Mutable, "ownership": "unknown", "editable": false}
			if !operational(b.Table, col.Name) {
				values[col.Name] = value
			}
		}
	}
	if b.Table == "Interface" {
		projectInterfaceConfiguration(v, row, fields, values, fresh, config)
	}
	out["fields"] = fields
	out["config_revision"] = Digest(values)
	out["ownership"] = "unknown"
	out["allowed_operations"] = []string{}
	switch b.Table {
	case "Bridge":
		ports := []any{}
		for _, id := range refs(row.Values["ports"]) {
			ports = append(ports, ref(v, "Port", id))
		}
		out["port_refs"] = ports
		out["datapath_type"] = nativeType(row, "datapath_type", config)
		out["spanning_tree"] = spanningTreeBridge(v, row, fresh, config)
	case "Port":
		bridge, ok := parent(v, "Bridge", "ports", b.UUID)
		if !ok {
			return nil, apitypes.Fail(503, "INVENTORY_RELATION_UNKNOWN")
		}
		out["bridge_ref"] = ref(v, "Bridge", bridge.UUID)
		out["spanning_tree"] = spanningTreePortSummary(v, row, bridge, fresh, config)
		members := []any{}
		for _, id := range refs(row.Values["interfaces"]) {
			members = append(members, ref(v, "Interface", id))
		}
		out["interface_refs"] = members
		out["kind"] = "single"
		if len(members) > 1 {
			out["kind"] = "bond"
		}
		out["local_port"] = false
		for _, id := range refs(row.Values["interfaces"]) {
			iface := v.observation.Rows["Interface"][id]
			if row.Values["name"] == bridge.Values["name"] && iface.Values["name"] == bridge.Values["name"] {
				typ, known := iface.Values["type"].(string)
				if !known {
					out["local_port"] = nil
				} else if typ == "internal" {
					out["local_port"] = true
					break
				}
			}
		}
		var native any
		availability, reason := "unknown", any("configuration-withheld-or-column-unavailable")
		if config {
			mode, modeOK := row.Values["vlan_mode"]
			tag, tagOK := row.Values["tag"]
			trunks, trunksOK := row.Values["trunks"]
			cvlans, cvlansOK := row.Values["cvlans"]
			if modeOK && tagOK && trunksOK && cvlansOK {
				tags, err := vlans(tag)
				if err != nil {
					return nil, err
				}
				tt, err := vlans(trunks)
				if err != nil {
					return nil, err
				}
				cc, err := vlans(cvlans)
				if err != nil {
					return nil, err
				}
				var t any
				if len(tags) > 0 {
					t = tags[0]
				}
				native = map[string]any{"vlan_mode": one(mode), "tag": t, "trunks": tt, "cvlans": cc}
				availability, reason = "known", nil
			}
		}
		out["vlan"] = map[string]any{"availability": availability, "native": native, "source": source(v, fresh, "ovsdb-configuration"), "reason": reason}
		out["ovs_link_state"] = map[string]any{"value": nil, "source": source(v, "unknown", "member-interface-observation")}
		out["linux_carrier"] = map[string]any{"value": nil, "source": map[string]any{"provider_id": "linux", "authority": "linux-carrier", "observed_at": nil, "freshness": "unavailable", "confidence": "unknown"}}
		if kind == "bond" {
			out["member_refs"] = members
			out["lacp"] = "unknown"
			out["bond_mode"] = "unknown"
			if config {
				for _, col := range []string{"lacp", "bond_mode"} {
					if value := textValue(row.Values[col]); value != "" {
						out[col] = value
					}
				}
			}
		}
	case "Interface":
		p, ok := parent(v, "Port", "interfaces", b.UUID)
		if !ok {
			return nil, apitypes.Fail(503, "INVENTORY_RELATION_UNKNOWN")
		}
		out["port_ref"] = ref(v, "Port", p.UUID)
		bridge, ok := parent(v, "Bridge", "ports", p.UUID)
		if !ok {
			return nil, apitypes.Fail(503, "INVENTORY_RELATION_UNKNOWN")
		}
		out["bridge_ref"] = ref(v, "Bridge", bridge.UUID)
		out["port_kind"] = "single"
		if len(refs(p.Values["interfaces"])) > 1 {
			out["port_kind"] = "bond"
		}
		out["interface_type"] = nativeType(row, "type", config)
		out["patch_peer"] = interfacePatchPeer(v, row, bridge, fresh, config)
		out["internal"] = nil
		out["local_interface"] = nil
		if typ, known := row.Values["type"].(string); known && config {
			out["internal"] = typ == "internal"
			out["local_interface"] = typ == "internal" && len(refs(p.Values["interfaces"])) == 1 && row.Values["name"] == bridge.Values["name"] && p.Values["name"] == bridge.Values["name"]
		}
		if externalControl(row.Values["external_ids"]) || externalControl(p.Values["external_ids"]) || externalControl(bridge.Values["external_ids"]) {
			out["ownership"] = "externally-controlled"
		}
		for _, root := range v.observation.Rows["Open_vSwitch"] {
			if externalControl(root.Values["external_ids"]) {
				out["ownership"] = "externally-controlled"
			}
		}
		out["options"] = map[string]any{}
		if config {
			if options, ok := row.Values["options"].(map[string]any); ok {
				out["options"] = options
			}
		}
	}
	return out, nil
}
func vlans(v any) ([]int, error) {
	out := []int{}
	for _, s := range refs(v) {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > 4095 {
			return nil, apitypes.Fail(503, "OVSDB_VLAN_VALUE_INVALID")
		}
		out = append(out, n)
	}
	sort.Ints(out)
	return out, nil
}
