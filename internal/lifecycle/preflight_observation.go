package lifecycle

import (
	"context"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

// OVSDBObservation represents the confirmed live Open_vSwitch monitor and
// accepted instance generation. The schema is the provider's canonical digest.
// ProcessIdentity binds this observation to the native ovsdb-server peer.
type OVSDBObservation struct {
	Proof
	SchemaSHA256, GenerationID, RootUUID, ProcessIdentity string
	MonitorLossEpoch                                      uint64
}

type NativeOVSObserver interface {
	Observe(context.Context) runtimehost.OVSLifecycleEvidence
}

type OVSDBObserver interface {
	ReadLifecycleOVSDB() OVSDBObservation
}

// InstalledPackageObserver samples the installed package database against the
// current reviewed build. The digest stays private to Manager.
type InstalledPackageObserver func(context.Context, Platform, Build) BoundObservation

// DurablePairIdentity describes the verified #48 archive identity. The digest
// covers the exact canonical pair manifest, including both component digests.
type DurablePairIdentity struct {
	PairID, ManifestSHA256 string
}

type PairIntegrityObservation struct {
	Proof
	DurablePairIdentity
}

// PairUseObservation is an independent recovery review of the same durable
// archive, for the exact current generation, schema and OVSDB root.
type PairUseObservation struct {
	Proof
	DurablePairIdentity
	GenerationID, SchemaSHA256, RootUUID string
}

// RecoveryEvidence comes from trusted installation and recovery providers.
// Absent proof remains unknown, including for separately recoverable native
// configuration and the Linux management path.
type RecoveryEvidence struct {
	TargetArtifacts, TransitionArchives, PreviousPackages, LiveManagementPath, RecoverablePath BoundObservation
	ResolverPlan                                                                               ResolverPlanObservation
	TransitionArchiveSetSHA256                                                                 string
	NativeConfiguration                                                                        NativeRecoveryObservation
	PairIntegrity                                                                              PairIntegrityObservation
	PairUse                                                                                    PairUseObservation
}

type RecoveryEvidenceScope struct {
	GenerationID, SchemaSHA256, RootUUID, TargetManifestSHA256 string
}

// RecoveryEvidenceReader reads current, bounded evidence only and observes
// cancellation. It may read a recovery catalog but must never create, verify
// by rehashing an entire backup, or restore a backup in this request.
type RecoveryEvidenceReader func(context.Context, RecoveryEvidenceScope) RecoveryEvidence

// PreflightReport is manager-private and advisory. Authentication, execution
// reservations and revalidation belong to the operation entry point.
type PreflightReport struct {
	Assessment                 Assessment
	Observations               Observations
	OVSDBReason                string
	observedAt                 time.Time
	DurablePair                DurablePairIdentity
	transitionArchiveSetSHA256 string
	resolverPlan               ResolverPlanObservation
	native                     runtimehost.OVSLifecycleEvidence
	monitor                    OVSDBObservation
}

type PreflightObserver struct {
	policy     *Policy
	native     NativeOVSObserver
	ovsdb      OVSDBObserver
	recovery   RecoveryEvidenceReader
	installed  InstalledPackageObserver
	loadReview func(context.Context) *ReviewedTransition
	now        func() time.Time
}

func NewPreflightObserver(policy *Policy, native NativeOVSObserver, ovsdb OVSDBObserver, recovery RecoveryEvidenceReader) *PreflightObserver {
	return &PreflightObserver{policy: policy, native: native, ovsdb: ovsdb, recovery: recovery, now: time.Now}
}

// WithReviewedTransition configures a trusted loader before the observer is shared.
func (o *PreflightObserver) WithReviewedTransition(load func(context.Context) *ReviewedTransition) *PreflightObserver {
	o.loadReview = load
	return o
}

// WithInstalledPackageObserver configures the optional installed-state check
// before sharing the observer.
func (o *PreflightObserver) WithInstalledPackageObserver(observe InstalledPackageObserver) *PreflightObserver {
	o.installed = observe
	return o
}

func (o *PreflightObserver) Check(ctx context.Context, intent Intent) PreflightReport {
	var policy *Policy
	if o != nil {
		policy = o.policy
	}
	return o.check(ctx, policy, intent)
}

func (o *PreflightObserver) check(ctx context.Context, policy *Policy, intent Intent) PreflightReport {
	if o == nil || o.now == nil {
		return preflightReport(nil, time.Time{}, intent, Observations{}, "sources-unavailable", DurablePairIdentity{})
	}
	budget, cancel := context.WithTimeout(ctx, ObservationTTL)
	defer cancel()
	if budget.Err() != nil {
		return preflightReport(policy, o.now(), intent, Observations{}, "observation-interrupted", DurablePairIdentity{})
	}

	before := o.readOVSDB()
	var native runtimehost.OVSLifecycleEvidence
	if o.native != nil {
		native = o.native.Observe(budget)
	}
	actual := observationsFromNative(native)
	probeAt := o.now()
	_, reviewed := policy.find(actual.Installed.Platform, actual.Installed.Build, intent.TargetManifestSHA256)
	var recovery RecoveryEvidence
	var installedState BoundObservation
	if o.installed != nil {
		installedState.State = ProofUnknown
	}
	if reviewed && actual.Installed.Proof.at(probeAt) == ProofVerified &&
		before.GenerationID == intent.ExpectedGenerationID && budget.Err() == nil &&
		bindLiveOVSDB(probeAt, before, before, native.Database) == "monitor-binding-current" {
		if o.recovery != nil {
			recovery = o.recovery(budget, RecoveryEvidenceScope{
				GenerationID: before.GenerationID, SchemaSHA256: before.SchemaSHA256,
				RootUUID: before.RootUUID, TargetManifestSHA256: intent.TargetManifestSHA256,
			})
		}
		if o.installed != nil && before.SchemaSHA256 == actual.Installed.Build.SchemaSHA256 && budget.Err() == nil {
			if observed := o.installed(budget, actual.Installed.Platform, actual.Installed.Build); observed.State != "" {
				installedState = observed
			}
		}
	}
	after := o.readOVSDB()
	now := o.now()
	if budget.Err() != nil {
		return preflightReport(policy, now, intent, Observations{}, "observation-interrupted", DurablePairIdentity{})
	}
	reason := bindLiveOVSDB(now, before, after, native.Database)
	var pair DurablePairIdentity
	if reason == "monitor-binding-current" {
		actual.Schema = BoundObservation{Proof: after.Proof, Value: after.SchemaSHA256}
		actual.Generation = BoundObservation{Proof: after.Proof, Value: after.GenerationID}
		actual.InstalledPackageState = installedState
		actual.TargetArtifacts = recovery.TargetArtifacts
		actual.TransitionArchives = recovery.TransitionArchives
		actual.PreviousPackages = recovery.PreviousPackages
		actual.LiveManagementPath = recovery.LiveManagementPath
		actual.RecoverablePath = recovery.RecoverablePath
		actual.NativeConfiguration = recovery.NativeConfiguration
		actual.ManagementBackup, pair = bindDurablePair(now, after, recovery.PairIntegrity, recovery.PairUse)
	} else if actual.Installed.State == ProofVerified {
		// The configured native endpoints can still produce positive hashes.
		// Without the same live monitor peer, their package is unbound to
		// the managed OVSDB instance being assessed here.
		actual.Installed = PackageObservation{Proof: Proof{State: ProofUnknown}}
	}
	report := preflightReport(policy, now, intent, actual, reason, pair)
	report.native = native
	report.resolverPlan = recovery.ResolverPlan
	if reason == "monitor-binding-current" {
		report.monitor = after
		report.transitionArchiveSetSHA256 = recovery.TransitionArchiveSetSHA256
	}
	return report
}

func (o *PreflightObserver) readOVSDB() OVSDBObservation {
	if o.ovsdb == nil {
		return OVSDBObservation{}
	}
	return o.ovsdb.ReadLifecycleOVSDB()
}

func preflightReport(policy *Policy, now time.Time, intent Intent, observations Observations, reason string, pair DurablePairIdentity) PreflightReport {
	return PreflightReport{
		Assessment: policy.Evaluate(now, intent, observations), Observations: observations,
		OVSDBReason: reason, observedAt: now, DurablePair: pair,
	}
}

func observationsFromNative(native runtimehost.OVSLifecycleEvidence) Observations {
	p := native.Package
	return Observations{
		Installed: PackageObservation{
			Proof: Proof{State: nativeProof(p.State), ObservedAt: p.ObservedAt},
			Platform: Platform{
				Distribution: p.Distribution, Release: p.Release, Architecture: p.Architecture,
			},
			Build: Build{
				Version: p.Version, PackageRelease: p.PackageRelease, Source: PackageSource(p.Source),
				ManifestSHA256: p.ManifestSHA256, SchemaSHA256: p.DeclaredSchemaSHA256,
				DatabaseSHA256: p.DatabaseSHA256, SwitchSHA256: p.SwitchSHA256,
			},
		},
		Database: lifecycleDaemon(native.Database), Switch: lifecycleDaemon(native.Switch),
	}
}

func lifecycleDaemon(row runtimehost.OVSDaemonEvidence) DaemonObservation {
	state := nativeProof(row.State)
	if state == ProofVerified {
		state = nativeProof(row.VersionState)
	}
	return DaemonObservation{
		Proof:   Proof{State: state, ObservedAt: row.ObservedAt},
		Version: row.Version, ExecutableSHA256: row.ExecutableSHA256,
	}
}

func nativeProof(state runtimehost.OVSProofState) ProofState {
	switch state {
	case runtimehost.OVSProofVerified:
		return ProofVerified
	case runtimehost.OVSProofMissing:
		return ProofMissing
	case runtimehost.OVSProofContradicted:
		return ProofContradicted
	default:
		return ProofUnknown
	}
}

func validLiveOVSDB(now time.Time, row OVSDBObservation) bool {
	return row.Proof.at(now) == ProofVerified && generationID.MatchString(row.GenerationID) &&
		digest(row.SchemaSHA256) && digest(row.ProcessIdentity) && apitypes.UUID(row.RootUUID)
}

func bindLiveOVSDB(now time.Time, before, after OVSDBObservation, database runtimehost.OVSDaemonEvidence) string {
	if !validLiveOVSDB(now, before) || !validLiveOVSDB(now, after) {
		return "monitor-binding-unavailable"
	}
	if before.SchemaSHA256 != after.SchemaSHA256 || before.GenerationID != after.GenerationID ||
		before.RootUUID != after.RootUUID || before.ProcessIdentity != after.ProcessIdentity ||
		before.MonitorLossEpoch != after.MonitorLossEpoch ||
		after.ObservedAt.Before(before.ObservedAt) {
		return "monitor-binding-changed"
	}
	proof := Proof{State: nativeProof(database.State), ObservedAt: database.ObservedAt}
	if proof.at(now) != ProofVerified || !digest(database.ProcessIdentity) || !digest(database.ExecutableSHA256) {
		return "database-process-unproven"
	}
	if database.ProcessIdentity != after.ProcessIdentity {
		return "database-process-mismatch"
	}
	return "monitor-binding-current"
}

func bindDurablePair(now time.Time, live OVSDBObservation, archive PairIntegrityObservation, use PairUseObservation) (ManagementBackupObservation, DurablePairIdentity) {
	for _, proof := range []Proof{archive.Proof, use.Proof} {
		if state := proof.at(now); state != ProofVerified {
			return ManagementBackupObservation{Proof: Proof{State: state, ObservedAt: proof.ObservedAt}}, DurablePairIdentity{}
		}
	}
	if !generationID.MatchString(archive.PairID) || !digest(archive.ManifestSHA256) ||
		!generationID.MatchString(use.PairID) || !digest(use.ManifestSHA256) ||
		!generationID.MatchString(use.GenerationID) || !digest(use.SchemaSHA256) || !apitypes.UUID(use.RootUUID) {
		return ManagementBackupObservation{Proof: Proof{State: ProofUnknown}}, DurablePairIdentity{}
	}
	at := archive.ObservedAt
	if use.ObservedAt.Before(at) {
		at = use.ObservedAt
	}
	if archive.DurablePairIdentity != use.DurablePairIdentity ||
		use.GenerationID != live.GenerationID || use.SchemaSHA256 != live.SchemaSHA256 || use.RootUUID != live.RootUUID {
		return ManagementBackupObservation{Proof: Proof{State: ProofContradicted, ObservedAt: at}}, DurablePairIdentity{}
	}
	return ManagementBackupObservation{
		Proof: Proof{State: ProofVerified, ObservedAt: at}, PairID: archive.PairID, GenerationID: use.GenerationID,
	}, archive.DurablePairIdentity
}
