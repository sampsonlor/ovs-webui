package lifecycle

import "time"

// InspectionStageInputs identifies verified inputs for later upgrade planning.
// It records a point-in-time observation. A queued or restarted upgrade must
// establish its own authority, native transition and recovery evidence.
type InspectionStageInputs struct {
	ArchiveSetSHA256   string
	ManagementBackup   DurablePairIdentity
	SourceRelease      string
	TargetRelease      string
	TargetSchemaSHA256 string
}

func reviewedStageInputs(now time.Time, decl Declaration, live OVSDBObservation, report PreflightReport) *InspectionStageInputs {
	seen := report.Observations
	if matchDigest(now, seen.TransitionArchives, decl.To.ManifestSHA256) != ProofVerified ||
		matchDigest(now, seen.TargetArtifacts, decl.To.ManifestSHA256) != ProofVerified ||
		matchManagementBackup(now, seen.ManagementBackup, live.GenerationID) != ProofVerified ||
		seen.ManagementBackup.PairID != report.DurablePair.PairID {
		return nil
	}

	inputs := &InspectionStageInputs{
		ArchiveSetSHA256: report.transitionArchiveSetSHA256, ManagementBackup: report.DurablePair,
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
		s.SourceRelease != s.TargetRelease
}

// ValidStageInputs accepts old records and rejects an incomplete material set.
func (p InspectionPlan) ValidStageInputs() bool {
	return p.StageInputs == nil || p.StageInputs.valid()
}
