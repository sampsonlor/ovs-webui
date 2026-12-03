package lifecycle

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

var reviewedAt = time.Date(2026, 10, 20, 10, 4, 2, 0, time.UTC)

const (
	fixtureGeneration = "00000000-0000-4000-8000-000000000001"
	fixturePair       = "00000000-0000-4000-8000-000000000002"
	otherGeneration   = "00000000-0000-4000-8000-000000000003"
)

func episodeDigest(n int) string { return fmt.Sprintf("%064x", n) }

func reviewedFixture() (Declaration, Intent, Observations) {
	platform := Platform{Distribution: "ubuntu", Release: "24.04", Architecture: "arm64"}
	// These deliberately synthetic versions qualify no shipping provider.
	before := Build{Version: "91.2.3", PackageRelease: "1:91.2.3-1",
		Source: SourceDEB, ManifestSHA256: episodeDigest(1), SchemaSHA256: episodeDigest(2),
		DatabaseSHA256: episodeDigest(3), SwitchSHA256: episodeDigest(4)}
	after := Build{Version: "91.2.4", PackageRelease: "1:91.2.4-1",
		Source: SourceDEB, ManifestSHA256: episodeDigest(5), SchemaSHA256: episodeDigest(6),
		DatabaseSHA256: episodeDigest(7), SwitchSHA256: episodeDigest(8)}
	row := Declaration{Platform: platform, From: before, To: after, ReviewSHA256: episodeDigest(9),
		Rollback: RollbackDeclaration{Packages: RollbackSupported, NativeConfiguration: RollbackSupported, ManagementPath: RollbackSupported}}
	intent := Intent{TargetManifestSHA256: after.ManifestSHA256, ExpectedGenerationID: fixtureGeneration}
	proof := Proof{State: ProofVerified, ObservedAt: reviewedAt}
	observed := Observations{
		Installed:           PackageObservation{Proof: proof, Platform: platform, Build: before},
		Database:            DaemonObservation{Proof: proof, Version: before.Version, ExecutableSHA256: before.DatabaseSHA256},
		Switch:              DaemonObservation{Proof: proof, Version: before.Version, ExecutableSHA256: before.SwitchSHA256},
		Schema:              BoundObservation{Proof: proof, Value: before.SchemaSHA256},
		Generation:          BoundObservation{Proof: proof, Value: fixtureGeneration},
		TargetArtifacts:     BoundObservation{Proof: proof, Value: after.ManifestSHA256},
		LiveManagementPath:  BoundObservation{Proof: proof, Value: fixtureGeneration},
		ManagementBackup:    ManagementBackupObservation{Proof: proof, PairID: fixturePair, GenerationID: fixtureGeneration},
		PreviousPackages:    BoundObservation{Proof: proof, Value: before.ManifestSHA256},
		RecoverablePath:     BoundObservation{Proof: proof, Value: fixtureGeneration},
		NativeConfiguration: NativeRecoveryObservation{Proof: proof, GenerationID: fixtureGeneration, SchemaSHA256: before.SchemaSHA256},
	}
	return row, intent, observed
}

func TestEvaluateOnlyQualifiesExactReviewedBuilds(t *testing.T) {
	row, intent, observed := reviewedFixture()
	input := []Declaration{row}
	policy, err := NewPolicy(input)
	if err != nil {
		t.Fatal(err)
	}
	input[0] = Declaration{}
	assessment := policy.Evaluate(reviewedAt, intent, observed)
	if assessment.State != EvidenceCurrent || assessment.Source != SourceDEB || assessment.ProviderRollback != RollbackSupported ||
		assessment.Rollback != RollbackSupported || assessment.InstalledVersion != row.From.Version ||
		assessment.TargetVersion != row.To.Version || assessment.ReviewSHA256 != row.ReviewSHA256 || len(assessment.Checks) != 10 {
		t.Fatalf("qualified result = %+v", assessment)
	}
	for _, check := range assessment.Checks {
		if check.State != ProofVerified {
			t.Fatalf("qualified result contains unproven check: %+v", check)
		}
	}
	empty, err := NewPolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	assessment = empty.Evaluate(reviewedAt, intent, observed)
	if assessment.State != Unknown || assessment.Reason != "transition-not-reviewed" ||
		assessment.Rollback != RollbackUnknown || assessment.TargetVersion != "" {
		t.Fatalf("empty policy inferred support: %+v", assessment)
	}
	observed.Installed.Platform.Architecture = "amd64"
	if assessment := policy.Evaluate(reviewedAt, intent, observed); assessment.State != Unknown || assessment.Reason != "transition-not-reviewed" {
		t.Fatalf("different reviewed platform became eligible: %+v", assessment)
	}
}

func TestEvidenceRemainsIndependentAndPreservesUnknown(t *testing.T) {
	tests := []struct {
		name, check string
		change      func(*Observations)
		state       State
		proof       ProofState
	}{
		{"wrong runtime binary", "ovs-vswitchd", func(o *Observations) { o.Switch.ExecutableSHA256 = episodeDigest(32) }, Missing, ProofContradicted},
		{"correct schema still needs ovsdb daemon", "ovsdb-server", func(o *Observations) { o.Database = DaemonObservation{} }, Unknown, ProofUnknown},
		{"freshness boundary", "ovsdb-server", func(o *Observations) { o.Database.ObservedAt = reviewedAt.Add(-ObservationTTL) }, EvidenceCurrent, ProofVerified},
		{"stale", "ovsdb-server", func(o *Observations) { o.Database.ObservedAt = reviewedAt.Add(-ObservationTTL - time.Nanosecond) }, Unknown, ProofUnknown},
		{"future", "native-schema", func(o *Observations) { o.Schema.ObservedAt = reviewedAt.Add(time.Nanosecond) }, Unknown, ProofUnknown},
		{"schema change", "native-schema", func(o *Observations) { o.Schema.Value = episodeDigest(34) }, Missing, ProofContradicted},
		{"generation change", "instance-generation", func(o *Observations) { o.Generation.Value = otherGeneration }, Missing, ProofContradicted},
		{"target artifacts swapped", "target-artifacts", func(o *Observations) { o.TargetArtifacts.Value = episodeDigest(35) }, Missing, ProofContradicted},
		{"TCP path down", "live-management-path", func(o *Observations) { o.LiveManagementPath.State = ProofMissing }, Missing, ProofMissing},
		{"pair provenance missing", "management-backup-pair", func(o *Observations) { o.ManagementBackup.PairID = "" }, Unknown, ProofUnknown},
		{"pair from previous generation", "management-backup-pair", func(o *Observations) { o.ManagementBackup.GenerationID = otherGeneration }, Missing, ProofContradicted},
		{"package revert artifacts are unproved", "package-recovery", func(o *Observations) { o.PreviousPackages.State = ProofUnknown }, Unknown, ProofUnknown},
		{"management backup alone is insufficient", "native-configuration-recovery", func(o *Observations) { o.NativeConfiguration = NativeRecoveryObservation{} }, Unknown, ProofUnknown},
		{"recovery path differs", "management-path-recovery", func(o *Observations) { o.RecoverablePath.Value = otherGeneration }, Missing, ProofContradicted},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			row, intent, observed := reviewedFixture()
			tc.change(&observed)
			assessment := mustReview(t, row).Evaluate(reviewedAt, intent, observed)
			if actual := checkState(assessment, tc.check); assessment.State != tc.state ||
				actual != tc.proof || assessment.ProviderRollback != RollbackSupported {
				t.Fatalf("%s expected %s/%s, got %s/%s: %+v", tc.check, tc.state, tc.proof, assessment.State, actual, assessment)
			}
		})
	}
}

func TestReviewedTransitionArchivesAreAdvisoryAndTargetBound(t *testing.T) {
	row, intent, observed := reviewedFixture()
	policy := mustReview(t, row)
	observed.TransitionArchives = observed.TargetArtifacts
	observed.PreviousPackages = BoundObservation{}
	check := func(want ProofState) {
		t.Helper()
		report := policy.Evaluate(reviewedAt, intent, observed)
		if report.State != Unknown || report.Rollback != RollbackUnknown ||
			checkState(report, "transition-package-archives") != want ||
			checkState(report, "target-artifacts") != ProofVerified {
			t.Fatalf("archive evidence changed target or recovery semantics: %+v", report)
		}
	}
	check(ProofVerified)
	observed.TransitionArchives.Value = episodeDigest(17)
	check(ProofContradicted)
	observed.TransitionArchives = BoundObservation{Proof: Proof{State: ProofUnknown}}
	check(ProofUnknown)
}

func TestProviderRollbackIsDistinctFromCurrentRecoveryEvidence(t *testing.T) {
	row, intent, observed := reviewedFixture()
	row.Rollback.ManagementPath = RollbackUnsupported
	policy := mustReview(t, row)
	assessment := policy.Evaluate(reviewedAt, intent, observed)
	if assessment.State != EvidenceCurrent || assessment.ProviderRollback != RollbackPartial || assessment.Rollback != RollbackPartial ||
		assessment.ManagementPath.Declared != RollbackUnsupported || assessment.ManagementPath.Effective != RollbackUnsupported ||
		assessment.ManagementPath.Evidence != ProofVerified {
		t.Fatalf("observation promoted provider's partial support: %+v", assessment)
	}
	observed.NativeConfiguration = NativeRecoveryObservation{}
	assessment = policy.Evaluate(reviewedAt, intent, observed)
	if assessment.ProviderRollback != RollbackPartial || assessment.Rollback != RollbackUnknown {
		t.Fatalf("unknown recovery evidence collapsed into the provider's partial declaration: %+v", assessment)
	}
	row.Rollback = RollbackDeclaration{Packages: RollbackUnsupported, NativeConfiguration: RollbackUnsupported, ManagementPath: RollbackUnsupported}
	assessment = mustReview(t, row).Evaluate(reviewedAt, intent, observed)
	if assessment.State != Unknown || assessment.ProviderRollback != RollbackUnsupported || assessment.Rollback != RollbackUnsupported {
		t.Fatalf("explicit provider no-rollback state lost: %+v", assessment)
	}
}

func TestSourceAndMajorReviewBoundaries(t *testing.T) {
	row, intent, observed := reviewedFixture()
	policy := mustReview(t, row)
	observed.Installed.Build.Source = SourceCustom
	if assessment := policy.Evaluate(reviewedAt, intent, observed); assessment.State != Unsupported || assessment.Source != SourceCustom {
		t.Fatalf("custom source gained lifecycle support: %+v", assessment)
	}
	observed.Installed.ObservedAt = time.Time{}
	if assessment := policy.Evaluate(reviewedAt, intent, observed); assessment.State != Unknown || assessment.Source != SourceUnknown ||
		assessment.InstalledVersion != "" {
		t.Fatalf("unproven source or version exposed: %+v", assessment)
	}
	_, _, observed = reviewedFixture()
	observed.Installed.Build.Source = SourceRPM
	if assessment := policy.Evaluate(reviewedAt, intent, observed); assessment.State != Unknown || assessment.Source != SourceUnknown {
		t.Fatalf("wrong platform source was promoted: %+v", assessment)
	}
	_, _, observed = reviewedFixture()
	row.To.Version, row.To.PackageRelease = "92.0.0", "1:92.0.0-1"
	if _, err := NewPolicy([]Declaration{row}); !errors.Is(err, ErrInvalidReview) {
		t.Fatalf("unreviewed major catalog accepted: %v", err)
	}
	row.AllowsExplicitMajor = true
	policy = mustReview(t, row)
	if assessment := policy.Evaluate(reviewedAt, intent, observed); assessment.State != Missing || assessment.Reason != "explicit-major-review-required" {
		t.Fatalf("major upgrade defaulted: %+v", assessment)
	}
	intent.ExplicitMajor = true
	if assessment := policy.Evaluate(reviewedAt, intent, observed); assessment.State != EvidenceCurrent {
		t.Fatalf("explicit proved major preflight failed: %+v", assessment)
	}
}

func TestPolicyRejectsUnboundedIncompleteOrAmbiguousDeclarations(t *testing.T) {
	row, _, _ := reviewedFixture()
	for name, change := range map[string]func(*Declaration){
		"unknown package provider": func(r *Declaration) { r.To.Source = SourceUnknown },
		"unbounded release":        func(r *Declaration) { r.To.PackageRelease = strings.Repeat("1", 200) },
		"unparsed version":         func(r *Declaration) { r.From.Version = "91.2.3-unreviewed" },
		"noncanonical digest":      func(r *Declaration) { r.From.SchemaSHA256 = strings.Repeat("A", 64) },
		"undocumented rollback":    func(r *Declaration) { r.Rollback.NativeConfiguration = RollbackUnknown },
		"missing review identity":  func(r *Declaration) { r.ReviewSHA256 = "" },
		"numeric downgrade":        func(r *Declaration) { r.To.Version = "90.0.0" },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := row
			change(&invalid)
			if _, err := NewPolicy([]Declaration{invalid}); !errors.Is(err, ErrInvalidReview) {
				t.Fatalf("invalid declaration accepted: %v", err)
			}
		})
	}
	for _, input := range [][]Declaration{{row, row}, make([]Declaration, MaxReviewedTransitions+1)} {
		if _, err := NewPolicy(input); !errors.Is(err, ErrInvalidReview) {
			t.Fatalf("ambiguous or oversized policy catalog accepted: %v", err)
		}
	}
}

func mustReview(t *testing.T, row Declaration) *Policy {
	t.Helper()
	policy, err := NewPolicy([]Declaration{row})
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func checkState(assessment Assessment, key string) ProofState {
	for _, check := range assessment.Checks {
		if check.Key == key {
			return check.State
		}
	}
	return ""
}
