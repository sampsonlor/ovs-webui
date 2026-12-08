package lifecycle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
)

const (
	InspectionOperation = "preflightOVSLifecycle"
	RecheckOperation    = "recheckOVSLifecyclePreflight"
)

func InspectionJobOperation(op string) bool {
	return op == InspectionOperation || op == RecheckOperation
}

var errInspectionScopeUnproven = errors.New("reviewed inspection scope unproven")

// InspectionOrigin links a recheck to the exact plan loaded from its original Job.
type InspectionOrigin struct {
	JobID      string `json:"job_id"`
	PlanSHA256 string `json:"plan_sha256"`
}

func (o InspectionOrigin) Valid() bool {
	return generationID.MatchString(o.JobID) && digest(o.PlanSHA256)
}

// InspectionPlan binds the scope of one recorded read-only assessment. It is
// private Manager evidence, not a lifecycle command or an execution token.
type InspectionPlan struct {
	Format                                        string
	Platform                                      Platform
	Review, SourceManifest, TargetManifest        string
	Generation, Schema, Root                      string
	DatabaseProcess, SwitchProcess, PackageStatus string
	MonitorLossEpoch                              uint64
	StageInputs                                   *InspectionStageInputs `json:"stage_inputs,omitempty"`
	RecheckOf                                     *InspectionOrigin      `json:"recheck_of,omitempty"`
}

// PrepareInspectionPlan seals a current identity even if the assessment lacks
// recovery evidence. Producing the plan grants no new authority.
func PrepareInspectionPlan(now time.Time, review *ReviewedTransition, report PreflightReport) (InspectionPlan, error) {
	if review == nil {
		return InspectionPlan{}, errInspectionScopeUnproven
	}
	decl, intent := review.Binding()
	switch {
	case decl.Platform.Distribution != "ubuntu", decl.Platform.Release != "24.04",
		decl.Platform.Architecture != "amd64" && decl.Platform.Architecture != "arm64",
		decl.From.Source != SourceDEB, decl.To.Source != SourceDEB, intent.ExplicitMajor:
		return InspectionPlan{}, errInspectionScopeUnproven
	}
	if !validDeclaration(decl) || intent.TargetManifestSHA256 != decl.To.ManifestSHA256 ||
		report.Assessment.ReviewSHA256 != decl.ReviewSHA256 || report.Assessment.TargetVersion != decl.To.Version {
		return InspectionPlan{}, errInspectionScopeUnproven
	}

	live := report.monitor
	source := report.Observations.Installed
	installed := report.Observations.InstalledPackageState
	if report.OVSDBReason != "monitor-binding-current" || !validLiveOVSDB(now, live) ||
		live.GenerationID != intent.ExpectedGenerationID || live.SchemaSHA256 != decl.From.SchemaSHA256 ||
		source.Proof.at(now) != ProofVerified || source.Platform != decl.Platform || source.Build != decl.From ||
		installed.Proof.at(now) != ProofVerified || !digest(installed.Value) ||
		matchDaemon(now, report.Observations.Database, decl.From.Version, decl.From.DatabaseSHA256) != ProofVerified ||
		matchDaemon(now, report.Observations.Switch, decl.From.Version, decl.From.SwitchSHA256) != ProofVerified ||
		live.ProcessIdentity != report.native.Database.ProcessIdentity || !digest(report.native.Switch.ProcessIdentity) ||
		live.ProcessIdentity == report.native.Switch.ProcessIdentity {
		return InspectionPlan{}, errInspectionScopeUnproven
	}
	stage := reviewedStageInputs(now, decl, live, report)
	return InspectionPlan{
		Format: "ovs-webui.lifecycle-inspection.v1", Platform: decl.Platform,
		Review: decl.ReviewSHA256, SourceManifest: decl.From.ManifestSHA256, TargetManifest: decl.To.ManifestSHA256,
		Generation: live.GenerationID, Schema: live.SchemaSHA256, Root: live.RootUUID,
		DatabaseProcess: live.ProcessIdentity, SwitchProcess: report.native.Switch.ProcessIdentity,
		PackageStatus: installed.Value, MonitorLossEpoch: live.MonitorLossEpoch, StageInputs: stage,
	}, nil
}

func (p InspectionPlan) SHA256() string {
	// The optional private material set is omitted for existing plan records.
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// InspectionJobIdentity is the same immutable Manager binding from the
// authorized receipt, Job and saved assessment.
type InspectionJobIdentity struct {
	Job, Owner, Request, Epoch, Correlation, PlanSHA256 string
}

type RecordedInspection struct {
	Identity     InspectionJobIdentity
	EvidenceJSON []byte
	EvidenceSHA  string
}

type InspectionDisposition string

const (
	InspectionRecorded    InspectionDisposition = "assessment-recorded"
	InspectionUnavailable InspectionDisposition = "assessment-result-unavailable"
	InspectionConflict    InspectionDisposition = "assessment-record-conflict"
)

// ReconcileInspection compares durable local read-only records without
// re-observing the current host. It does not enqueue or reissue anything.
func ReconcileInspection(expected InspectionJobIdentity, recorded *RecordedInspection) InspectionDisposition {
	_, requestValid := apitypes.RequestTime(expected.Request)
	if !requestValid || !generationID.MatchString(expected.Job) || !generationID.MatchString(expected.Owner) ||
		!generationID.MatchString(expected.Epoch) || !generationID.MatchString(expected.Correlation) ||
		!digest(expected.PlanSHA256) {
		return InspectionConflict
	}
	if recorded == nil {
		return InspectionUnavailable
	}
	body := bytes.TrimSpace(recorded.EvidenceJSON)
	if recorded.Identity != expected || len(recorded.EvidenceJSON) > 16<<10 ||
		len(body) == 0 || body[0] != '{' || !json.Valid(body) {
		return InspectionConflict
	}
	sum := sha256.Sum256(recorded.EvidenceJSON)
	if recorded.EvidenceSHA != hex.EncodeToString(sum[:]) {
		return InspectionConflict
	}
	return InspectionRecorded
}
