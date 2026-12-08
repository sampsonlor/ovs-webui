package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
)

func (r *Repository) preflightOVSLifecycle(ctx context.Context, credential string, input authn.Command, operation, originalJobID string) (apitypes.Result, error) {
	op, body, err := r.candidateCommand(input, operation)
	if err != nil {
		return apitypes.Result{}, err
	}
	original, err := r.InspectAuth(ctx, credential)
	if err != nil {
		return apitypes.Result{}, err
	}
	check := func(ctx context.Context, q querier) (authn.Claims, error) {
		c, err := r.checkOperation(ctx, q, credential, op, nil, true)
		if err != nil {
			return c, err
		}
		for _, permission := range []string{"state.read", "inventory.read"} {
			if err := require(c, permission, false, 0); err != nil {
				return c, err
			}
		}
		if originalJobID != "" {
			if err := require(c, "jobs.read", false, 0); err != nil {
				return c, err
			}
		}
		if c.RequestEpoch != input.Epoch {
			return c, apitypes.Fail(410, "REQUEST_EPOCH_CHANGED")
		}
		if c.PrincipalID != original.PrincipalID || c.CredentialID != original.CredentialID ||
			c.Revision != original.Revision || c.Epoch != original.Epoch {
			return c, apitypes.Fail(403, "LIFECYCLE_OBSERVATION_AUTHORITY_CHANGED")
		}
		return c, nil
	}
	authorize := func(ctx context.Context) error {
		return r.store.Read(ctx, func(ctx context.Context, conn *sql.Conn) error {
			_, err := check(ctx, conn)
			return err
		})
	}
	command := requests.Command{
		Principal: original.PrincipalID, Credential: original.CredentialID, Capability: "ovs.lifecycle.manage",
		Epoch: input.Epoch, Domain: "management", ID: input.RequestID, Operation: op.ID,
		Method: input.Method, URI: input.URI, Payload: body,
	}
	validateReplay := func(prior apitypes.Result) (apitypes.Result, error) {
		if err := r.store.Read(ctx, func(ctx context.Context, conn *sql.Conn) error {
			c, err := check(ctx, conn)
			if err != nil {
				return err
			}
			return evidence.ValidateLifecycleReplay(ctx, conn, c.PrincipalID, input.RequestID, input.Epoch, prior)
		}); err != nil {
			return apitypes.Result{}, err
		}
		return prior, nil
	}
	if prior, found, err := r.receipts.Replay(ctx, command, authorize); err != nil {
		return apitypes.Result{}, err
	} else if found {
		return validateReplay(prior)
	}

	var priorPlan lifecycle.InspectionPlan
	if originalJobID != "" {
		if err := r.store.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
			c, err := check(ctx, q)
			if err != nil {
				return err
			}
			priorPlan, err = evidence.LoadLifecycleInspectionOrigin(ctx, q, c.PrincipalID, input.Epoch, originalJobID)
			return err
		}); err != nil {
			return apitypes.Result{}, err
		}
	}

	// Native observation is bounded and runs outside the Manager write lock.
	plan, assessment, err := r.lifecycleView.InspectReviewed(ctx)
	if err != nil {
		return apitypes.Result{}, apitypes.Fail(409, "LIFECYCLE_PREFLIGHT_SCOPE_UNPROVEN")
	}
	if originalJobID != "" {
		assessment.Comparison = lifecycle.CompareInspections(originalJobID, priorPlan, plan)
		plan.RecheckOf = &lifecycle.InspectionOrigin{JobID: originalJobID, PlanSHA256: priorPlan.SHA256()}
	}
	raw, err := json.Marshal(assessment)
	if err != nil || len(raw) > 4096 {
		return apitypes.Result{}, apitypes.Fail(503, "LIFECYCLE_PREFLIGHT_UNAVAILABLE")
	}
	digest := sha256.Sum256(raw)
	unlock, err := r.lock(ctx)
	if err != nil {
		return apitypes.Result{}, err
	}
	defer unlock()

	result, err := r.receipts.Execute(ctx, command, authorize, func(ctx context.Context, tx *sql.Tx) (requests.Mutation, error) {
		c, err := check(ctx, tx)
		if err != nil {
			return requests.Mutation{}, err
		}
		if originalJobID != "" {
			latest, err := evidence.LoadLifecycleInspectionOrigin(ctx, tx, c.PrincipalID, input.Epoch, originalJobID)
			if err != nil {
				return requests.Mutation{}, err
			}
			if latest.SHA256() != priorPlan.SHA256() {
				return requests.Mutation{}, apitypes.Fail(503, "LIFECYCLE_PREFLIGHT_EVIDENCE_INVALID")
			}
		}
		req := evidence.RequestFrom(ctx)
		ref := &apitypes.Ref{Kind: "job", ID: repository.NewID()}
		inspection := evidence.LifecycleInspection{
			Plan: plan,
			Result: lifecycle.RecordedInspection{
				Identity: lifecycle.InspectionJobIdentity{
					Job: ref.ID, Owner: req.Principal, Request: req.ID, Epoch: req.Epoch,
					Correlation: req.Correlation, PlanSHA256: plan.SHA256(),
				},
				EvidenceJSON: raw, EvidenceSHA: hex.EncodeToString(digest[:]),
			},
		}
		if _, err = evidence.CreateJob(ctx, tx, evidence.Job{
			ID: ref.ID, Resource: ref, State: "succeeded", Business: "success", Commit: "not-applicable",
			Reason: "lifecycle-assessment-recorded", LifecycleInspection: &inspection, Created: r.now(),
		}); err != nil {
			return requests.Mutation{}, err
		}
		object, result := ref, "assessment-recorded"
		if assessment.Comparison != nil {
			object = &apitypes.Ref{Kind: "job", ID: originalJobID}
			result = "comparison-" + assessment.Comparison.State
		}
		if err = r.audit(ctx, tx, c, op.ID, ref.ID, result, input.RequestID, object, ref); err != nil {
			return requests.Mutation{}, err
		}
		if err = r.touch(ctx, tx, credential, c); err != nil {
			return requests.Mutation{}, err
		}
		return requests.Mutation{Status: 202, Resource: ref, Job: ref, Terminal: true, Body: json.RawMessage("{}")}, nil
	})
	if err == nil && result.Replayed {
		return validateReplay(result)
	}
	return result, err
}
