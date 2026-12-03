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

func TestNobleArchiveSetDigestBindsEachRoleAndDirection(t *testing.T) {
	amd := nobleBuilds["amd64"]
	arm := nobleBuilds["arm64"]
	original := nobleArchiveSetSHA256("amd64", amd)
	if original == nobleArchiveSetSHA256("arm64", amd) ||
		original == nobleArchiveSetSHA256("amd64", arm) ||
		original == nobleArchiveSetSHA256("amd64", [2]pinnedNobleBuild{amd[1], amd[0]}) {
		t.Fatal("cross-architecture, payload, or direction change preserved the digest")
	}
	for i := range amd {
		for j := range 3 {
			changed := amd
			roles := []*pinnedFile{&changed[i].common, &changed[i].network, &changed[i].python}
			roles[j].hash = arm[i].python.hash
			if original == nobleArchiveSetSHA256("amd64", changed) {
				t.Fatalf("slot %d role %d was not digest-bound", i, j)
			}
		}
	}
}
