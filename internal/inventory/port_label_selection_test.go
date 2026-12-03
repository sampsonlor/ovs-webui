package inventory

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func labelPortFixture(t *testing.T) (*Service, Observation, Decision, authn.Claims, authn.PortLabelSelection) {
	t.Helper()
	s, observation, decision, claims := fixture(t)
	claims.Capabilities = append(claims.Capabilities, "workspace.read")
	picked := authn.PortLabelSelection{
		PrincipalID: claims.PrincipalID, Generation: decision.Generation,
		LabelRevision: repository.NewID(), MatchKey: strings.Repeat("a", 64),
		PortIDs: []string{},
	}
	for _, b := range decision.Bindings {
		if b.Table == "Interface" {
			picked.PortIDs = append(picked.PortIDs, b.ManagementID)
			break
		}
	}
	picked.PortIDs = append(picked.PortIDs, repository.NewID())
	for _, name := range []string{"p10", "p2", "retired"} {
		p, bridge, iface := repository.NewID(), repository.NewID(), repository.NewID()
		observation.Rows["Port"][p] = Row{UUID: p, Values: map[string]any{"name": name, "interfaces": []any{iface}}}
		observation.Rows["Bridge"][bridge] = Row{UUID: bridge, Values: map[string]any{"name": "br-" + name, "ports": []any{p}}}
		observation.Rows["Interface"][iface] = Row{UUID: iface, Values: map[string]any{"name": name, "type": "dummy"}}
		for table, id := range map[string]string{"Port": p, "Bridge": bridge, "Interface": iface} {
			b := Binding{Table: table, UUID: id, State: "active", ManagementID: repository.NewID()}
			if table == "Port" {
				if name == "retired" {
					b.State = "retired"
				}
				picked.PortIDs = append(picked.PortIDs, b.ManagementID)
			}
			decision.Bindings[Key(table, id)] = b
		}
	}
	slices.Sort(picked.PortIDs)
	s.install(observation, decision)
	return s, observation, decision, claims, picked
}

func TestPortLabelSelectionRunsBeforeNativePagingAndPreservesOrder(t *testing.T) {
	s, _, _, claims, selection := labelPortFixture(t)
	ctx := context.Background()
	q := url.Values{"limit": {"1"}}
	read := func(query url.Values, picked authn.PortLabelSelection) map[string]any {
		t.Helper()
		page, err := s.ReadUserLabelPorts(ctx, query, claims, picked)
		if err != nil {
			t.Fatal(err)
		}
		return page.(map[string]any)
	}
	first := read(q, selection)
	if !slices.Equal(selectionNames(first), []string{"p2"}) {
		t.Fatal("label selection was not globally ordered", selectionNames(first))
	}
	q.Set("cursor", first["next_cursor"].(string))
	last := read(q, selection)
	if !slices.Equal(selectionNames(last), []string{"p10"}) || last["next_cursor"] != nil {
		t.Fatal("label selection escaped active native matches", selectionNames(last))
	}
	if _, err := s.Read(ctx, "listPorts", nil, q, claims); selectionCode(err) != "CURSOR_EXPIRED" {
		t.Fatal("scoped cursor replayed an unfiltered native page", err)
	}
	q.Del("cursor")
	q.Set("filter", "p10")
	if names := selectionNames(read(q, selection)); !slices.Equal(names, []string{"p10"}) {
		t.Fatal("label selection bypassed the native filter", names)
	}
	selection.PortIDs, selection.LabelRevision = []string{}, ""
	if empty := read(q, selection); len(selectionNames(empty)) != 0 || empty["next_cursor"] != nil {
		t.Fatal("empty proved selection fell back to inventory")
	}
}

func TestPortLabelCursorBindsEntireSelectionPrincipalPermissionGenerationAndFreshness(t *testing.T) {
	s, observation, decision, claims, selection := labelPortFixture(t)
	ctx := context.Background()
	clock := observation.Evidence.ObservedAt
	s.now = func() time.Time { return clock }
	q := url.Values{"limit": {"1"}}
	first, err := s.ReadUserLabelPorts(ctx, q, claims, selection)
	if err != nil {
		t.Fatal(err)
	}
	q.Set("cursor", first.(map[string]any)["next_cursor"].(string))
	for _, change := range []func(*authn.PortLabelSelection){
		func(s *authn.PortLabelSelection) { s.LabelRevision = repository.NewID() },
		func(s *authn.PortLabelSelection) { s.MatchKey = strings.Repeat("b", 64) },
		func(s *authn.PortLabelSelection) { s.Generation = repository.NewID() },
		func(s *authn.PortLabelSelection) { s.PortIDs = s.PortIDs[1:] },
	} {
		changed := selection
		change(&changed)
		if _, err = s.ReadUserLabelPorts(ctx, q, claims, changed); selectionCode(err) != "CURSOR_EXPIRED" {
			t.Fatal("cursor survived a changed selection", err)
		}
	}
	changedClaims := claims
	changedClaims.Revision = repository.NewID()
	if _, err = s.ReadUserLabelPorts(ctx, q, changedClaims, selection); selectionCode(err) != "CURSOR_EXPIRED" {
		t.Fatal("cursor survived a permission revision change", err)
	}
	changedClaims.PrincipalID = repository.NewID()
	if _, err = s.ReadUserLabelPorts(ctx, q, changedClaims, selection); selectionCode(err) != "CAPABILITY_DENIED" {
		t.Fatal("cross-owner selection was accepted", err)
	}
	changedClaims = claims
	changedClaims.Capabilities = []string{"inventory.read", "state.read"}
	if _, err = s.ReadUserLabelPorts(ctx, q, changedClaims, selection); selectionCode(err) != "CAPABILITY_DENIED" {
		t.Fatal("selection lost workspace authorization", err)
	}
	clock = clock.Add(31 * time.Second)
	observation.Evidence.ObservedAt = clock
	s.install(observation, decision)
	if _, err = s.ReadUserLabelPorts(ctx, q, claims, selection); selectionCode(err) != "CURSOR_EXPIRED" {
		t.Fatal("cursor outlived its original deadline", err)
	}
	q.Del("cursor")
	s.Unavailable("OVSDB_UNAVAILABLE")
	if _, err = s.ReadUserLabelPorts(ctx, q, claims, selection); selectionCode(err) != "PORT_LABEL_SCOPE_UNAVAILABLE" {
		t.Fatal("stale inventory was treated as a complete selection", err)
	}
}

func TestPortLabelSelectionRejectsInvalidPrivateScope(t *testing.T) {
	s, _, _, claims, selection := labelPortFixture(t)
	for _, mutate := range []func(*authn.PortLabelSelection){
		func(s *authn.PortLabelSelection) { s.PortIDs = nil },
		func(s *authn.PortLabelSelection) { s.PortIDs = []string{"invalid"} },
		func(s *authn.PortLabelSelection) { s.PortIDs = []string{s.PortIDs[0], s.PortIDs[0]} },
		func(s *authn.PortLabelSelection) { s.PortIDs = []string{s.PortIDs[1], s.PortIDs[0]} },
		func(s *authn.PortLabelSelection) { s.PortIDs = make([]string, authn.MaxPortLabelSelection+1) },
		func(s *authn.PortLabelSelection) { s.MatchKey = strings.Repeat("A", 64) },
		func(s *authn.PortLabelSelection) { s.LabelRevision = "" },
	} {
		bad := selection
		mutate(&bad)
		_, err := s.ReadUserLabelPorts(context.Background(), nil, claims, bad)
		if selectionCode(err) != "INVALID_PORT_LABEL_SELECTION" {
			t.Fatal("invalid private scope was accepted", err)
		}
	}
}
