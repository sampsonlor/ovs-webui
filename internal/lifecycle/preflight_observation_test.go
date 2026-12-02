package lifecycle

import (
	"context"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

const lifecycleRoot = "00000000-0000-4000-8000-000000000089"

type lifecycleNativeFixture runtimehost.OVSLifecycleEvidence

func (f lifecycleNativeFixture) Observe(context.Context) runtimehost.OVSLifecycleEvidence {
	return runtimehost.OVSLifecycleEvidence(f)
}

type lifecycleMonitorFixture struct {
	observations [2]OVSDBObservation
	read         int
}

func (f *lifecycleMonitorFixture) ReadLifecycleOVSDB() OVSDBObservation {
	row := f.observations[f.read]
	f.read++
	return row
}

func preflightObserverFixture(t *testing.T) (*PreflightObserver, Intent, lifecycleNativeFixture, OVSDBObservation, RecoveryEvidence) {
	t.Helper()
	row, intent, observed := reviewedFixture()
	native := lifecycleNativeFixture{
		Database: runtimehost.OVSDaemonEvidence{
			State: runtimehost.OVSProofVerified, VersionState: runtimehost.OVSProofVerified, ObservedAt: reviewedAt,
			Version: row.From.Version, ProcessIdentity: episodeDigest(40), ExecutableSHA256: row.From.DatabaseSHA256,
		},
		Switch: runtimehost.OVSDaemonEvidence{
			State: runtimehost.OVSProofVerified, VersionState: runtimehost.OVSProofVerified, ObservedAt: reviewedAt,
			Version: row.From.Version, ProcessIdentity: episodeDigest(41), ExecutableSHA256: row.From.SwitchSHA256,
		},
		Package: runtimehost.OVSPackageEvidence{
			State: runtimehost.OVSProofVerified, ObservedAt: reviewedAt, Source: string(row.From.Source),
			Distribution: row.Platform.Distribution, Release: row.Platform.Release, Architecture: row.Platform.Architecture,
			Version: row.From.Version, PackageRelease: row.From.PackageRelease, ManifestSHA256: row.From.ManifestSHA256,
			DeclaredSchemaSHA256: row.From.SchemaSHA256, DatabaseSHA256: row.From.DatabaseSHA256, SwitchSHA256: row.From.SwitchSHA256,
		},
	}
	monitor := OVSDBObservation{
		Proof: observed.Schema.Proof, GenerationID: fixtureGeneration, SchemaSHA256: row.From.SchemaSHA256,
		RootUUID: lifecycleRoot, ProcessIdentity: native.Database.ProcessIdentity,
	}
	pair := DurablePairIdentity{PairID: fixturePair, ManifestSHA256: episodeDigest(50)}
	recovery := RecoveryEvidence{
		TargetArtifacts: observed.TargetArtifacts, PreviousPackages: observed.PreviousPackages, LiveManagementPath: observed.LiveManagementPath,
		RecoverablePath: observed.RecoverablePath, NativeConfiguration: observed.NativeConfiguration,
		PairIntegrity: PairIntegrityObservation{Proof: observed.ManagementBackup.Proof, DurablePairIdentity: pair},
		PairUse: PairUseObservation{
			Proof: observed.ManagementBackup.Proof, DurablePairIdentity: pair, GenerationID: fixtureGeneration,
			SchemaSHA256: monitor.SchemaSHA256, RootUUID: monitor.RootUUID,
		},
	}
	o := NewPreflightObserver(mustReview(t, row), native, &lifecycleMonitorFixture{observations: [2]OVSDBObservation{monitor, monitor}}, nil)
	o.now = func() time.Time { return reviewedAt.Add(time.Second) }
	return o, intent, native, monitor, recovery
}

func TestLifecyclePreflightBindsLiveSchemaAndDurableArchive(t *testing.T) {
	o, intent, _, monitor, recovery := preflightObserverFixture(t)
	o.recovery = func(_ context.Context, scope RecoveryEvidenceScope) RecoveryEvidence {
		expected := RecoveryEvidenceScope{GenerationID: fixtureGeneration, SchemaSHA256: monitor.SchemaSHA256,
			RootUUID: monitor.RootUUID, TargetManifestSHA256: intent.TargetManifestSHA256}
		if scope != expected {
			t.Fatalf("unexpected recovery scope: %+v", scope)
		}
		return recovery
	}
	report := o.Check(context.Background(), intent)
	if report.Assessment.State != EvidenceCurrent || report.Assessment.Rollback != RollbackSupported ||
		report.DurablePair != recovery.PairIntegrity.DurablePairIdentity || report.OVSDBReason != "monitor-binding-current" ||
		report.Observations.Schema.Value != monitor.SchemaSHA256 ||
		checkState(report.Assessment, "management-backup-pair") != ProofVerified {
		t.Fatalf("exact live and durable evidence did not qualify: %+v", report)
	}
}

func TestLifecyclePreflightKeepsManifestAndLiveSchemaIndependent(t *testing.T) {
	o, intent, _, monitor, _ := preflightObserverFixture(t)
	monitor.SchemaSHA256 = episodeDigest(98)
	o.ovsdb = &lifecycleMonitorFixture{observations: [2]OVSDBObservation{monitor, monitor}}
	o.WithInstalledPackageObserver(func(context.Context, Platform, Build) BoundObservation {
		t.Fatal("a contradictory live schema triggered the installed package check")
		return BoundObservation{}
	})
	report := o.Check(context.Background(), intent)
	if report.Observations.Schema.Value != monitor.SchemaSHA256 || report.Observations.Installed.Build.SchemaSHA256 == monitor.SchemaSHA256 ||
		report.Assessment.State != Missing || checkState(report.Assessment, "native-schema") != ProofContradicted ||
		checkState(report.Assessment, "installed-package-state") != ProofUnknown {
		t.Fatalf("declaration replaced the live schema proof: %+v", report)
	}
}

func TestLifecyclePreflightReadsRecoveryOnlyForReviewedTarget(t *testing.T) {
	o, intent, _, _, _ := preflightObserverFixture(t)
	intent.TargetManifestSHA256 = episodeDigest(95)
	o.recovery = func(context.Context, RecoveryEvidenceScope) RecoveryEvidence {
		t.Fatal("unreviewed target authorized a recovery catalog read")
		return RecoveryEvidence{}
	}
	report := o.Check(context.Background(), intent)
	if report.Assessment.State != Unknown || report.Assessment.Reason != "transition-not-reviewed" {
		t.Fatalf("unreviewed target unexpectedly qualified: %+v", report)
	}
}

func TestLifecyclePreflightRejectsChangedOrUnavailableBinding(t *testing.T) {
	for _, tt := range []struct {
		name, reason string
		change       func(*lifecycleNativeFixture, *OVSDBObservation)
	}{
		{"unavailable", "monitor-binding-unavailable", func(_ *lifecycleNativeFixture, m *OVSDBObservation) { *m = OVSDBObservation{} }},
		{"stale", "monitor-binding-unavailable", func(_ *lifecycleNativeFixture, m *OVSDBObservation) { m.ObservedAt = reviewedAt.Add(-ObservationTTL) }},
		{"schema changed", "monitor-binding-changed", func(_ *lifecycleNativeFixture, m *OVSDBObservation) { m.SchemaSHA256 = episodeDigest(99) }},
		{"generation changed", "monitor-binding-changed", func(_ *lifecycleNativeFixture, m *OVSDBObservation) { m.GenerationID = otherGeneration }},
		{"same-process reconnect", "monitor-binding-changed", func(_ *lifecycleNativeFixture, m *OVSDBObservation) { m.MonitorLossEpoch++ }},
		{"wrong database peer", "database-process-mismatch", func(n *lifecycleNativeFixture, _ *OVSDBObservation) { n.Database.ProcessIdentity = episodeDigest(80) }},
		{"no database executable proof", "database-process-unproven", func(n *lifecycleNativeFixture, _ *OVSDBObservation) { n.Database.State = runtimehost.OVSProofUnknown }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o, intent, native, before, recovery := preflightObserverFixture(t)
			after := before
			tt.change(&native, &after)
			o.native = native
			o.ovsdb = &lifecycleMonitorFixture{observations: [2]OVSDBObservation{before, after}}
			o.recovery = func(context.Context, RecoveryEvidenceScope) RecoveryEvidence { return recovery }
			report := o.Check(context.Background(), intent)
			if report.OVSDBReason != tt.reason || report.Observations.Schema.Value != "" ||
				report.Observations.Generation.Value != "" || report.DurablePair != (DurablePairIdentity{}) ||
				report.Observations.TargetArtifacts.Value != "" || report.Assessment.State != Unknown ||
				report.Assessment.InstalledVersion != "" || report.Observations.Installed.State != ProofUnknown {
				t.Fatalf("incoherent evidence survived the monitor bracket: %+v", report)
			}
		})
	}
}

func TestLifecyclePreflightRequiresRecoveryReviewForSameArchive(t *testing.T) {
	for _, tt := range []struct {
		name   string
		state  ProofState
		change func(*RecoveryEvidence)
	}{
		{"archive alone", ProofUnknown, func(r *RecoveryEvidence) { r.PairUse = PairUseObservation{} }},
		{"review alone", ProofUnknown, func(r *RecoveryEvidence) { r.PairIntegrity = PairIntegrityObservation{} }},
		{"stale archive", ProofUnknown, func(r *RecoveryEvidence) { r.PairIntegrity.ObservedAt = reviewedAt.Add(-ObservationTTL) }},
		{"different archive", ProofContradicted, func(r *RecoveryEvidence) { r.PairUse.ManifestSHA256 = episodeDigest(99) }},
		{"wrong pair ID", ProofContradicted, func(r *RecoveryEvidence) { r.PairUse.PairID = otherGeneration }},
		{"wrong generation", ProofContradicted, func(r *RecoveryEvidence) { r.PairUse.GenerationID = otherGeneration }},
		{"wrong OVSDB root", ProofContradicted, func(r *RecoveryEvidence) { r.PairUse.RootUUID = otherGeneration }},
		{"wrong schema", ProofContradicted, func(r *RecoveryEvidence) { r.PairUse.SchemaSHA256 = episodeDigest(97) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o, intent, _, _, recovery := preflightObserverFixture(t)
			tt.change(&recovery)
			o.recovery = func(context.Context, RecoveryEvidenceScope) RecoveryEvidence { return recovery }
			report := o.Check(context.Background(), intent)
			if report.DurablePair != (DurablePairIdentity{}) || report.Assessment.State == EvidenceCurrent ||
				checkState(report.Assessment, "management-backup-pair") != tt.state {
				t.Fatalf("unbound recovery evidence qualified: %+v", report)
			}
		})
	}
}

func TestLifecyclePreflightCancellationDropsInFlightEvidence(t *testing.T) {
	o, intent, _, _, recovery := preflightObserverFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o.recovery = func(context.Context, RecoveryEvidenceScope) RecoveryEvidence {
		cancel()
		return recovery
	}
	report := o.Check(ctx, intent)
	if report.Assessment.State != Unknown || report.OVSDBReason != "observation-interrupted" ||
		report.Observations != (Observations{}) || report.DurablePair != (DurablePairIdentity{}) {
		t.Fatalf("interrupted preflight retained evidence: %+v", report)
	}
}

func TestLifecyclePreflightUsesInstalledStateOnlyForTheBoundReview(t *testing.T) {
	for _, test := range []struct {
		name                string
		observation         BoundObservation
		changed, unreviewed bool
		expected            ProofState
	}{
		{"verified", BoundObservation{Proof{ProofVerified, reviewedAt}, episodeDigest(66)}, false, false, ProofVerified},
		{"absent package", BoundObservation{Proof{ProofMissing, reviewedAt}, episodeDigest(66)}, false, false, ProofMissing},
		{"mismatched package", BoundObservation{Proof{ProofContradicted, reviewedAt}, episodeDigest(66)}, false, false, ProofContradicted},
		{"unavailable source", BoundObservation{}, false, false, ProofUnknown},
		{"invalid digest", BoundObservation{Proof{ProofVerified, reviewedAt}, "invalid"}, false, false, ProofUnknown},
		{"stale snapshot", BoundObservation{Proof{ProofVerified, reviewedAt.Add(-ObservationTTL)}, episodeDigest(66)}, false, false, ProofUnknown},
		{"monitor loss", BoundObservation{Proof{ProofVerified, reviewedAt}, episodeDigest(66)}, true, false, ""},
		{"unreviewed target", BoundObservation{}, false, true, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			o, intent, _, monitor, _ := preflightObserverFixture(t)
			if test.changed {
				after := monitor
				after.MonitorLossEpoch++
				o.ovsdb = &lifecycleMonitorFixture{observations: [2]OVSDBObservation{monitor, after}}
			}
			if test.unreviewed {
				intent.TargetManifestSHA256 = episodeDigest(90)
			}
			called := false
			o.WithInstalledPackageObserver(func(_ context.Context, platform Platform, build Build) BoundObservation {
				row, _, _ := reviewedFixture()
				if platform != row.Platform || build != row.From {
					t.Fatalf("unreviewed installed tuple reached the provider: %+v %+v", platform, build)
				}
				called = true
				return test.observation
			})
			report := o.Check(t.Context(), intent)
			var observed ProofState
			for _, check := range report.Assessment.Checks {
				if check.Key == "installed-package-state" {
					observed = check.State
				}
			}
			shouldRead := !test.unreviewed
			if called != shouldRead || observed != test.expected {
				t.Fatalf("unexpected installed package check %q: %+v", observed, report.Assessment)
			}
			if report.Assessment.Rollback != RollbackUnknown || report.Observations.PreviousPackages.Value != "" ||
				report.Assessment.State == EvidenceCurrent || test.changed && report.Observations.InstalledPackageState.Value != "" {
				t.Fatalf("installed snapshot incorrectly established recovery or survived a reconnect: %+v", report)
			}
		})
	}
}
