package lifecycle

import (
	"context"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

type LiveDaemonStatus struct {
	Identity   ProofState `json:"identity_state"`
	Version    ProofState `json:"version_state"`
	Release    string     `json:"version,omitempty"`
	Reason     string     `json:"reason"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
}

type LiveDatabaseBinding struct {
	State        ProofState `json:"state"`
	Reason       string     `json:"reason"`
	Generation   string     `json:"instance_generation,omitempty"`
	SchemaSHA256 string     `json:"schema_sha256,omitempty"`
	ObservedAt   *time.Time `json:"observed_at,omitempty"`
}

type LivePackageStatus struct {
	State        ProofState    `json:"state"`
	Distribution string        `json:"distribution,omitempty"`
	Release      string        `json:"os_release,omitempty"`
	Architecture string        `json:"architecture,omitempty"`
	Version      string        `json:"version,omitempty"`
	PackageBuild string        `json:"package_release,omitempty"`
	Source       PackageSource `json:"source,omitempty"`
	ObservedAt   *time.Time    `json:"observed_at,omitempty"`
}

type LivePreflightRollback struct {
	Declared            RollbackStatus `json:"declared"`
	Effective           RollbackStatus `json:"effective"`
	Packages            RollbackAxis   `json:"packages"`
	NativeConfiguration RollbackAxis   `json:"native_configuration"`
	ManagementPath      RollbackAxis   `json:"management_path"`
}

type LivePreflightStatus struct {
	State                State                  `json:"state"`
	Reason               string                 `json:"reason"`
	SourceVersion        string                 `json:"source_version,omitempty"`
	TargetVersion        string                 `json:"target_version,omitempty"`
	TargetPackageRelease string                 `json:"target_package_release,omitempty"`
	ExpectedGeneration   string                 `json:"expected_generation_id,omitempty"`
	ObservedAt           *time.Time             `json:"observed_at,omitempty"`
	Checks               []Check                `json:"checks,omitempty"`
	Rollback             *LivePreflightRollback `json:"rollback,omitempty"`
	ReviewedPackagePlan  *ReviewedPackagePlan   `json:"reviewed_package_plan,omitempty"`
	Comparison           *InspectionComparison  `json:"comparison,omitempty"`
}

type LiveStatus struct {
	Database  LiveDaemonStatus     `json:"database"`
	Switch    LiveDaemonStatus     `json:"switch_daemon"`
	Binding   LiveDatabaseBinding  `json:"binding"`
	Package   LivePackageStatus    `json:"package"`
	Preflight *LivePreflightStatus `json:"preflight,omitempty"`
}

// Status uses one bracketed observation for the passive and reviewed views.
func (o *PreflightObserver) Status(ctx context.Context) LiveStatus {
	var review *ReviewedTransition
	var preflight *LivePreflightStatus
	if o != nil && o.loadReview != nil {
		bounded, cancel := context.WithTimeout(ctx, ObservationTTL)
		defer cancel()
		ctx = bounded
		review = o.loadReview(ctx)
		preflight = &LivePreflightStatus{State: Unknown, Reason: "reviewed-transition-unavailable"}
	}
	var report PreflightReport
	if review == nil {
		report = o.Check(ctx, Intent{})
	} else {
		report = o.check(ctx, review.policy, review.intent)
		preflight = reviewedPreflightStatus(review, report)
	}
	bound, installed := report.Observations.Generation, report.Observations.Installed
	out := LiveStatus{
		Database:  daemonStatus(report.native.Database),
		Switch:    daemonStatus(report.native.Switch),
		Binding:   LiveDatabaseBinding{State: ProofUnknown, Reason: report.OVSDBReason},
		Package:   LivePackageStatus{State: allowedProof(installed.State)},
		Preflight: preflight,
	}
	if bound.State == ProofVerified && report.Observations.Schema.State == ProofVerified {
		out.Binding.State = ProofVerified
		out.Binding.Generation = bound.Value
		out.Binding.SchemaSHA256 = report.Observations.Schema.Value
		out.Binding.ObservedAt = sourceTime(bound.ObservedAt)
	}
	if installed.State == ProofVerified && out.Binding.State == ProofVerified {
		if installed.Build.SchemaSHA256 != out.Binding.SchemaSHA256 {
			out.Package.State = ProofContradicted
			return out
		}
		out.Package.Distribution, out.Package.Release = installed.Platform.Distribution, installed.Platform.Release
		out.Package.Architecture = installed.Platform.Architecture
		out.Package.Version, out.Package.PackageBuild = installed.Build.Version, installed.Build.PackageRelease
		out.Package.Source = installed.Build.Source
		out.Package.ObservedAt = sourceTime(installed.ObservedAt)
	}
	return out
}

// InspectReviewed reads one bounded observation for the root-approved plan.
func (o *PreflightObserver) InspectReviewed(ctx context.Context) (InspectionPlan, *LivePreflightStatus, error) {
	if o == nil || o.loadReview == nil {
		return InspectionPlan{}, nil, errInspectionScopeUnproven
	}
	bounded, cancel := context.WithTimeout(ctx, ObservationTTL)
	defer cancel()
	review := o.loadReview(bounded)
	if review == nil || bounded.Err() != nil {
		return InspectionPlan{}, nil, errInspectionScopeUnproven
	}
	report := o.check(bounded, review.policy, review.intent)
	if bounded.Err() != nil {
		return InspectionPlan{}, nil, bounded.Err()
	}
	current := o.loadReview(bounded)
	if current == nil || bounded.Err() != nil || current.plan != review.plan || current.intent != review.intent {
		return InspectionPlan{}, nil, errInspectionScopeUnproven
	}
	plan, err := PrepareInspectionPlan(o.now(), review, report)
	if err != nil {
		return InspectionPlan{}, nil, err
	}
	return plan, reviewedPreflightStatus(review, report), nil
}

func reviewedPreflightStatus(review *ReviewedTransition, report PreflightReport) *LivePreflightStatus {
	assessment := report.Assessment
	status := &LivePreflightStatus{
		State: assessment.State, Reason: assessment.Reason,
		SourceVersion: review.plan.From.Version, TargetVersion: review.plan.To.Version,
		TargetPackageRelease: review.plan.To.PackageRelease, ExpectedGeneration: review.intent.ExpectedGenerationID,
		ObservedAt: sourceTime(report.observedAt), Checks: assessment.Checks,
	}
	status.ReviewedPackagePlan, _ = reviewedPackagePlan(report.observedAt, review.plan, report)
	if assessment.ReviewSHA256 != "" {
		status.Rollback = &LivePreflightRollback{
			Declared: assessment.ProviderRollback, Effective: assessment.Rollback,
			Packages: assessment.Packages, NativeConfiguration: assessment.NativeConfiguration, ManagementPath: assessment.ManagementPath,
		}
	}
	return status
}

func daemonStatus(row runtimehost.OVSDaemonEvidence) LiveDaemonStatus {
	result := LiveDaemonStatus{
		Identity: nativeProof(row.State), Version: nativeProof(row.VersionState),
		Reason: row.Reason, ObservedAt: sourceTime(row.ObservedAt),
	}
	if result.Reason == "" {
		result.Reason = "source-unavailable"
	}
	if result.Identity == ProofVerified && result.Version == ProofVerified {
		result.Release = row.Version
	}
	return result
}

func allowedProof(state ProofState) ProofState {
	switch state {
	case ProofVerified, ProofMissing, ProofContradicted:
		return state
	default:
		return ProofUnknown
	}
}

func sourceTime(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	utc := value.UTC()
	return &utc
}
