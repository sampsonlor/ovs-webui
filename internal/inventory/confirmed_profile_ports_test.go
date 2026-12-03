package inventory

import (
	"maps"
	"net/url"
	"slices"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestConfirmedProfileSelectionIntersectsExactNativeInventoryBeforePaging(t *testing.T) {
	s, observation, decision, claims, userLabel := labelPortFixture(t)
	profile := ConfirmedProfilePortSelection{
		Generation: decision.Generation, Profile: repository.NewID(), Revision: repository.NewID(),
		Ports: map[string]string{},
	}
	for _, binding := range decision.Bindings {
		if binding.Table != "Port" {
			continue
		}
		switch textValue(observation.Rows["Port"][binding.UUID].Values["name"]) {
		case "p2", "p10", "retired":
			profile.Ports[binding.ManagementID] = binding.UUID
		default:
			profile.Ports[binding.ManagementID] = repository.NewID()
		}
	}
	q := url.Values{"limit": {"1"}}
	read := func() map[string]any {
		t.Helper()
		page, err := s.ReadConfirmedProfilePorts(t.Context(), q, claims, &userLabel, profile)
		if err != nil {
			t.Fatal(err)
		}
		return page.(map[string]any)
	}
	restricted := claims
	restricted.Capabilities = slices.DeleteFunc(slices.Clone(claims.Capabilities), func(permission string) bool {
		return permission == "configuration.read"
	})
	if _, err := s.ReadConfirmedProfilePorts(t.Context(), q, restricted, nil, profile); selectionCode(err) != "CAPABILITY_DENIED" {
		t.Fatal("a principal without configuration read accessed the evidence filter", err)
	}
	first := read()
	if !slices.Equal(selectionNames(first), []string{"p2"}) {
		t.Fatal("confirmed selection was not ordered across the entire eligible inventory")
	}
	q.Set("cursor", first["next_cursor"].(string))
	last := read()
	if !slices.Equal(selectionNames(last), []string{"p10"}) || last["next_cursor"] != nil {
		t.Fatal("confirmed selection included a retired or replaced Port")
	}

	mutated := profile
	mutated.Revision = repository.NewID()
	if _, err := s.ReadConfirmedProfilePorts(t.Context(), q, claims, &userLabel, mutated); selectionCode(err) != "CURSOR_EXPIRED" {
		t.Fatal("cursor survived a different immutable Profile revision", err)
	}
	mutated = profile
	mutated.Ports = map[string]string{}
	if _, err := s.ReadConfirmedProfilePorts(t.Context(), q, claims, &userLabel, mutated); selectionCode(err) != "CURSOR_EXPIRED" {
		t.Fatal("cursor survived a change to exact native membership", err)
	}
	if _, err := s.Read(t.Context(), "listPorts", nil, q, claims); selectionCode(err) != "CURSOR_EXPIRED" {
		t.Fatal("private Profile cursor was accepted by the ordinary list", err)
	}
	q.Del("cursor")
	q.Set("filter", "p10")
	if !slices.Equal(selectionNames(read()), []string{"p10"}) {
		t.Fatal("the normal Port name filter did not intersect the Profile selection")
	}
	userLabel.PortIDs, userLabel.LabelRevision = []string{}, ""
	if len(selectionNames(read())) != 0 {
		t.Fatal("an empty private label filter did not intersect the Profile selection")
	}
	userLabel.PortIDs = slices.Sorted(maps.Keys(profile.Ports))
	userLabel.LabelRevision = repository.NewID()

	for _, row := range observation.Rows["Port"] {
		if textValue(row.Values["name"]) == "p10" {
			row.Values = maps.Clone(row.Values)
			row.Values["tag"] = 399
			observation.Rows["Port"][row.UUID] = row
			break
		}
	}
	s.install(observation, decision)
	if !slices.Equal(selectionNames(read()), []string{"p10"}) {
		t.Fatal("a later ordinary VLAN edit erased the historical Profile selection")
	}
}
