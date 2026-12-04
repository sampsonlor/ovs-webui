package evidence

import (
	"bytes"
	"context"
	"encoding/json"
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
	if receipt.RequestID != requestID || receipt.Domain != "management" || receipt.Epoch != epoch ||
		receipt.State != "completed" || receipt.Effect != "linked-resource" ||
		receipt.Job == nil || receipt.Job.Kind != "job" || !apitypes.ManagementID(receipt.Job.ID) ||
		receipt.Resource == nil || *receipt.Resource != *receipt.Job {
		return invalidLifecycleEvidence()
	}
	job, err := LoadJob(ctx, q, receipt.Job.ID)
	if err != nil {
		return invalidLifecycleEvidence()
	}
	if job.ID != receipt.Job.ID || job.Owner != owner || job.RequestID != requestID ||
		job.RequestEpoch != epoch || job.Correlation != receipt.CorrelationID ||
		job.Capability != "ovs.lifecycle.manage" || job.LifecycleInspection == nil {
		return invalidLifecycleEvidence()
	}
	_, err = job.lifecycleAssessment()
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
	if j.Operation != lifecycle.InspectionOperation || j.RequestDomain != "management" ||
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
	return inspection.Result.EvidenceJSON, nil
}
