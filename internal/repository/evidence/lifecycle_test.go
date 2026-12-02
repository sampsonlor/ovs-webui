package evidence

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestLifecycleInspectionIsProjectedOnlyForTheAuthorizedJobDetail(t *testing.T) {
	db := database(t)
	owner := principal()
	owner.Capabilities = append(owner.Capabilities, "ovs.lifecycle.manage", "state.read", "inventory.read")
	now := time.Now().UTC()
	jobID, correlation, epoch := repository.NewID(), repository.NewID(), repository.NewID()
	ref := &apitypes.Ref{Kind: "job", ID: jobID}
	plan := lifecycle.InspectionPlan{Format: "ovs-webui.lifecycle-inspection.v1", PackageStatus: strings.Repeat("a", 64)}
	raw := []byte(`{"state":"missing-prerequisites","reason":"required-evidence-failed"}`)
	request := Request{
		Principal: owner.PrincipalID, Operation: lifecycle.InspectionOperation, Capability: "ovs.lifecycle.manage",
		ID: apitypes.RequestID(now), Epoch: epoch, Domain: "management", Correlation: correlation,
	}
	exact := WithRequest(t.Context(), request)
	inspection := &LifecycleInspection{
		Plan: plan,
		Result: lifecycle.RecordedInspection{
			Identity: lifecycle.InspectionJobIdentity{
				Job: jobID, Owner: owner.PrincipalID, Request: request.ID, Epoch: epoch,
				Correlation: correlation, PlanSHA256: plan.SHA256(),
			},
			EvidenceJSON: raw, EvidenceSHA: fmt.Sprintf("%x", sha256.Sum256(raw)),
		},
	}
	write(t, db, func(tx *sql.Tx) error {
		_, err := CreateJob(exact, tx, Job{
			ID: jobID, Resource: ref, State: "succeeded", Business: "success", Commit: "not-applicable",
			Reason: "lifecycle-assessment-recorded", LifecycleInspection: inspection, Created: now,
		})
		return err
	})
	query := map[string]string{"job_id": jobID}
	got, err := Read(t.Context(), db, owner, "readJob", query, nil, nil, now)
	view, ok := got.(map[string]any)
	if err != nil || !ok || view["allowed_actions"] == nil || view["dispatch_state"] != "not-started" {
		t.Fatalf("missing terminal job projection: %v %v", got, err)
	}
	if assessment, ok := view["lifecycle_preflight"].(json.RawMessage); !ok || string(assessment) != string(raw) {
		t.Fatal("authorized job detail did not include the original report")
	}
	wire, err := json.Marshal(view)
	if err != nil || strings.Contains(string(wire), "lifecycle_inspection") || strings.Contains(string(wire), plan.PackageStatus) {
		t.Fatal("private plan reached the wire")
	}
	list, err := Read(t.Context(), db, owner, "listJobs", nil, url.Values{}, make([]byte, 32), now)
	wire, _ = json.Marshal(list)
	if err != nil || strings.Contains(string(wire), "lifecycle_preflight") || strings.Contains(string(wire), "lifecycle_inspection") {
		t.Fatalf("the list projected a private assessment: %s %v", wire, err)
	}

	narrowed := owner
	narrowed.Capabilities = []string{"jobs.read", "ovs.lifecycle.manage", "state.read"}
	got, err = Read(t.Context(), db, narrowed, "readJob", query, nil, nil, now)
	view, ok = got.(map[string]any)
	if err != nil || !ok || view["lifecycle_preflight"] != nil {
		t.Fatal("withheld inventory permission did not hide the assessment")
	}
	other := owner
	other.PrincipalID = repository.NewID()
	if _, err = Read(t.Context(), db, other, "readJob", query, nil, nil, now); err == nil {
		t.Fatal("a different principal read the original job")
	}

	saved, err := LoadJob(t.Context(), db, jobID)
	if err != nil {
		t.Fatal(err)
	}
	saved.LifecycleInspection.Result.EvidenceSHA = strings.Repeat("b", 64)
	altered, _ := json.Marshal(saved)
	if _, err = db.Exec("UPDATE evidence_jobs SET document=? WHERE id=?", altered, jobID); err != nil {
		t.Fatal(err)
	}
	if _, err = Read(t.Context(), db, owner, "readJob", query, nil, nil, now); err == nil {
		t.Fatal("changed evidence was published")
	}
}
