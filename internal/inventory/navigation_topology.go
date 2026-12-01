package inventory

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/queryview"
)

const (
	localTopologyRelations    = 32
	localTopologyObservations = 32
)

// LocalTopology exposes only directly incident native relationships. ARP,
// NDP and LLDP claims are annotations of the exact Interface that observed
// them, with no inferred peer nodes, identities or links.
func (s *Service) LocalTopology(ctx context.Context, claims authn.Claims, kind, id string) (queryview.Topology, error) {
	out := queryview.Topology{Scope: "one-hop-local", Nodes: []queryview.Node{}, Links: []queryview.Link{},
		Observations: []queryview.Observation{}, Sources: []queryview.Coverage{}}
	if !slices.Contains(claims.Capabilities, "inventory.read") || !slices.Contains(claims.Capabilities, "state.read") {
		return out, apitypes.Fail(403, "CAPABILITY_DENIED")
	}
	table := map[string]string{"bridge": "Bridge", "port": "Port", "interface": "Interface"}[kind]
	if (kind != "" || id != "") && (table == "" || !apitypes.ManagementID(id)) {
		return out, apitypes.Fail(422, "INVALID_TOPOLOGY_ANCHOR")
	}
	s.mu.RLock()
	v, failure, neighbors, lldp := s.current, s.failure, s.neighbors, s.lldp
	s.mu.RUnlock()
	now := s.now()
	native := navigationCoverage(v, failure, deviceViewFresh(v, failure, now))
	out.Availability, out.Reason = native.Availability, native.Reason
	out.Sources = append(out.Sources, native)
	out.Resource = queryview.Resource{ID: s.id, Kind: "local-topology", State: out.Availability,
		Sequence: "0", Source: native.Source, AllowedActions: []string{}}
	if id == "" {
		out.Availability, out.State, out.Reason = "unknown", "unknown", "TOPOLOGY_ANCHOR_REQUIRED"
		return out, ctx.Err()
	}
	if native.Availability != "complete" {
		return out, ctx.Err()
	}
	anchor, found := findNavigationNode(v, table, id, native.Source)
	if !found {
		return out, apitypes.Fail(404, "NOT_FOUND")
	}
	generation := v.decision.Generation
	out.Generation, out.Anchor = &generation, &anchor
	out.Sequence = strconv.FormatUint(v.sequence, 10)
	out.Nodes = append(out.Nodes, anchor)
	projectDirectTopology(v, table, anchor, native.Source, &out)
	if table == "Interface" {
		scope := neighborSelection{iface: id}
		neighbor := statusNeighbors(v, failure, neighbors, now, scope)
		peer := lldpStatus(v, failure, lldp, scope, now)
		neighborCoverage := topologyObservationCoverage("neighbor", neighbor, neighborSource(neighbors, neighbor), neighbors.truncated)
		lldpCoverage := topologyObservationCoverage("lldp", peer, lldpSource(lldp, peer), lldp.truncated)
		if neighbor.freshness == "fresh" {
			var shown int
			for _, row := range neighbors.entries {
				if !scope.includes(row.Binding) {
					continue
				}
				if shown == localTopologyObservations/2 {
					neighborCoverage.Truncated = true
					break
				}
				ref := apitypes.Ref{Kind: "neighbor", ID: row.ID}
				out.Observations = append(out.Observations, queryview.Observation{Reference: ref,
					Interface: anchor.Reference, Label: row.IP, State: row.State, Source: neighborCoverage.Source})
				shown++
			}
		}
		if peer.freshness == "fresh" {
			var shown int
			for _, row := range lldp.peers {
				if !scope.includes(row.binding) || !row.active(now) {
					continue
				}
				if shown == localTopologyObservations/2 {
					lldpCoverage.Truncated = true
					break
				}
				ref := apitypes.Ref{Kind: "lldp_neighbor", ID: row.id}
				observed := maps.Clone(lldpCoverage.Source)
				observed["observed_at"] = row.frame.ReceivedAt.UTC()
				out.Observations = append(out.Observations, queryview.Observation{Reference: ref,
					Interface: anchor.Reference, Label: queryview.Label(row.frame.SystemName, "LLDP advertisement"), State: "advertised", Source: observed})
				shown++
			}
		}
		out.Sources = append(out.Sources, neighborCoverage, lldpCoverage)
		for _, provider := range []queryview.Coverage{neighborCoverage, lldpCoverage} {
			out.Truncated = out.Truncated || provider.Truncated
			if out.Availability == "complete" && provider.Availability != "complete" {
				out.Availability, out.Reason = "degraded", "TOPOLOGY_OBSERVATION_PARTIAL"
			}
		}
	}
	if out.Truncated {
		out.Availability, out.Reason = "degraded", "TOPOLOGY_VIEW_TRUNCATED"
	}
	out.State = out.Availability
	out.ID = schemaID("local-topology-v1", Digest([]any{generation, out.Nodes, out.Links, out.Observations, out.Sources, out.Availability}))
	return out, ctx.Err()
}

func topologyObservationCoverage(kind string, state neighborStatus, source queryview.Source, truncated bool) queryview.Coverage {
	return queryview.Coverage{Kind: kind, Availability: state.availability, Reason: state.reason,
		Truncated: state.freshness == "fresh" && truncated, Eligible: &state.eligible, Observed: &state.observed, Source: source}
}

func findNavigationNode(v *view, table, id string, evidence queryview.Source) (queryview.Node, bool) {
	for uuid := range v.observation.Rows[table] {
		if binding := v.decision.Bindings[Key(table, uuid)]; binding.ManagementID == id {
			return navigationNode(v, table, uuid, evidence)
		}
	}
	return queryview.Node{}, false
}

func projectDirectTopology(v *view, table string, anchor queryview.Node, evidence queryview.Source, out *queryview.Topology) {
	missing := func() {
		out.Availability, out.Reason = "degraded", "TOPOLOGY_RELATION_UNPROVEN"
		out.Sources[0].Availability, out.Sources[0].Reason = out.Availability, out.Reason
	}
	if table != "Bridge" {
		parentTable, column, relation := "Bridge", "ports", "bridge-port"
		if table == "Interface" {
			parentTable, column, relation = "Port", "interfaces", "port-interface"
		}
		parentID := neighborParents(v, parentTable, column)[anchor.Native]
		node, ok := navigationNode(v, parentTable, parentID, evidence)
		if ok {
			out.Nodes = append(out.Nodes, node)
			out.Links = append(out.Links, queryview.Link{From: node.Reference, To: anchor.Reference, Kind: relation, Source: evidence})
		} else {
			missing()
		}
	}
	if table == "Interface" {
		return
	}
	children, column, relation := "Port", "ports", "bridge-port"
	if table == "Port" {
		children, column, relation = "Interface", "interfaces", "port-interface"
	}
	parents := neighborParents(v, table, column)
	membership := v.observation.Rows[table][anchor.Native].Values[column]
	links := refs(membership)
	switch native := membership.(type) {
	case string:
		if !apitypes.ManagementID(native) {
			missing()
		}
	case []any:
		if len(links) != len(native) {
			missing()
		}
	default:
		missing()
	}
	slices.SortFunc(links, strings.Compare)
	for _, id := range slices.Compact(links) {
		if len(out.Links) >= localTopologyRelations {
			out.Truncated = true
			out.Sources[0].Truncated = true
			break
		}
		node, ok := navigationNode(v, children, id, evidence)
		if !ok || parents[id] != anchor.Native {
			missing()
			continue
		}
		out.Nodes = append(out.Nodes, node)
		out.Links = append(out.Links, queryview.Link{From: anchor.Reference, To: node.Reference, Kind: relation, Source: evidence})
	}
}
