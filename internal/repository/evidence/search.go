package evidence

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/queryview"
)

const searchableEvidence = 512

// SearchRetained projects only authorized, bounded evidence summaries. The
// source queries run in one SQLite statement, with permissions before LIMIT.
func SearchRetained(ctx context.Context, q Query, claims authn.Claims, term, selection string, now time.Time) ([]queryview.Hit, []queryview.Group, error) {
	var clauses []string
	var args []any
	var groups []queryview.Group
	at := map[string]int{}
	for _, choice := range []struct{ kind, capability, sql string }{
		{"job", "jobs.read", "SELECT 'job',document FROM (SELECT document FROM evidence_jobs WHERE owner_id=? AND capability IN (SELECT value FROM json_each(?)) ORDER BY id DESC LIMIT ?)"},
		{"event", "events.read", "SELECT 'event',document FROM (SELECT document FROM evidence_records WHERE collection='event' ORDER BY sequence DESC LIMIT ?)"},
		{"audit", "audit.read", "SELECT 'audit',document FROM (SELECT document FROM evidence_records WHERE collection='audit' ORDER BY sequence DESC LIMIT ?)"},
	} {
		if !slices.Contains(claims.Capabilities, choice.capability) || selection != "" && selection != choice.kind {
			continue
		}
		at[choice.kind] = len(groups)
		groups = append(groups, queryview.Group{Coverage: queryview.Coverage{
			Kind: choice.kind, Availability: "complete", Source: source(now, "Manager"),
		}})
		if choice.kind == "job" {
			caps, _ := json.Marshal(claims.Capabilities)
			args = append(args, claims.PrincipalID, string(caps))
		}
		clauses = append(clauses, choice.sql)
		args = append(args, searchableEvidence+1)
	}
	if len(clauses) == 0 {
		return nil, nil, nil
	}
	rows, err := q.QueryContext(ctx, strings.Join(clauses, " UNION ALL "), args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	counts := make([]int, len(groups))
	var hits []queryview.Hit
	for rows.Next() {
		var kind string
		var document []byte
		if err := rows.Scan(&kind, &document); err != nil {
			return nil, nil, err
		}
		index := at[kind]
		group := &groups[index]
		counts[index]++
		if counts[index] > searchableEvidence {
			group.Availability, group.Reason, group.Truncated = "degraded", "RETAINED_SEARCH_WINDOW_LIMIT", true
			continue
		}
		hit, err := searchableSummary(kind, document, claims, term)
		if err != nil {
			group.Availability, group.Reason, group.Truncated = "degraded", "RETAINED_EVIDENCE_UNPROVEN", true
			continue
		}
		if hit != nil {
			group.Matched++
			hits = append(hits, *hit)
		}
	}
	return hits, groups, rows.Err()
}

func searchableSummary(kind string, document []byte, claims authn.Claims, term string) (*queryview.Hit, error) {
	var id, state, sequence, label, origin string
	var observedAt time.Time
	if kind == "job" {
		var job Job
		if json.Unmarshal(document, &job) != nil || job.Owner != claims.PrincipalID || !slices.Contains(claims.Capabilities, job.Capability) {
			return nil, apitypes.Fail(503, "JOB_EVIDENCE_INVALID")
		}
		id, state, sequence, label, origin, observedAt = job.ID, job.State, job.Sequence, job.Operation, "Manager", job.Updated
	} else {
		var record Record
		if json.Unmarshal(document, &record) != nil || record.Collection != kind {
			return nil, apitypes.Fail(503, "EVIDENCE_INVALID")
		}
		id, state, sequence, label, origin, observedAt = record.ID, record.Result, record.Sequence, record.Operation, record.Origin, record.Created
	}
	// Search exactly the projected label, state and ID. Correlation IDs,
	// credentials, private payloads and related object names aren't searched.
	n, err := strconv.ParseUint(sequence, 10, 64)
	if !apitypes.ManagementID(id) || !code(label) || !code(state) || observedAt.IsZero() ||
		err != nil || strconv.FormatUint(n, 10) != sequence {
		return nil, apitypes.Fail(503, "EVIDENCE_INVALID")
	}
	if !queryview.Matches(term, id, label, state) {
		return nil, nil
	}
	hit := queryview.Result(id, kind, state, sequence, source(observedAt, origin), apitypes.Ref{Kind: kind, ID: id}, label)
	return &hit, nil
}
