package executions

import (
	"context"
	"errors"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
)

// ConfirmedProfilePorts selects historical confirmations for exactly one
// owner and immutable Profile revision. The document-based index preserves
// the original authority and covers confirmations from earlier versions.
func ConfirmedProfilePorts(ctx context.Context, q evidence.Query, owner, profile, revision, generation string, key []byte) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT f.id FROM field_executions f
		JOIN safe_applies s ON s.id=f.id AND s.state='confirmed'
		WHERE f.owner_id=? AND f.state='succeeded'
		AND (CASE WHEN json_valid(CAST(f.document AS TEXT)) THEN json_extract(CAST(f.document AS TEXT), '$.plan.envelope.candidate.intents[0].access_vlan_profile_origin.profile_id') END)=?
		AND (CASE WHEN json_valid(CAST(f.document AS TEXT)) THEN json_extract(CAST(f.document AS TEXT), '$.plan.envelope.candidate.intents[0].access_vlan_profile_origin.profile_revision') END)=?
		ORDER BY f.id LIMIT ?
	`, owner, profile, revision, MaxRecords+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var transactions []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		transactions = append(transactions, id)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	if len(transactions) > MaxRecords {
		return nil, apitypes.Fail(503, "PROFILE_CONFIRMATION_BUDGET")
	}

	ports := map[string]string{}
	for _, transaction := range transactions {
		p, err := ReadAccessVLANProfileApplication(ctx, q, owner, transaction, key)
		if err != nil {
			var problem *apitypes.Problem
			if errors.As(err, &problem) && problem.Status == 404 {
				return nil, apitypes.Fail(503, "PROFILE_APPLICATION_EVIDENCE_INVALID")
			}
			return nil, err
		}
		if p.Origin.ProfileID != profile || p.Origin.ProfileRevision != revision {
			return nil, apitypes.Fail(503, "PROFILE_APPLICATION_EVIDENCE_INVALID")
		}
		if p.Port.Generation != generation {
			continue
		}
		var active int
		if err = q.QueryRowContext(ctx, `
			SELECT count(*) FROM identities
			WHERE management_id=? AND ovs_uuid=? AND generation=? AND table_name='Port' AND state='active'
		`, p.Port.ManagementID, p.Port.OVSUUID, generation).Scan(&active); err != nil {
			return nil, err
		}
		if active == 1 {
			ports[p.Port.ManagementID] = p.Port.OVSUUID
		}
	}
	return ports, nil
}
