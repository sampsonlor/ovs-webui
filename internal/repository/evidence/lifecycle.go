package evidence

import (
	"encoding/json"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

// LifecycleInspection carries private durable evidence for a terminal read-only
// Job. Its public projection contains only the authorized assessment.
type LifecycleInspection struct {
	Plan   lifecycle.InspectionPlan     `json:"plan"`
	Result lifecycle.RecordedInspection `json:"result"`
}

func (j Job) lifecycleAssessment() (json.RawMessage, error) {
	inspection := j.LifecycleInspection
	if inspection == nil {
		return nil, nil
	}
	if j.Operation != lifecycle.InspectionOperation || j.RequestDomain != "management" ||
		j.State != "succeeded" || j.Business != "success" || j.Dispatch != "not-started" || j.Cancellable ||
		j.Commit != "not-applicable" || j.Handler != "none" || j.Resource == nil ||
		j.Resource.Kind != "job" || j.Resource.ID != j.ID {
		return nil, apitypes.Fail(503, "LIFECYCLE_PREFLIGHT_EVIDENCE_INVALID")
	}
	expected := lifecycle.InspectionJobIdentity{
		Job: j.ID, Owner: j.Owner, Request: j.RequestID, Epoch: j.RequestEpoch,
		Correlation: j.Correlation, PlanSHA256: inspection.Plan.SHA256(),
	}
	if !inspection.Plan.ValidStageInputs() || lifecycle.ReconcileInspection(expected, &inspection.Result) != lifecycle.InspectionRecorded {
		return nil, apitypes.Fail(503, "LIFECYCLE_PREFLIGHT_EVIDENCE_INVALID")
	}
	return inspection.Result.EvidenceJSON, nil
}
