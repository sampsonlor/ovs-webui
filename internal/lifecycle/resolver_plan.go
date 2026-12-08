package lifecycle

import "time"

// ResolverPlanObservation carries the digest of a root-approved offline plan
// and its reviewed inputs. It never represents a live package transaction.
type ResolverPlanObservation struct {
	Configured                                                   bool
	PlanSHA256, ReviewSHA256, ArchiveSetSHA256, DpkgStatusSHA256 string
}

type ReviewedPackagePlan struct {
	State  ProofState `json:"state"`
	Reason string     `json:"reason"`
}

func reviewedPackagePlan(now time.Time, decl Declaration, report PreflightReport) (*ReviewedPackagePlan, string) {
	plan := report.resolverPlan
	if !plan.Configured {
		return nil, ""
	}
	status := &ReviewedPackagePlan{State: ProofUnknown, Reason: "reviewed-resolver-plan-unavailable"}
	if !digest(plan.PlanSHA256) || !digest(plan.ArchiveSetSHA256) ||
		!digest(plan.DpkgStatusSHA256) || !digest(plan.ReviewSHA256) ||
		report.OVSDBReason != "monitor-binding-current" ||
		report.Observations.InstalledPackageState.Proof.at(now) != ProofVerified ||
		!digest(report.Observations.InstalledPackageState.Value) ||
		matchDigest(now, report.Observations.TransitionArchives, decl.To.ManifestSHA256) != ProofVerified ||
		!digest(report.transitionArchiveSetSHA256) {
		return status, ""
	}
	if plan.ReviewSHA256 != decl.ReviewSHA256 || plan.ArchiveSetSHA256 != report.transitionArchiveSetSHA256 ||
		plan.DpkgStatusSHA256 != report.Observations.InstalledPackageState.Value {
		status.State, status.Reason = ProofContradicted, "reviewed-resolver-inputs-changed"
		return status, ""
	}
	status.State, status.Reason = ProofVerified, "reviewed-resolver-inputs-match"
	return status, plan.PlanSHA256
}
