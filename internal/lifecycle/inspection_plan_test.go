package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func settledInspectionFixture(t *testing.T) (*ReviewedTransition, PreflightReport) {
	t.Helper()
	decl, _, _ := reviewedFixture()
	observer, intent, _, _, _ := preflightObserverFixture(t)
	observer.WithInstalledPackageObserver(func(context.Context, Platform, Build) BoundObservation {
		return BoundObservation{Proof: Proof{State: ProofVerified, ObservedAt: reviewedAt}, Value: episodeDigest(82)}
	})
	review := &ReviewedTransition{policy: observer.policy, intent: intent, plan: decl}
	return review, observer.Check(t.Context(), intent)
}

func TestPrepareInspectionPlanBindsReadOnlyEvidence(t *testing.T) {
	review, observed := settledInspectionFixture(t)
	now := reviewedAt.Add(time.Second)
	plan, err := PrepareInspectionPlan(now, review, observed)
	if err != nil || !digest(plan.SHA256()) || plan.PackageStatus != episodeDigest(82) ||
		plan.Generation != fixtureGeneration || plan.Root != lifecycleRoot ||
		observed.Assessment.Rollback != RollbackUnknown || observed.Assessment.State == EvidenceCurrent {
		t.Fatalf("the scoped dry-run was not sealed separately from unfinished recovery: %+v %v", plan, err)
	}
	same, err := PrepareInspectionPlan(now.Add(time.Second), review, observed)
	if err != nil || same.SHA256() != plan.SHA256() {
		t.Fatal("the same pinned observation was not deterministic")
	}
	for _, test := range []struct {
		name   string
		change func(*PreflightReport)
	}{
		{"suspect installed package", func(r *PreflightReport) { r.Observations.InstalledPackageState.State = ProofUnknown }},
		{"different source", func(r *PreflightReport) { r.Observations.Installed.Build.PackageRelease = "3.3.9-edited" }},
		{"mismatched review", func(r *PreflightReport) { r.Assessment.ReviewSHA256 = episodeDigest(83) }},
		{"stale package observation", func(r *PreflightReport) {
			r.Observations.InstalledPackageState.ObservedAt = now.Add(-2 * ObservationTTL)
		}},
		{"same daemon for both roles", func(r *PreflightReport) { r.native.Switch.ProcessIdentity = r.native.Database.ProcessIdentity }},
		{"missing root", func(r *PreflightReport) { r.monitor.RootUUID = "" }},
		{"schema changed", func(r *PreflightReport) { r.monitor.SchemaSHA256 = episodeDigest(84) }},
		{"generation changed", func(r *PreflightReport) { r.monitor.GenerationID = otherGeneration }},
		{"database no longer identified", func(r *PreflightReport) { r.monitor.ProcessIdentity = episodeDigest(85) }},
		{"monitor lost", func(r *PreflightReport) { r.OVSDBReason = "monitor-binding-unavailable" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			after := observed
			test.change(&after)
			if _, err := PrepareInspectionPlan(now, review, after); err == nil {
				t.Fatal("an incomplete scope was pinned as eligible")
			}
		})
	}
	for _, change := range []func(*PreflightReport){
		func(r *PreflightReport) { r.monitor.RootUUID = otherGeneration },
		func(r *PreflightReport) { r.monitor.MonitorLossEpoch++ },
		func(r *PreflightReport) { r.Observations.InstalledPackageState.Value = episodeDigest(86) },
		func(r *PreflightReport) { r.native.Switch.ProcessIdentity = episodeDigest(87) },
	} {
		after := observed
		change(&after)
		next, err := PrepareInspectionPlan(now, review, after)
		if err != nil || next.SHA256() == plan.SHA256() {
			t.Fatal("changed scope could still bind the earlier plan")
		}
	}
}

func TestReconcileInspectionRetainsOnlyTheOriginalDurableResult(t *testing.T) {
	record := InspectionJobIdentity{
		Job: fixtureGeneration, Owner: otherGeneration, Request: "019cbcd7-fe00-7000-8000-000000000001",
		Epoch: fixturePair, Correlation: lifecycleRoot, PlanSHA256: episodeDigest(91),
	}
	body := []byte(`{"state":"missing-prerequisites"}`)
	result := RecordedInspection{Identity: record, EvidenceJSON: body, EvidenceSHA: fmt.Sprintf("%x", sha256.Sum256(body))}
	if got := ReconcileInspection(record, &result); got != InspectionRecorded {
		t.Fatalf("completed original inspected scope was not preserved: %s", got)
	}
	if got := ReconcileInspection(record, nil); got != InspectionUnavailable {
		t.Fatalf("pending receipt was treated as a result: %s", got)
	}
	for _, test := range []struct {
		name   string
		change func(*RecordedInspection)
	}{
		{"owner mismatch", func(r *RecordedInspection) { r.Identity.Owner = fixtureGeneration }},
		{"epoch changed", func(r *RecordedInspection) { r.Identity.Epoch = otherGeneration }},
		{"request changed", func(r *RecordedInspection) { r.Identity.Request = "019cbcd7-fe00-7000-8000-000000000002" }},
		{"correlation changed", func(r *RecordedInspection) { r.Identity.Correlation = fixturePair }},
		{"plan changed", func(r *RecordedInspection) { r.Identity.PlanSHA256 = episodeDigest(92) }},
		{"proof replaced", func(r *RecordedInspection) { r.EvidenceJSON = []byte(`{"state":"evidence-current"}`) }},
		{"oversized proof", func(r *RecordedInspection) {
			r.EvidenceJSON = []byte(`{"state":"` + strings.Repeat("a", 16<<10) + `"}`)
			r.EvidenceSHA = fmt.Sprintf("%x", sha256.Sum256(r.EvidenceJSON))
		}},
		{"non-object proof", func(r *RecordedInspection) {
			r.EvidenceJSON = []byte(`"success"`)
			r.EvidenceSHA = fmt.Sprintf("%x", sha256.Sum256(r.EvidenceJSON))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			other := result
			test.change(&other)
			if got := ReconcileInspection(record, &other); got != InspectionConflict {
				t.Fatalf("untrusted result escaped the read-only recovery hold: %s", got)
			}
		})
	}
}

func TestInspectionPlanRetainsOnlyCurrentReviewedStageInputs(t *testing.T) {
	review, observed := settledInspectionFixture(t)
	now := reviewedAt.Add(time.Second)
	legacy, err := PrepareInspectionPlan(now, review, observed)
	if err != nil || legacy.StageInputs != nil {
		t.Fatalf("unstaged assessment was unavailable: %+v %v", legacy, err)
	}
	legacyJSON, err := json.Marshal(legacy)
	if err != nil || strings.Contains(string(legacyJSON), "stage_inputs") {
		t.Fatal("new field changed the serialization of plans without materials")
	}
	observed.Observations.TargetArtifacts = BoundObservation{
		Proof: Proof{State: ProofVerified, ObservedAt: reviewedAt}, Value: review.plan.To.ManifestSHA256,
	}
	observed.Observations.TransitionArchives = observed.Observations.TargetArtifacts
	observed.DurablePair = DurablePairIdentity{PairID: fixturePair, ManifestSHA256: episodeDigest(88)}
	observed.Observations.ManagementBackup = ManagementBackupObservation{
		Proof: Proof{State: ProofVerified, ObservedAt: reviewedAt}, PairID: fixturePair, GenerationID: observed.monitor.GenerationID,
	}
	observed.transitionArchiveSetSHA256 = episodeDigest(89)
	plan, err := PrepareInspectionPlan(now, review, observed)
	if err != nil || plan.StageInputs == nil || !plan.ValidStageInputs() || plan.SHA256() == legacy.SHA256() ||
		plan.StageInputs.ManagementBackup != observed.DurablePair ||
		plan.StageInputs.ArchiveSetSHA256 != observed.transitionArchiveSetSHA256 ||
		plan.StageInputs.TargetSchemaSHA256 != review.plan.To.SchemaSHA256 ||
		plan.StageInputs.SourceRelease != review.plan.From.PackageRelease ||
		plan.StageInputs.TargetRelease != review.plan.To.PackageRelease ||
		observed.Assessment.Rollback != RollbackUnknown {
		t.Fatalf("exact material identities were not staged separately from recovery: %+v %v", plan, err)
	}
	for _, test := range []struct {
		name   string
		change func(*PreflightReport)
	}{
		{"different archive target", func(r *PreflightReport) { r.Observations.TransitionArchives.Value = episodeDigest(9) }},
		{"old archive observation", func(r *PreflightReport) { r.Observations.TransitionArchives.ObservedAt = now.Add(-2 * ObservationTTL) }},
		{"unbound archive digest", func(r *PreflightReport) { r.transitionArchiveSetSHA256 = "" }},
		{"changed backup pair", func(r *PreflightReport) { r.DurablePair.PairID = otherGeneration }},
		{"missing paired backup", func(r *PreflightReport) { r.Observations.ManagementBackup.State = ProofUnknown }},
		{"different backup generation", func(r *PreflightReport) { r.Observations.ManagementBackup.GenerationID = otherGeneration }},
		{"unverified target schema", func(r *PreflightReport) { r.Observations.TargetArtifacts.State = ProofUnknown }},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := observed
			test.change(&changed)
			result, err := PrepareInspectionPlan(now, review, changed)
			if err != nil || result.StageInputs != nil || result.SHA256() != legacy.SHA256() {
				t.Fatal("an incomplete material set escaped the staging gate")
			}
		})
	}
}

func TestCompareInspectionsRequiresExactSampleAndCompleteStagedInputs(t *testing.T) {
	review, report := settledInspectionFixture(t)
	now := reviewedAt
	plan, err := PrepareInspectionPlan(now, review, report)
	if err != nil {
		t.Fatal(err)
	}
	plan.StageInputs = &InspectionStageInputs{
		ArchiveSetSHA256: strings.Repeat("a", 64), TargetSchemaSHA256: strings.Repeat("b", 64),
		ManagementBackup: DurablePairIdentity{PairID: fixtureGeneration, ManifestSHA256: strings.Repeat("c", 64)},
		SourceRelease:    "3.3.0-1ubuntu3.2", TargetRelease: "3.3.9-0ubuntu0.24.04.1",
	}
	for _, tc := range []struct {
		name, state string
		change      func(*InspectionPlan)
	}{
		{"independent observation", "unchanged", func(*InspectionPlan) {}},
		{"missing materials", "unproven", func(p *InspectionPlan) { p.StageInputs = nil }},
		{"changed packages", "changed", func(p *InspectionPlan) { p.PackageStatus = strings.Repeat("e", 64) }},
		{"changed generation", "changed", func(p *InspectionPlan) { p.Generation = otherGeneration }},
		{"changed OVSDB root", "changed", func(p *InspectionPlan) { p.Root = otherGeneration }},
		{"lost monitor continuity", "changed", func(p *InspectionPlan) { p.MonitorLossEpoch++ }},
		{"changed archive", "changed", func(p *InspectionPlan) { p.StageInputs.ArchiveSetSHA256 = strings.Repeat("d", 64) }},
		{"changed backup", "changed", func(p *InspectionPlan) { p.StageInputs.ManagementBackup.ManifestSHA256 = strings.Repeat("e", 64) }},
		{"incomplete backup", "unproven", func(p *InspectionPlan) { p.StageInputs.ManagementBackup.ManifestSHA256 = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := plan
			separateMaterials := *plan.StageInputs
			next.StageInputs = &separateMaterials
			tc.change(&next)
			got := CompareInspections(fixtureGeneration, plan, next)
			if got.State != tc.state || got.OriginalJobID != fixtureGeneration || !got.Valid() {
				t.Fatalf("unexpected comparison: %+v", got)
			}
		})
	}
}

func TestReviewedPackagePlanFollowsCurrentDpkgAndArchivesAndSealsOnlyCompleteMaterials(t *testing.T) {
	review, report := settledInspectionFixture(t)
	now := reviewedAt
	decl, _ := review.Binding()
	proof := Proof{State: ProofVerified, ObservedAt: now}
	report.transitionArchiveSetSHA256 = strings.Repeat("a", 64)
	report.Observations.TransitionArchives = BoundObservation{Proof: proof, Value: decl.To.ManifestSHA256}
	report.Observations.TargetArtifacts = report.Observations.TransitionArchives
	report.Observations.ManagementBackup = ManagementBackupObservation{Proof: proof, PairID: otherGeneration, GenerationID: report.monitor.GenerationID}
	report.DurablePair = DurablePairIdentity{PairID: otherGeneration, ManifestSHA256: strings.Repeat("b", 64)}
	report.resolverPlan = ResolverPlanObservation{
		Configured: true, PlanSHA256: strings.Repeat("c", 64), ReviewSHA256: decl.ReviewSHA256,
		ArchiveSetSHA256: report.transitionArchiveSetSHA256, DpkgStatusSHA256: report.Observations.InstalledPackageState.Value,
	}
	status := reviewedPreflightStatus(review, report).ReviewedPackagePlan
	before, err := PrepareInspectionPlan(now, review, report)
	if err != nil || before.StageInputs == nil || before.StageInputs.ResolverPlanSHA256 != report.resolverPlan.PlanSHA256 ||
		status == nil || status.State != ProofVerified {
		t.Fatal("fresh reviewed package plan did not bind to the staged materials", err)
	}
	for _, tc := range []struct {
		state  ProofState
		change func(*PreflightReport)
	}{
		{ProofContradicted, func(r *PreflightReport) { r.Observations.InstalledPackageState.Value = strings.Repeat("d", 64) }},
		{ProofContradicted, func(r *PreflightReport) { r.transitionArchiveSetSHA256 = strings.Repeat("e", 64) }},
		{ProofContradicted, func(r *PreflightReport) { r.resolverPlan.ReviewSHA256 = strings.Repeat("f", 64) }},
		{ProofUnknown, func(r *PreflightReport) { r.resolverPlan.PlanSHA256 = "" }},
		{ProofUnknown, func(r *PreflightReport) { r.Observations.TransitionArchives.State = ProofUnknown }},
	} {
		mismatch := report
		tc.change(&mismatch)
		status, seal := reviewedPackagePlan(now, decl, mismatch)
		if seal != "" || status == nil || status.State != tc.state {
			t.Fatal("changed plan input retained a verified observation", status)
		}
	}
	report.resolverPlan.PlanSHA256 = strings.Repeat("e", 64)
	after, err := PrepareInspectionPlan(now, review, report)
	if err != nil || CompareInspections(otherGeneration, before, after).Reason != "stage-materials-changed" {
		t.Fatal("recorded recheck did not detect changed reviewed plan", err)
	}
}
