package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apicontract"
	"github.com/sampsonlor/ovs-webui/internal/queryview"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestNavigationBoundsSourceScanAndHonorsCancellation(t *testing.T) {
	s, observed, decision, claims := fixture(t)
	values := make([]any, queryVLANBudget)
	for i := range values {
		values[i] = i
	}
	for _, row := range observed.Rows["Port"] {
		row.Values["trunks"] = values
		row.Values["cvlans"] = []any{1}
	}
	s.install(observed, decision)
	hits, groups, _, err := s.SearchNavigation(t.Context(), claims, "vlan", "vlan")
	if err != nil || len(hits) != queryVLANBudget || len(groups) != 1 || groups[0].Matched != queryVLANBudget ||
		!groups[0].Truncated || groups[0].Reason != "VLAN_SEARCH_BUDGET" {
		t.Fatalf("expected a bounded partial result, got %d results and %v (%v)", len(hits), groups, err)
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	hits, _, _, err = s.SearchNavigation(cancelled, claims, "vlan", "vlan")
	if !errors.Is(err, context.Canceled) || len(hits) != 0 {
		t.Fatalf("cancelled read returned results: %d (%v)", len(hits), err)
	}
}

func TestNavigationSearchUsesAuthorizedCurrentEvidence(t *testing.T) {
	f := newNeighborTest(t)
	for _, port := range f.observation.Rows["Port"] {
		port.Values["cvlans"] = []any{"4095"}
	}
	f.service.install(f.observation, f.decision)
	f.service.SampleNeighbors(t.Context())
	hits, groups, generation, err := f.service.SearchNavigation(t.Context(), f.claims, "vlan", "")
	if err != nil || len(hits) != 0 || len(groups) != 5 || generation == nil ||
		slices.ContainsFunc(groups, func(g queryview.Group) bool { return g.Kind == "vlan" }) {
		t.Fatalf("restricted VLAN data affected search: %v %v %v", hits, groups, err)
	}
	f.claims.Capabilities = append(f.claims.Capabilities, "configuration.read")
	hits, groups, _, err = f.service.SearchNavigation(t.Context(), f.claims, "4095", "vlan")
	if err != nil || len(hits) != 2 || len(groups) != 1 || groups[0].Matched != 2 ||
		hits[0].ID == hits[1].ID || hits[0].Reference != hits[1].Reference || hits[0].Reference.Kind != "port" {
		t.Fatalf("native and customer VLANs lost explicit scope: %v %v %v", hits, groups, err)
	}
	hits, _, _, err = f.service.SearchNavigation(t.Context(), f.claims, f.binding.UUID, "interface")
	if err != nil || len(hits) != 1 || hits[0].Reference.ID != f.binding.ManagementID || hits[0].Native == nil {
		t.Fatalf("native identity lost its current management reference: %v %v", hits, err)
	}
	hits, groups, _, err = f.service.SearchNavigation(t.Context(), f.claims, "2001:0db8:0:0:0:0:0:2", "ip")
	if err != nil || len(hits) != 1 || groups[0].Matched != 1 || hits[0].Label != "2001:db8::2" ||
		hits[0].Reference.Kind != "endpoint" || hits[0].Source["authority"] != "linux-rtnetlink-neighbors" {
		t.Fatalf("search lost qualified IPv6 evidence: %v %v %v", hits, groups, err)
	}
	hits, groups, _, err = f.service.SearchNavigation(t.Context(), f.claims, "02:00:00:00:00:07", "mac")
	if err != nil || len(hits) != 1 || groups[0].Availability != "degraded" || len(groups[0].Sources) != 2 {
		t.Fatalf("fresh neighbor must keep missing FDB coverage explicit: %v %v %v", hits, groups, err)
	}
	f.now = f.now.Add(FreshFor + time.Second)
	hits, groups, generation, err = f.service.SearchNavigation(t.Context(), f.claims, "synthetic", "")
	if err != nil || len(hits) != 0 || generation != nil || len(groups) != 6 {
		t.Fatalf("stale inventory exposed old identities: %v %v %v", hits, groups, err)
	}
	for _, group := range groups {
		if group.Matched != 0 || group.Source["freshness"] != "stale" {
			t.Fatal("stale group looked like a complete empty result", group)
		}
	}
}

func TestLocalTopologyKeepsOnlyDirectRelationsAndScopedObservations(t *testing.T) {
	f := newNeighborTest(t)
	f.service.SampleNeighbors(t.Context())
	var bridge, port string
	for _, binding := range f.decision.Bindings {
		switch binding.Table {
		case "Bridge":
			bridge = binding.ManagementID
		case "Port":
			port = binding.ManagementID
		}
	}
	local, err := f.service.LocalTopology(t.Context(), f.claims, "bridge", bridge)
	if err != nil || local.Availability != "complete" || len(local.Links) != 1 || len(local.Nodes) != 2 ||
		local.Links[0].From.ID != bridge || local.Links[0].To.ID != port || len(local.Observations) != 0 {
		t.Fatalf("bridge graph exceeded one direct hop: %v %v", local, err)
	}
	local, err = f.service.LocalTopology(t.Context(), f.claims, "interface", f.binding.ManagementID)
	if err != nil || len(local.Links) != 1 || len(local.Nodes) != 2 || len(local.Sources) != 3 ||
		local.Availability != "degraded" || len(local.Observations) != 3 || local.Links[0].From.ID != port {
		t.Fatalf("interface graph or independent coverage changed: %v %v", local, err)
	}
	for _, row := range local.Observations {
		if row.Reference.Kind != "neighbor" || row.Interface.ID != f.binding.ManagementID ||
			row.Source["authority"] != "linux-rtnetlink-neighbors" {
			t.Fatal("unproven neighbor edge or mismatched source", row)
		}
	}
	again, err := f.service.LocalTopology(t.Context(), f.claims, "interface", f.binding.ManagementID)
	if err != nil || local.ID != again.ID || f.reads != 1 {
		t.Fatalf("read recollected or changed the shared graph: %v", err)
	}
	contract, err := apicontract.New()
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(local)
	var projection any
	if err != nil || json.Unmarshal(body, &projection) != nil {
		t.Fatal("unable to serialize topology", err)
	}
	if err := contract.Schemas["NavigationLocalTopology"].Validate(projection); err != nil {
		t.Fatal("topology does not match its typed response", err)
	}
	_, err = f.service.LocalTopology(t.Context(), f.claims, "interface", repository.NewID())
	neighborProblem(t, err, 404, "NOT_FOUND")
	denied := f.claims
	denied.Capabilities = []string{"state.read"}
	_, err = f.service.LocalTopology(t.Context(), denied, "interface", f.binding.ManagementID)
	neighborProblem(t, err, 403, "CAPABILITY_DENIED")
}
