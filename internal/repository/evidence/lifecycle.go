package evidence

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

// LifecycleInspection carries private durable evidence for a terminal read-only
// Job. Its public projection contains only the authorized assessment.
type LifecycleInspection struct {
	Plan   lifecycle.InspectionPlan     `json:"plan"`
	Result lifecycle.RecordedInspection `json:"result"`
}

// ValidateLifecycleReceipt reopens the one original terminal assessment.
// Receipt recovery has no provider, so a broken durable link cannot enqueue new work.
func ValidateLifecycleReceipt(ctx context.Context, q Query, owner, requestID, epoch string, receipt apitypes.Receipt) error {
	if receipt.Job == nil || !apitypes.ManagementID(receipt.Job.ID) {
		return invalidLifecycleEvidence()
	}
	job, err := LoadJob(ctx, q, receipt.Job.ID)
	if err != nil {
		return invalidLifecycleEvidence()
	}
	return validateLifecycleJobReceipt(job, owner, requestID, epoch, receipt)
}

// LoadLifecycleInspectionOrigin opens the original Job and completed receipt
// from one Manager database view. A different owner gets the same result as
// for an absent Job. Restored Jobs from earlier request epochs stay historical.
func LoadLifecycleInspectionOrigin(ctx context.Context, q Query, owner, epoch, jobID string) (lifecycle.InspectionPlan, error) {
	job, err := LoadJob(ctx, q, jobID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (job.Owner != owner || job.Operation != lifecycle.InspectionOperation)) {
		return lifecycle.InspectionPlan{}, apitypes.Fail(404, "NOT_FOUND")
	}
	if err != nil {
		return lifecycle.InspectionPlan{}, err
	}
	if job.RequestEpoch != epoch {
		return lifecycle.InspectionPlan{}, apitypes.Fail(410, "REQUEST_EPOCH_CHANGED")
	}
	var raw []byte
	err = q.QueryRowContext(ctx, `
		SELECT receipt FROM api_receipts
		WHERE principal_id=? AND epoch=? AND domain='management' AND request_id=? AND operation=?
	`, owner, epoch, job.RequestID, lifecycle.InspectionOperation).Scan(&raw)
	var receipt apitypes.Receipt
	if err != nil || json.Unmarshal(raw, &receipt) != nil {
		return lifecycle.InspectionPlan{}, invalidLifecycleEvidence()
	}
	if err = validateLifecycleJobReceipt(job, owner, job.RequestID, epoch, receipt); err != nil {
		return lifecycle.InspectionPlan{}, err
	}
	return job.LifecycleInspection.Plan, nil
}

func validateLifecycleJobReceipt(job Job, owner, requestID, epoch string, receipt apitypes.Receipt) error {
	if receipt.RequestID != requestID || receipt.Domain != "management" || receipt.Epoch != epoch ||
		receipt.State != "completed" || receipt.Effect != "linked-resource" ||
		receipt.Job == nil || receipt.Job.Kind != "job" || !apitypes.ManagementID(receipt.Job.ID) ||
		receipt.Resource == nil || *receipt.Resource != *receipt.Job {
		return invalidLifecycleEvidence()
	}
	if job.ID != receipt.Job.ID || job.Owner != owner || job.RequestID != requestID ||
		job.RequestEpoch != epoch || job.Correlation != receipt.CorrelationID ||
		job.Capability != "ovs.lifecycle.manage" || job.LifecycleInspection == nil {
		return invalidLifecycleEvidence()
	}
	_, err := job.lifecycleAssessment()
	return err
}

// ValidateLifecycleReplay also binds the stored response to its authoritative receipt.
func ValidateLifecycleReplay(ctx context.Context, q Query, owner, requestID, epoch string, result apitypes.Result) error {
	if err := ValidateLifecycleReceipt(ctx, q, owner, requestID, epoch, result.Receipt); err != nil {
		return err
	}
	receipt := result.Receipt
	expected, err := json.Marshal(apitypes.Accepted{
		RequestID: receipt.RequestID, Domain: receipt.Domain, Epoch: receipt.Epoch,
		CorrelationID: receipt.CorrelationID, JobID: receipt.Job.ID, Resource: receipt.Resource,
	})
	if err != nil || result.Status != http.StatusAccepted || !bytes.Equal(result.Body, expected) {
		return invalidLifecycleEvidence()
	}
	return nil
}

func invalidLifecycleEvidence() error {
	return apitypes.Fail(503, "LIFECYCLE_PREFLIGHT_EVIDENCE_INVALID")
}

func (j Job) lifecycleAssessment() (json.RawMessage, error) {
	inspection := j.LifecycleInspection
	if inspection == nil {
		return nil, nil
	}
	if !lifecycle.InspectionJobOperation(j.Operation) || j.RequestDomain != "management" ||
		j.State != "succeeded" || j.Business != "success" || j.Dispatch != "not-started" || j.Cancellable ||
		j.Commit != "not-applicable" || j.Applied != "not-applicable" || j.Confirmation != "not-applicable" ||
		j.Handler != "none" || j.CancelRequested || j.Resource == nil ||
		j.Resource.Kind != "job" || j.Resource.ID != j.ID {
		return nil, invalidLifecycleEvidence()
	}
	expected := lifecycle.InspectionJobIdentity{
		Job: j.ID, Owner: j.Owner, Request: j.RequestID, Epoch: j.RequestEpoch,
		Correlation: j.Correlation, PlanSHA256: inspection.Plan.SHA256(),
	}
	if !inspection.Plan.ValidStageInputs() || lifecycle.ReconcileInspection(expected, &inspection.Result) != lifecycle.InspectionRecorded {
		return nil, invalidLifecycleEvidence()
	}
	var projection struct {
		Comparison *lifecycle.InspectionComparison `json:"comparison"`
	}
	if json.Unmarshal(inspection.Result.EvidenceJSON, &projection) != nil {
		return nil, invalidLifecycleEvidence()
	}
	origin, comparison := inspection.Plan.RecheckOf, projection.Comparison
	if j.Operation == lifecycle.RecheckOperation {
		if origin == nil || comparison == nil || !origin.Valid() || origin.JobID == j.ID ||
			comparison.OriginalJobID != origin.JobID || !comparison.Valid() {
			return nil, invalidLifecycleEvidence()
		}
	} else if origin != nil || comparison != nil {
		return nil, invalidLifecycleEvidence()
	}
	return inspection.Result.EvidenceJSON, nil
}
