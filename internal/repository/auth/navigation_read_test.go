package auth

import (
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/queryview"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestNavigationCursorBindsQueryVisibleEvidenceAndCredential(t *testing.T) {
	r := &Repository{key: make([]byte, 32)}
	now := time.Now().UTC()
	claims := authn.Claims{PrincipalID: repository.NewID(), CredentialID: repository.NewID(),
		CredentialKind: "session", Revision: repository.NewID(), Epoch: repository.NewID(), Capabilities: []string{"state.read", "inventory.read"}}
	generation := repository.NewID()
	source := queryview.Source{"provider_id": "ovsdb", "authority": "ovsdb-inventory", "observed_at": now, "freshness": "fresh", "confidence": "proven"}
	makeHit := func(name string) queryview.Hit {
		ref := apitypes.Ref{Kind: "port", ID: repository.NewID()}
		hit := queryview.Result(ref.ID, ref.Kind, "observed", "1", source, ref, name)
		hit.Generation = &generation
		return hit
	}
	hits := []queryview.Hit{makeHit("port-b"), makeHit("port-a")}
	groups := []queryview.Group{{Coverage: queryview.Coverage{Kind: "port", Availability: "complete", Source: source}, Matched: 2}}
	input, err := searchSelection(url.Values{"q": {" Port "}, "kind": {"port"}, "limit": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := r.searchPage(claims, input, hits, groups, &generation, now)
	if err != nil || len(first.Items) != 1 || first.Items[0].Label != "port-a" || first.Next == nil || first.Truncated {
		t.Fatal("first page lost stable order or bounded cardinality", first, err)
	}
	input.cursor = *first.Next
	source["observed_at"] = now.Add(time.Second)
	hits[0].Sequence = "2"
	next, err := r.searchPage(claims, input, hits, groups, &generation, now.Add(time.Second))
	if err != nil || len(next.Items) != 1 || next.Items[0].Label != "port-b" || next.Next != nil || next.Snapshot != first.Snapshot {
		t.Fatal("an unrelated provider heartbeat invalidated visible evidence", next, err)
	}
	requireExpired := func(c authn.Claims, p searchParameters, at time.Time) {
		t.Helper()
		_, err := r.searchPage(c, p, hits, groups, &generation, at)
		var problem *apitypes.Problem
		if !errors.As(err, &problem) || problem.Status != 410 || problem.Code != "CURSOR_EXPIRED" {
			t.Fatal("cursor escaped its original scope", err)
		}
	}
	second := claims
	second.CredentialID = repository.NewID()
	requireExpired(second, input, now)
	second = claims
	second.Revision = repository.NewID()
	requireExpired(second, input, now)
	different := input
	different.term = "port-b"
	requireExpired(claims, different, now)
	different = input
	different.cursor = "invalid-token"
	requireExpired(claims, different, now)
	requireExpired(claims, input, now.Add(31*time.Second))
	hits[0].Label = "renamed-port"
	requireExpired(claims, input, now)
}
