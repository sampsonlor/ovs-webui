package lifecycleartifacts

import (
	"regexp"

	"github.com/sampsonlor/ovs-webui/internal/ipc"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

const nobleResolverPlanLimit = 16 << 10

var resolverDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type resolverAction struct {
	Action       string `json:"action"`
	Package      string `json:"package"`
	Architecture string `json:"architecture"`
	Version      string `json:"version"`
}

type nobleResolverPlan struct {
	Format             string           `json:"format"`
	Architecture       string           `json:"architecture"`
	APT                string           `json:"apt"`
	ReviewSHA256       string           `json:"review_sha256"`
	ArchiveSetSHA256   string           `json:"archive_set_sha256"`
	DpkgStatusSHA256   string           `json:"dpkg_status_sha256"`
	NativeOutputSHA256 string           `json:"native_output_sha256"`
	Actions            []resolverAction `json:"actions"`
}

// parseNobleResolverPlan checks the normalized forward operations from the
// approved offline APT plan. It supplies no authority to run those operations.
func parseNobleResolverPlan(raw []byte, sha256, arch string) lifecycle.ResolverPlanObservation {
	out := lifecycle.ResolverPlanObservation{Configured: true}
	pins, ok := nobleBuilds[arch]
	var plan nobleResolverPlan
	if !ok || len(raw) > nobleResolverPlanLimit || ipc.DecodeStrict(raw, &plan) != nil ||
		plan.Format != "ovs-webui.noble-resolver-plan.v1" || plan.Architecture != arch ||
		plan.APT != "apt 2.8.3 ("+arch+")" || plan.ArchiveSetSHA256 != nobleArchiveSetSHA256(arch, pins) ||
		!resolverDigest.MatchString(plan.ReviewSHA256) || !resolverDigest.MatchString(plan.DpkgStatusSHA256) ||
		!resolverDigest.MatchString(plan.NativeOutputSHA256) || !resolverDigest.MatchString(sha256) ||
		len(plan.Actions) != 6 {
		return out
	}
	next := map[string]string{"openvswitch-common": "Inst", "openvswitch-switch": "Inst", "python3-openvswitch": "Inst"}
	for _, action := range plan.Actions {
		if action.Architecture != arch || action.Version != pins[1].release ||
			(action.Action != "Inst" && action.Action != "Conf") || next[action.Package] != action.Action {
			return out
		}
		if action.Action == "Inst" {
			next[action.Package] = "Conf"
		} else {
			delete(next, action.Package)
		}
	}
	if len(next) != 0 {
		return out
	}
	return lifecycle.ResolverPlanObservation{
		Configured: true, PlanSHA256: sha256, ReviewSHA256: plan.ReviewSHA256,
		ArchiveSetSHA256: plan.ArchiveSetSHA256, DpkgStatusSHA256: plan.DpkgStatusSHA256,
	}
}
