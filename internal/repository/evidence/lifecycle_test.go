package evidence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/migrations"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func lifecycleFixtureJob(ctx context.Context, now time.Time, ownerID string) (context.Context, Job) {
	jobID, correlation, epoch := repository.NewID(), repository.NewID(), repository.NewID()
	ref := &apitypes.Ref{Kind: "job", ID: jobID}
	plan := lifecycle.InspectionPlan{
		Format: "ovs-webui.lifecycle-inspection.v1", PackageStatus: strings.Repeat("a", 64),
		StageInputs: &lifecycle.InspectionStageInputs{
			ArchiveSetSHA256: strings.Repeat("b", 64), TargetSchemaSHA256: strings.Repeat("c", 64),
			SourceRelease: "3.3.0-1ubuntu3.2", TargetRelease: "3.3.9-0ubuntu0.24.04.1",
			ManagementBackup: lifecycle.DurablePairIdentity{PairID: repository.NewID(), ManifestSHA256: strings.Repeat("d", 64)},
		},
	}
	raw := []byte(`{"state":"missing-prerequisites","reason":"required-evidence-failed"}`)
	request := Request{
		Principal: ownerID, Operation: lifecycle.InspectionOperation, Capability: "ovs.lifecycle.manage",
		ID: apitypes.RequestID(now), Epoch: epoch, Domain: "management", Correlation: correlation,
	}
	exact := WithRequest(ctx, request)
	inspection := &LifecycleInspection{
		Plan: plan,
		Result: lifecycle.RecordedInspection{
			Identity: lifecycle.InspectionJobIdentity{
				Job: jobID, Owner: ownerID, Request: request.ID, Epoch: epoch,
				Correlation: correlation, PlanSHA256: plan.SHA256(),
			},
			EvidenceJSON: raw, EvidenceSHA: fmt.Sprintf("%x", sha256.Sum256(raw)),
		},
	}
	return exact, Job{
		ID: jobID, Resource: ref, State: "succeeded", Business: "success", Commit: "not-applicable",
		Reason: "lifecycle-assessment-recorded", LifecycleInspection: inspection, Created: now,
	}
}

func TestLifecycleInspectionIsProjectedOnlyForTheAuthorizedJobDetail(t *testing.T) {
	db := database(t)
	owner := principal()
	owner.Capabilities = append(owner.Capabilities, "ovs.lifecycle.manage", "state.read", "inventory.read")
	now := time.Now().UTC()
	exact, job := lifecycleFixtureJob(t.Context(), now, owner.PrincipalID)
	jobID := job.ID
	plan, raw := job.LifecycleInspection.Plan, job.LifecycleInspection.Result.EvidenceJSON
	write(t, db, func(tx *sql.Tx) error {
		_, err := CreateJob(exact, tx, job)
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
	if err != nil || strings.Contains(string(wire), "lifecycle_inspection") || strings.Contains(string(wire), plan.PackageStatus) ||
		strings.Contains(string(wire), plan.StageInputs.ArchiveSetSHA256) {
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
	saved.LifecycleInspection.Plan.StageInputs.ArchiveSetSHA256 = strings.Repeat("e", 64)
	altered, _ := json.Marshal(saved)
	if _, err = db.Exec("UPDATE evidence_jobs SET document=? WHERE id=?", altered, jobID); err != nil {
		t.Fatal(err)
	}
	if _, err = Read(t.Context(), db, owner, "readJob", query, nil, nil, now); err == nil {
		t.Fatal("changed evidence was published")
	}
}

func TestLifecycleStageSurvivesOnlyCommittedProcess(t *testing.T) {
	for _, mode := range []string{"before-commit", "after-commit"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "manager-evidence.db")
			seed := openStageFixtureDB(t, path)
			for _, migration := range migrations.For(repository.Manager) {
				if _, err := seed.Exec(migration.SQL); err != nil {
					t.Fatal(err)
				}
			}
			if err := seed.Close(); err != nil {
				t.Fatal(err)
			}
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			bounded, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(bounded, executable, "-test.run=^TestLifecycleStageCrashChild$")
			cmd.Env = append(os.Environ(), "OVS_LIFECYCLE_STAGE_CRASH="+mode, "OVS_LIFECYCLE_STAGE_DB="+path)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 42 || bounded.Err() != nil {
				t.Fatalf("child did not reach its interruption point: %v %s", err, output)
			}
			db := openStageFixtureDB(t, path)
			defer db.Close()
			var jobs, events int
			if err := db.QueryRow("SELECT count(*) FROM evidence_jobs").Scan(&jobs); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT count(*) FROM evidence_records").Scan(&events); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "before-commit":
				if jobs != 0 || events != 0 {
					t.Fatalf("uncommitted stage was recovered: jobs=%d events=%d", jobs, events)
				}
			case "after-commit":
				if jobs != 1 || events != 1 {
					t.Fatalf("committed stage was lost or duplicated: jobs=%d events=%d", jobs, events)
				}
				var id string
				if err := db.QueryRow("SELECT id FROM evidence_jobs").Scan(&id); err != nil {
					t.Fatal(err)
				}
				job, err := LoadJob(t.Context(), db, id)
				if err != nil || job.LifecycleInspection == nil {
					t.Fatalf("missing durable inspection: %v", err)
				}
				assessment, err := job.lifecycleAssessment()
				inputs := job.LifecycleInspection.Plan.StageInputs
				if err != nil || !strings.Contains(string(assessment), "missing-prerequisites") ||
					inputs == nil || inputs.ArchiveSetSHA256 != strings.Repeat("b", 64) ||
					job.Dispatch != "not-started" || job.Handler != "none" {
					t.Fatalf("recorded stage was changed or became executable: %+v %v", job, err)
				}
			}
		})
	}
}

func TestLifecycleStageCrashChild(t *testing.T) {
	mode, path := os.Getenv("OVS_LIFECYCLE_STAGE_CRASH"), os.Getenv("OVS_LIFECYCLE_STAGE_DB")
	if !filepath.IsAbs(path) || filepath.Base(path) != "manager-evidence.db" || (mode != "before-commit" && mode != "after-commit") {
		return
	}
	db := openStageFixtureDB(t, path)
	exact, job := lifecycleFixtureJob(t.Context(), time.Now().UTC(), repository.NewID())
	tx, err := db.BeginTx(exact, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = CreateJob(exact, tx, job); err != nil {
		t.Fatal(err)
	}
	if mode == "after-commit" {
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	os.Exit(42)
}

func openStageFixtureDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	// The continued process uses the same isolated WAL and synchronizes writes.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA foreign_keys=ON"); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestLifecycleReceiptReopensTheOriginalSealedAssessment(t *testing.T) {
	db := database(t)
	owner := principal().PrincipalID
	exact, seed := lifecycleFixtureJob(t.Context(), time.Now().UTC(), owner)
	req := RequestFrom(exact)
	receipt := apitypes.Receipt{
		RequestID: req.ID, Domain: req.Domain, Epoch: req.Epoch, CorrelationID: req.Correlation,
		State: "completed", Effect: "linked-resource", Resource: seed.Resource, Job: seed.Resource,
	}
	accepted := apitypes.Accepted{
		RequestID: req.ID, Domain: req.Domain, Epoch: req.Epoch, CorrelationID: req.Correlation,
		Resource: seed.Resource, JobID: seed.ID,
	}
	wire, err := json.Marshal(accepted)
	if err != nil {
		t.Fatal(err)
	}
	result := apitypes.Result{Status: 202, Body: wire, Receipt: receipt, Replayed: true}
	check := func(got apitypes.Result, actor string) error {
		return ValidateLifecycleReplay(t.Context(), db, actor, req.ID, req.Epoch, got)
	}
	wantConflict := func(err error) {
		t.Helper()
		var invalid *apitypes.Problem
		if !errors.As(err, &invalid) || invalid.Code != "LIFECYCLE_PREFLIGHT_EVIDENCE_INVALID" {
			t.Fatalf("unavailable or changed durable evidence accepted: %v", err)
		}
	}
	wantConflict(check(result, owner))
	write(t, db, func(tx *sql.Tx) error {
		_, err := CreateJob(exact, tx, seed)
		return err
	})
	if err := check(result, owner); err != nil {
		t.Fatalf("same committed read-only receipt was refused: %v", err)
	}
	wantConflict(check(result, repository.NewID()))
	for _, test := range []struct {
		name string
		edit func(*apitypes.Result)
	}{
		{"wrong request", func(r *apitypes.Result) { r.Receipt.RequestID = apitypes.RequestID(time.Now().Add(-time.Hour)) }},
		{"wrong epoch", func(r *apitypes.Result) { r.Receipt.Epoch = repository.NewID() }},
		{"other correlation", func(r *apitypes.Result) { r.Receipt.CorrelationID = repository.NewID() }},
		{"other resource", func(r *apitypes.Result) { r.Receipt.Resource = &apitypes.Ref{Kind: "job", ID: repository.NewID()} }},
		{"dangling job", func(r *apitypes.Result) {
			r.Receipt.Job = &apitypes.Ref{Kind: "job", ID: repository.NewID()}
			r.Receipt.Resource = r.Receipt.Job
		}},
		{"not completed", func(r *apitypes.Result) { r.Receipt.State = "accepted" }},
		{"response lost its binding", func(r *apitypes.Result) { r.Body = []byte("{}") }},
		{"response contains unreviewed data", func(r *apitypes.Result) {
			r.Body = append(append([]byte{}, wire[:len(wire)-1]...), `,"extra":"unreviewed"}`...)
		}},
		{"wrong HTTP result", func(r *apitypes.Result) { r.Status = 200 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := result
			test.edit(&changed)
			wantConflict(check(changed, owner))
		})
	}
	saved, err := LoadJob(t.Context(), db, seed.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved.LifecycleInspection.Plan.StageInputs.ArchiveSetSHA256 = strings.Repeat("f", 64)
	corrupt, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE evidence_jobs SET document=? WHERE id=?", corrupt, seed.ID); err != nil {
		t.Fatal(err)
	}
	wantConflict(check(result, owner))
}
