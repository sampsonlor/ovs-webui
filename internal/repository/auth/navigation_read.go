package auth

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/sampsonlor/ovs-webui/internal/apicontract"
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/queryview"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
)

const searchPageRows = 50

var navigationKinds = []string{"bridge", "port", "interface", "vlan", "mac", "ip", "job", "event", "audit"}

type navigationReadSource interface {
	SearchNavigation(context.Context, authn.Claims, string, string) ([]queryview.Hit, []queryview.Group, *string, error)
	LocalTopology(context.Context, authn.Claims, string, string) (queryview.Topology, error)
}

type searchParameters struct {
	term, kind, cursor string
	limit              int
}

func searchSelection(q url.Values) (searchParameters, error) {
	input := searchParameters{term: strings.ToLower(strings.TrimSpace(q.Get("q"))), kind: q.Get("kind"), cursor: q.Get("cursor"), limit: 100}
	// The generic page contract already includes filter. Keep it as a
	// type filter alongside the named kind parameter.
	if filter := q.Get("filter"); filter != "" {
		if input.kind != "" && input.kind != filter {
			return input, apitypes.Fail(422, "INVALID_SEARCH_KIND")
		}
		input.kind = filter
	}
	if input.term == "" || len(input.term) > 1024 || strings.ContainsFunc(input.term, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf)
	}) {
		return input, apitypes.Fail(422, "INVALID_SEARCH_QUERY")
	}
	if input.kind != "" && !slices.Contains(navigationKinds, input.kind) {
		return input, apitypes.Fail(422, "INVALID_SEARCH_KIND")
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			return input, apitypes.Fail(422, "INVALID_LIMIT")
		}
		input.limit = n
	}
	return input, nil
}

func navigationScope(claims authn.Claims) string {
	capabilities := slices.Clone(claims.Capabilities)
	slices.Sort(capabilities)
	return inventory.Digest([]any{claims.PrincipalID, claims.CredentialID, claims.CredentialKind,
		claims.Revision, claims.Epoch, capabilities})
}

// Query capture uses a bounded SQLite reader and already-published inventory
// snapshots. No repository writer is held while gathering or sorting results.
// The final response and idle touch require the same current grant.
func (r *Repository) readNavigation(ctx context.Context, credential string, op *apicontract.Operation, q url.Values) (authn.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var claims authn.Claims
	var input searchParameters
	var err error
	now := r.now()
	isSearch := op.ID == "searchResources"
	schema := "NavigationLocalTopology"
	if isSearch {
		schema = "NavigationSearchPage"
		if input, err = searchSelection(q); err != nil {
			return authn.Response{}, err
		}
	}
	var hits []queryview.Hit
	var groups []queryview.Group
	if err = r.store.Read(ctx, func(ctx context.Context, conn *sql.Conn) error {
		var err error
		claims, err = r.checkOperation(ctx, conn, credential, op, nil, false)
		if err != nil {
			return err
		}
		if !isSearch {
			return require(claims, "inventory.read", false, now.Unix())
		}
		hits, groups, err = evidence.SearchRetained(ctx, conn, claims, input.term, input.kind, now)
		return err
	}); err != nil {
		return authn.Response{}, err
	}
	provider, available := r.inventory.(navigationReadSource)
	var value any
	if isSearch {
		var generation *string
		if available {
			local, coverage, current, err := provider.SearchNavigation(ctx, claims, input.term, input.kind)
			if err != nil {
				return authn.Response{}, err
			}
			hits, groups, generation = append(hits, local...), append(groups, coverage...), current
		} else {
			groups = append(groups, inventory.NavigationProviderUnavailable(claims, input.kind)...)
		}
		value, err = r.searchPage(claims, input, hits, groups, generation, now)
	} else if available {
		value, err = provider.LocalTopology(ctx, claims, q.Get("kind"), q.Get("id"))
	} else {
		err = apitypes.Fail(503, "OVSDB_PROVIDER_DISABLED")
	}
	if err != nil {
		return authn.Response{}, err
	}
	body, err := json.Marshal(value)
	if err != nil {
		return authn.Response{}, err
	}
	if len(body) > 48<<10 {
		return authn.Response{}, apitypes.Fail(429, "RESPONSE_BUDGET_EXCEEDED")
	}
	if err := op.ValidateResponse(200, body); err != nil {
		return authn.Response{}, err
	}
	// The published response ref remains the original open Resource/Page
	// envelope, while this service validates its narrower typed projection.
	var projected any
	if err := json.Unmarshal(body, &projected); err != nil {
		return authn.Response{}, err
	}
	if err := r.contract.Schemas[schema].Validate(projected); err != nil {
		return authn.Response{}, fmt.Errorf("invalid navigation projection for %s", op.ID)
	}
	before := navigationScope(claims)
	if err := r.store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		current, err := r.checkOperation(ctx, tx, credential, op, nil, false)
		if err != nil {
			return err
		}
		if navigationScope(current) != before {
			return apitypes.Fail(403, "NAVIGATION_AUTHORITY_CHANGED")
		}
		return r.touch(ctx, tx, credential, current)
	}); err != nil {
		return authn.Response{}, err
	}
	return authn.Response{Status: 200, Body: body}, nil
}

type navigationCursor struct {
	Scope, Query, SnapshotID, Fingerprint string
	After                                 int
	Expires                               int64
}

func (r *Repository) searchPage(claims authn.Claims, input searchParameters, hits []queryview.Hit, groups []queryview.Group, generation *string, now time.Time) (queryview.SearchPage, error) {
	kindOrder := func(kind string) int { return slices.Index(navigationKinds, kind) }
	slices.SortFunc(groups, func(a, b queryview.Group) int { return kindOrder(a.Kind) - kindOrder(b.Kind) })
	slices.SortFunc(hits, func(a, b queryview.Hit) int {
		if difference := kindOrder(a.Kind) - kindOrder(b.Kind); difference != 0 {
			return difference
		}
		if difference := strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)); difference != 0 {
			return difference
		}
		return strings.Compare(a.ID, b.ID)
	})
	out := queryview.SearchPage{Items: []queryview.Hit{}, Groups: append([]queryview.Group{}, groups...), Generation: generation}
	for _, group := range groups {
		out.Truncated = out.Truncated || group.Truncated
	}
	cur := navigationCursor{
		Scope: navigationScope(claims), Query: inventory.Digest([]any{input.term, input.kind, input.limit}),
		SnapshotID: repository.NewID(), Fingerprint: searchFingerprint(hits, groups, generation), Expires: now.Add(30 * time.Second).UnixMilli(),
	}
	key := []byte("navigation-search-v1")
	if input.cursor != "" {
		token, err := base64.RawURLEncoding.DecodeString(input.cursor)
		expired := apitypes.Fail(410, "CURSOR_EXPIRED")
		if len(input.cursor) > 4096 || err != nil {
			return out, expired
		}
		plain, err := authn.Unseal(r.key, token, key)
		var old navigationCursor
		if err != nil || json.Unmarshal(plain, &old) != nil || old.Scope != cur.Scope || old.Query != cur.Query ||
			old.Fingerprint != cur.Fingerprint || old.After <= 0 || old.After >= len(hits) ||
			old.Expires <= now.UnixMilli() || !apitypes.ManagementID(old.SnapshotID) {
			return out, expired
		}
		cur = old
	}
	out.Snapshot = cur.SnapshotID
	end := min(len(hits), cur.After+min(input.limit, searchPageRows))
	out.Items = append(out.Items, hits[cur.After:end]...)
	if end < len(hits) {
		cur.After = end
		plain, _ := json.Marshal(cur)
		sealed, err := authn.Seal(r.key, plain, key)
		if err != nil {
			return out, err
		}
		next := base64.RawURLEncoding.EncodeToString(sealed)
		out.Next = &next
	}
	return out, nil
}

func searchFingerprint(hits []queryview.Hit, groups []queryview.Group, generation *string) string {
	// Collector heartbeats can refresh source time without invalidating
	// unchanged visible identities. Durable record versions still fence pages.
	withoutTime := func(source queryview.Source) queryview.Source {
		copy := maps.Clone(source)
		delete(copy, "observed_at")
		return copy
	}
	items := slices.Clone(hits)
	for i := range items {
		items[i].Source = withoutTime(items[i].Source)
		if items[i].Generation != nil {
			items[i].Sequence = "0"
		}
	}
	coverage := slices.Clone(groups)
	for i := range coverage {
		coverage[i].Source = withoutTime(coverage[i].Source)
		coverage[i].Sources = slices.Clone(coverage[i].Sources)
		for j := range coverage[i].Sources {
			coverage[i].Sources[j].Source = withoutTime(coverage[i].Sources[j].Source)
		}
	}
	return inventory.Digest([]any{generation, items, coverage})
}
