package lifecycle

import "time"

// InspectionComparison compares two point-in-time observations. It says
// nothing about continuity between samples or authority to dispatch an upgrade.
type InspectionComparison struct {
	OriginalJobID string `json:"original_job_id"`
	State         string `json:"state"`
	Reason        string `json:"reason"`
}

func (c InspectionComparison) Valid() bool {
	switch c.State {
	case "unchanged":
		return c.Reason == "recorded-inputs-match"
	case "changed":
		return c.Reason == "inspection-scope-changed" || c.Reason == "stage-materials-changed"
	case "unproven":
		return c.Reason == "staged-inputs-unproven"
	default:
		return false
	}
}

func CompareInspections(originalJobID string, original, current InspectionPlan) *InspectionComparison {
	comparison := &InspectionComparison{
		OriginalJobID: originalJobID, State: "unproven", Reason: "staged-inputs-unproven",
	}
	if !original.ValidStageInputs() || !current.ValidStageInputs() {
		return comparison
	}
	oldMaterials, newMaterials := original.StageInputs, current.StageInputs
	original.StageInputs, current.StageInputs = nil, nil
	switch {
	case original != current:
		comparison.State, comparison.Reason = "changed", "inspection-scope-changed"
	case oldMaterials == nil || newMaterials == nil:
	case *oldMaterials != *newMaterials:
		comparison.State, comparison.Reason = "changed", "stage-materials-changed"
	default:
		comparison.State, comparison.Reason = "unchanged", "recorded-inputs-match"
	}
	return comparison
}

// InspectionStageInputs identifies verified inputs for later upgrade planning.
// It records a point-in-time observation. A queued or restarted upgrade must
// establish its own authority, native transition and recovery evidence.
type InspectionStageInputs struct {
	ArchiveSetSHA256   string
	ManagementBackup   DurablePairIdentity
	SourceRelease      string
	TargetRelease      string
	TargetSchemaSHA256 string
	ResolverPlanSHA256 string `json:"resolver_plan_sha256,omitempty"`
}

func reviewedStageInputs(now time.Time, decl Declaration, live OVSDBObservation, report PreflightReport) *InspectionStageInputs {
	seen := report.Observations
	if matchDigest(now, seen.TransitionArchives, decl.To.ManifestSHA256) != ProofVerified ||
		matchDigest(now, seen.TargetArtifacts, decl.To.ManifestSHA256) != ProofVerified ||
		matchManagementBackup(now, seen.ManagementBackup, live.GenerationID) != ProofVerified ||
		seen.ManagementBackup.PairID != report.DurablePair.PairID {
		return nil
	}

	_, planDigest := reviewedPackagePlan(now, decl, report)
	inputs := &InspectionStageInputs{
		ResolverPlanSHA256: planDigest,
		ArchiveSetSHA256:   report.transitionArchiveSetSHA256, ManagementBackup: report.DurablePair,
		SourceRelease: decl.From.PackageRelease, TargetRelease: decl.To.PackageRelease,
		TargetSchemaSHA256: decl.To.SchemaSHA256,
	}
	if !inputs.valid() {
		return nil
	}
	return inputs
}

func (s *InspectionStageInputs) valid() bool {
	return digest(s.ArchiveSetSHA256) && generationID.MatchString(s.ManagementBackup.PairID) &&
		digest(s.ManagementBackup.ManifestSHA256) && digest(s.TargetSchemaSHA256) &&
		packageRelease.MatchString(s.SourceRelease) && packageRelease.MatchString(s.TargetRelease) &&
		s.SourceRelease != s.TargetRelease && (s.ResolverPlanSHA256 == "" || digest(s.ResolverPlanSHA256))
}

// ValidStageInputs accepts old records and rejects an incomplete material set.
func (p InspectionPlan) ValidStageInputs() bool {
	return p.StageInputs == nil || p.StageInputs.valid()
}
