package executions

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
)

// AccessVLANProfileApplication is historical evidence of one confirmed
// transaction. It carries no live Profile binding or future write authority.
type AccessVLANProfileApplication struct {
	TransactionID     string                            `json:"transaction_id"`
	ValidationID      string                            `json:"validation_id"`
	CandidateID       string                            `json:"candidate_id"`
	CandidateRevision string                            `json:"candidate_revision"`
	IntentID          string                            `json:"intent_id"`
	Origin            candidate.AccessVLANProfileOrigin `json:"origin"`
	Port              candidate.Binding                 `json:"port"`
	AppliedTag        int                               `json:"applied_vlan_tag"`
	ConfirmedAt       time.Time                         `json:"confirmed_at"`
}

func ReadAccessVLANProfileApplication(ctx context.Context, q evidence.Query, owner, transaction string, key []byte) (AccessVLANProfileApplication, error) {
	var proof AccessVLANProfileApplication
	r, err := load(ctx, q, transaction)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && r.Owner != owner) {
		return proof, apitypes.Fail(404, "NOT_FOUND")
	}
	if err != nil {
		return proof, err
	}
	e := r.Plan.Envelope
	intents := e.Candidate.Intents
	if len(intents) != 1 || intents[0].AccessVLANProfile == nil {
		return proof, apitypes.Fail(404, "PROFILE_APPLICATION_NOT_FOUND")
	}
	s, err := loadSafety(ctx, q, transaction)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && s.State != "confirmed") {
		return proof, apitypes.Fail(404, "PROFILE_APPLICATION_NOT_FOUND")
	}
	if err != nil {
		return proof, err
	}
	i := intents[0]
	origin := *i.AccessVLANProfile
	digest, digestErr := hex.DecodeString(origin.TargetRevision)
	if e.Verify(key, owner) != nil || e.Candidate.ID != r.CandidateID || e.Candidate.Revision != r.CandidateRevision ||
		r.Plan.ID != r.ID || r.Plan.Marker == "" || r.Plan.Generation != r.Generation ||
		e.Candidate.Generation == nil || *e.Candidate.Generation != r.Generation || i.Object.Generation != r.Generation ||
		r.Authorization.Owner != owner || r.Authorization.Validation != r.ValidationID ||
		r.State != "succeeded" || r.Outcome.Commit != "committed" || r.Outcome.Applied != "applied" ||
		r.Outcome.Observed == nil || r.Outcome.Observed.IsZero() || s.HealthyAt == nil || s.HealthyAt.IsZero() ||
		i.Operation != "port.vlan.set" || !apitypes.ManagementID(i.ID) || i.Object.Table != "Port" ||
		!apitypes.ManagementID(i.Object.ManagementID) || !apitypes.UUID(i.Object.OVSUUID) ||
		!recordedAccessTag(i.Before) || !recordedAccessTag(i.Value) || *i.Before.Tag == *i.Value.Tag ||
		!apitypes.ManagementID(origin.ProfileID) || !apitypes.ManagementID(origin.ProfileRevision) ||
		digestErr != nil || len(digest) != 32 {
		return proof, apitypes.Fail(503, "PROFILE_APPLICATION_EVIDENCE_INVALID")
	}
	var b []byte
	if err := q.QueryRowContext(ctx, `
		SELECT envelope FROM candidate_validations WHERE id=? AND owner_id=? AND candidate_id=? AND candidate_revision=?
	`, r.ValidationID, owner, r.CandidateID, r.CandidateRevision).Scan(&b); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = apitypes.Fail(503, "PROFILE_APPLICATION_EVIDENCE_INVALID")
		}
		return proof, err
	}
	var validated candidate.Envelope
	if json.Unmarshal(b, &validated) != nil || candidate.Digest(validated) != candidate.Digest(e) {
		return proof, apitypes.Fail(503, "PROFILE_APPLICATION_EVIDENCE_INVALID")
	}
	return AccessVLANProfileApplication{
		TransactionID: r.ID, ValidationID: r.ValidationID, CandidateID: r.CandidateID,
		CandidateRevision: r.CandidateRevision, IntentID: i.ID, Origin: origin,
		Port: i.Object, AppliedTag: *i.Value.Tag, ConfirmedAt: s.HealthyAt.UTC(),
	}, nil
}

func recordedAccessTag(v candidate.VLAN) bool {
	return v.Mode != nil && *v.Mode == "access" && v.Tag != nil && *v.Tag >= 1 && *v.Tag <= 4094 &&
		len(v.Trunks) == 0 && len(v.CVLANs) == 0
}
