package lifecycleartifacts

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func reviewedResolverFixture(arch string) nobleResolverPlan {
	pins := nobleBuilds[arch]
	plan := nobleResolverPlan{
		Format: "ovs-webui.noble-resolver-plan.v1", Architecture: arch, APT: "apt 2.8.3 (" + arch + ")",
		ReviewSHA256: strings.Repeat("2", 64), ArchiveSetSHA256: nobleArchiveSetSHA256(arch, pins),
		DpkgStatusSHA256: strings.Repeat("3", 64), NativeOutputSHA256: strings.Repeat("4", 64),
	}
	for _, operation := range []string{"Inst", "Conf"} {
		for _, name := range []string{"openvswitch-common", "openvswitch-switch", "python3-openvswitch"} {
			plan.Actions = append(plan.Actions, resolverAction{operation, name, arch, pins[1].release})
		}
	}
	return plan
}

func TestReviewedNobleResolverPlanRequiresExactClosedActions(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			pins := nobleBuilds[arch]
			seal := strings.Repeat("1", 64)
			plan := reviewedResolverFixture(arch)
			read := func(x nobleResolverPlan) []byte {
				t.Helper()
				data, err := json.Marshal(x)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			valid := parseNobleResolverPlan(read(plan), seal, arch)
			if !valid.Configured || valid.PlanSHA256 != seal || valid.ReviewSHA256 != plan.ReviewSHA256 ||
				valid.ArchiveSetSHA256 != plan.ArchiveSetSHA256 || valid.DpkgStatusSHA256 != plan.DpkgStatusSHA256 {
				t.Fatal("valid reviewed plan inputs did not bind")
			}
			for _, mutate := range []func(*nobleResolverPlan){
				func(x *nobleResolverPlan) { x.Actions = x.Actions[:5] },
				func(x *nobleResolverPlan) { x.Actions[0].Action = "Remv" },
				func(x *nobleResolverPlan) { x.Actions[0].Action = "Conf" },
				func(x *nobleResolverPlan) { x.Actions[0].Version = pins[0].release },
				func(x *nobleResolverPlan) { x.Actions[1] = x.Actions[0] },
				func(x *nobleResolverPlan) { x.Actions[0].Package = "unrelated" },
				func(x *nobleResolverPlan) { x.Actions[0].Architecture = "other" },
				func(x *nobleResolverPlan) { x.ArchiveSetSHA256 = strings.Repeat("f", 64) },
				func(x *nobleResolverPlan) { x.APT = "apt 2.8.999 (" + arch + ")" },
			} {
				x := plan
				x.Actions = append([]resolverAction{}, plan.Actions...)
				mutate(&x)
				if got := parseNobleResolverPlan(read(x), seal, arch); !got.Configured || got.PlanSHA256 != "" {
					t.Fatal("unqualified package actions produced a verified plan")
				}
			}
			raw := bytes.Replace(read(plan), []byte(`{"format"`), []byte(`{"format":"ambiguous","format"`), 1)
			if got := parseNobleResolverPlan(raw, seal, arch); got.PlanSHA256 != "" {
				t.Fatal("duplicate root approval field was accepted")
			}
		})
	}
}
