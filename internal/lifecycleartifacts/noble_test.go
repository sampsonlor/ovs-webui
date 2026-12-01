package lifecycleartifacts

import (
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

func TestNoblePinsSeparateArchitecturesAndRoles(t *testing.T) {
	for arch, stages := range nobleBuilds {
		t.Run(arch, func(t *testing.T) {
			for idx, version := range []string{"3.3.0", "3.3.9"} {
				pin := stages[idx]
				build := lifecycle.Build{Source: lifecycle.SourceDEB, Version: version, PackageRelease: pin.release,
					DatabaseSHA256: pin.database, SwitchSHA256: pin.switching}
				if !acceptsNobleBuild(pin, build) || acceptsNobleBuild(stages[1-idx], build) {
					t.Fatal("build was not restricted to its role")
				}
				for other, candidates := range nobleBuilds {
					if other != arch && acceptsNobleBuild(candidates[idx], build) {
						t.Fatal("build was accepted under the other architecture")
					}
				}
			}
		})
	}
}
