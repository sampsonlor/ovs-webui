package inventory

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/queryview"
)

const queryVLANBudget = 4096

func navigationInventoryKinds(claims authn.Claims, selection string) []string {
	if !slices.Contains(claims.Capabilities, "inventory.read") || !slices.Contains(claims.Capabilities, "state.read") {
		return nil
	}
	kinds := []string{}
	for _, kind := range []string{"bridge", "port", "interface", "vlan", "mac", "ip"} {
		if (selection == "" || selection == kind) && (kind != "vlan" || slices.Contains(claims.Capabilities, "configuration.read")) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// SearchNavigation only reads published inventory and observation caches.
// Unqualified or stale records contribute neither hits nor counts.
func (s *Service) SearchNavigation(ctx context.Context, claims authn.Claims, term, kind string) ([]queryview.Hit, []queryview.Group, *string, error) {
	kinds := navigationInventoryKinds(claims, kind)
	if len(kinds) == 0 {
		return nil, nil, nil, nil
	}
	s.mu.RLock()
	v, failure, fdb, neighbors, lldp := s.current, s.failure, s.fdb, s.neighbors, s.lldp
	s.mu.RUnlock()
	now := s.now()
	coverage := navigationCoverage(v, failure, deviceViewFresh(v, failure, now))
	if coverage.Availability != "complete" {
		return nil, navigationUnavailableGroups(kinds, coverage), nil, ctx.Err()
	}
	generation := v.decision.Generation
	sequence := strconv.FormatUint(v.sequence, 10)
	groups := make([]queryview.Group, 0, len(kinds))
	var hits []queryview.Hit
	var endpoints *endpointSnapshot
	for _, k := range kinds {
		group := queryview.Group{Coverage: coverage}
		group.Kind = k
		start := len(hits)
		switch k {
		case "vlan":
			var partial bool
			hits, group.Truncated, partial = appendSearchVLAN(ctx, hits, v, term, sequence, coverage.Source)
			if group.Truncated {
				group.Availability, group.Reason = "degraded", "VLAN_SEARCH_BUDGET"
			} else if partial {
				group.Availability, group.Reason = "degraded", "VLAN_OBSERVATION_PARTIAL"
			}
		case "mac", "ip":
			if endpoints == nil {
				data := evaluateEndpoints(v, failure, fdb, neighbors, lldp, now, endpointSelection{vlan: -1})
				endpoints = &data
			}
			group.Coverage, group.Sources = addressSearchCoverage(k, *endpoints)
			hits = appendSearchAddresses(ctx, hits, *endpoints, k, term, generation, sequence)
		default:
			table := map[string]string{"bridge": "Bridge", "port": "Port", "interface": "Interface"}[k]
			for uuid := range v.observation.Rows[table] {
				if err := ctx.Err(); err != nil {
					return nil, nil, nil, err
				}
				node, ok := navigationNode(v, table, uuid, coverage.Source)
				if !ok {
					group.Availability, group.Reason = "degraded", "NATIVE_IDENTITY_UNPROVEN"
					continue
				}
				if !queryview.Matches(term, node.Name, node.Native, node.Reference.ID) {
					continue
				}
				hit := queryview.Result(node.Reference.ID, k, "observed", sequence, node.Source, node.Reference, node.Name)
				hit.Generation, hit.Native = &generation, &node.Native
				hits = append(hits, hit)
			}
		}
		group.Matched = len(hits) - start
		groups = append(groups, group)
	}
	return hits, groups, &generation, ctx.Err()
}

func NavigationProviderUnavailable(claims authn.Claims, selection string) []queryview.Group {
	coverage := navigationCoverage(nil, "", false)
	coverage.Reason = "OVSDB_PROVIDER_DISABLED"
	return navigationUnavailableGroups(navigationInventoryKinds(claims, selection), coverage)
}

func navigationUnavailableGroups(kinds []string, coverage queryview.Coverage) []queryview.Group {
	out := make([]queryview.Group, 0, len(kinds))
	for _, kind := range kinds {
		section := coverage
		section.Kind = kind
		out = append(out, queryview.Group{Coverage: section})
	}
	return out
}

func navigationCoverage(v *view, failure string, fresh bool) queryview.Coverage {
	coverage := queryview.Coverage{Kind: "ovsdb", Availability: "unavailable", Reason: "OVSDB_RESYNCING",
		Source: source(nil, "unavailable", "ovsdb-inventory")}
	if v == nil {
		return coverage
	}
	if v.decision.State != "confirmed" {
		coverage.Reason = "INSTANCE_RECONCILIATION_REQUIRED"
		return coverage
	}
	if !fresh {
		coverage.Source = source(v, "stale", "ovsdb-inventory")
		coverage.Reason = "OVSDB_STALE"
		if failure != "" {
			coverage.Reason = failure
		}
		return coverage
	}
	coverage.Availability, coverage.Reason = "complete", ""
	coverage.Source = source(v, "fresh", "ovsdb-inventory")
	return coverage
}

func navigationNode(v *view, table, uuid string, evidence queryview.Source) (queryview.Node, bool) {
	binding := v.decision.Bindings[Key(table, uuid)]
	row, found := v.observation.Rows[table][uuid]
	if !found || binding.State != "active" || binding.Table != table || binding.UUID != uuid ||
		!apitypes.ManagementID(binding.ManagementID) || !apitypes.ManagementID(uuid) {
		return queryview.Node{}, false
	}
	return queryview.Node{
		Reference:  apitypes.Ref{Kind: kindFor(table), ID: binding.ManagementID},
		Generation: v.decision.Generation, Native: uuid, Name: queryview.Label(textValue(row.Values["name"]), kindFor(table)), Source: evidence,
	}, true
}

func appendSearchVLAN(ctx context.Context, hits []queryview.Hit, v *view, term, sequence string, source queryview.Source) ([]queryview.Hit, bool, bool) {
	portIDs := make([]string, 0, len(v.observation.Rows["Port"]))
	for id := range v.observation.Rows["Port"] {
		portIDs = append(portIDs, id)
	}
	slices.Sort(portIDs)
	generation := v.decision.Generation
	budget := queryVLANBudget
	partial := false
	for _, id := range portIDs {
		if ctx.Err() != nil {
			break
		}
		port, ok := navigationNode(v, "Port", id, source)
		if !ok {
			continue
		}
		row := v.observation.Rows["Port"][id]
		// Keep independent native fields independent. An empty trunk set
		// has an implicit native meaning and contributes no explicit VLANs.
		tag, tagOK := integers(row.Values["tag"])
		trunks, trunksOK := integers(row.Values["trunks"])
		customers, customersOK := integers(row.Values["cvlans"])
		if len(tag) > 1 {
			tag, tagOK = nil, false
		}
		partial = partial || !tagOK || !trunksOK || !customersOK
		for _, set := range []struct {
			class, name string
			numbers     []int
		}{{"vlan", "VLAN", append(tag, trunks...)}, {"customer-vlan", "Customer VLAN", customers}} {
			slices.Sort(set.numbers)
			for _, number := range slices.Compact(set.numbers) {
				if budget == 0 {
					return hits, true, partial
				}
				budget--
				label := queryview.Label(fmt.Sprintf("%s %d · %s", set.name, number, port.Name), set.name)
				if !queryview.Matches(term, label) {
					continue
				}
				id := schemaID("navigation-"+set.class+"-v1", fmt.Sprintf("%s/%s/%d", generation, port.Reference.ID, number))
				hit := queryview.Result(id, "vlan", "configured", sequence, source, port.Reference, label)
				hit.Generation = &generation
				hits = append(hits, hit)
			}
		}
	}
	return hits, false, partial
}

func addressSearchCoverage(kind string, snapshot endpointSnapshot) (queryview.Coverage, []queryview.Coverage) {
	indexes := []int{1}
	if kind == "mac" {
		indexes = []int{0, 1}
	}
	group := queryview.Coverage{Kind: kind, Availability: "unavailable", Reason: "ENDPOINT_OBSERVATION_UNAVAILABLE",
		Source: queryview.Unavailable("shared-observation", "endpoint-search", "unavailable")}
	var sources []queryview.Coverage
	fresh, stale, complete := false, false, true
	for _, i := range indexes {
		row := snapshot.sources[i]
		complete = complete && row.Availability == "complete"
		fresh = fresh || row.Source["freshness"] == "fresh"
		stale = stale || row.Source["freshness"] == "stale"
		group.Truncated = group.Truncated || row.Truncated
		sources = append(sources, queryview.Coverage{
			Kind: row.Kind, Availability: row.Availability, Reason: row.Reason, Truncated: row.Truncated, Source: row.Source,
		})
	}
	if complete {
		group.Availability, group.Reason = "complete", ""
	} else if fresh {
		group.Availability, group.Reason = "degraded", "ENDPOINT_OBSERVATION_PARTIAL"
	}
	if fresh {
		group.Source["freshness"], group.Source["confidence"] = "fresh", "partial"
	} else if stale {
		group.Source["freshness"] = "stale"
	}
	if len(sources) == 1 {
		group.Source = sources[0].Source
	}
	return group, sources
}

func appendSearchAddresses(ctx context.Context, hits []queryview.Hit, snapshot endpointSnapshot, kind, term, generation, sequence string) []queryview.Hit {
	canonical := term
	if kind == "mac" {
		if mac, err := net.ParseMAC(term); err == nil && len(mac) == 6 {
			canonical = mac.String()
		}
	} else if ip, err := netip.ParseAddr(term); err == nil && ip.Zone() == "" {
		canonical = ip.String()
	}
	for _, group := range snapshot.groups {
		if ctx.Err() != nil {
			break
		}
		// LLDP claims about remote identity never become MAC or IP evidence.
		if group.basis == "lldp" {
			continue
		}
		for i, row := range group.evidence {
			label := row.IP
			if kind == "mac" {
				if i > 0 {
					break
				}
				label = group.mac
			}
			if label == "" || !strings.Contains(label, canonical) {
				continue
			}
			ref := apitypes.Ref{Kind: "endpoint", ID: group.id}
			id := schemaID("navigation-"+kind+"-v1", group.id+"/"+label)
			hit := queryview.Result(id, kind, row.State, sequence, row.Source, ref, label)
			hit.Generation = &generation
			hits = append(hits, hit)
		}
	}
	return hits
}
