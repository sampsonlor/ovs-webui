package lifecycleartifacts

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

func installedTupleFixture(arch, release string) string {
	var raw strings.Builder
	raw.WriteString("Package: unrelated\nStatus: install ok installed\nArchitecture: all\nVersion: 1\nDescription: example\n details\n\n")
	for _, pkg := range []string{"openvswitch-common", "openvswitch-switch", "python3-openvswitch"} {
		fmt.Fprintf(&raw, "Package: %s\nStatus: install ok installed\nArchitecture: %s\nVersion: %s\n\n", pkg, arch, release)
	}
	return raw.String()
}

func TestInstalledNobleDpkgStatusRequiresExactSettledTuple(t *testing.T) {
	for arch, builds := range nobleBuilds {
		for _, build := range builds {
			t.Run(arch+"/"+build.release, func(t *testing.T) {
				valid := installedTupleFixture(arch, build.release)
				for _, test := range []struct {
					name, input string
					desired     lifecycle.ProofState
				}{
					{"exact", valid, lifecycle.ProofVerified},
					{"no blank at end", strings.TrimRight(valid, "\n"), lifecycle.ProofVerified},
					{"wrong version", strings.Replace(valid, "Version: "+build.release, "Version: 4.0.0", 1), lifecycle.ProofContradicted},
					{"wrong architecture", strings.Replace(valid, "Architecture: "+arch, "Architecture: all", 1), lifecycle.ProofContradicted},
					{"unpacked", strings.Replace(valid, "Package: openvswitch-switch\nStatus: install ok installed", "Package: openvswitch-switch\nStatus: install ok unpacked", 1), lifecycle.ProofContradicted},
					{"held", strings.Replace(valid, "Package: openvswitch-switch\nStatus: install ok installed", "Package: openvswitch-switch\nStatus: hold ok installed", 1), lifecycle.ProofContradicted},
					{"absent", strings.Replace(valid, "Package: python3-openvswitch", "Package: unrelated-python", 1), lifecycle.ProofMissing},
					{"duplicate package", strings.Replace(valid, "Package: python3-openvswitch", "Package: openvswitch-switch", 1), lifecycle.ProofUnknown},
					{"duplicate field", strings.Replace(valid, "Architecture: "+arch, "Architecture: "+arch+"\narchitecture: "+arch, 1), lifecycle.ProofUnknown},
					{"continued status", strings.Replace(valid, "Package: openvswitch-switch\nStatus: install ok installed", "Package: openvswitch-switch\nStatus: install\n ok installed", 1), lifecycle.ProofUnknown},
					{"missing selected version", strings.Replace(valid, "Version: "+build.release+"\n", "", 1), lifecycle.ProofUnknown},
					{"malformed stanza", valid + "Version: 1\n", lifecycle.ProofUnknown},
					{"nul", valid + "\x00", lifecycle.ProofUnknown},
				} {
					t.Run(test.name, func(t *testing.T) {
						if got := readInstalledStatus(t.Context(), []byte(test.input), arch, build.release); got != test.desired {
							t.Fatalf("got %q, want %q", got, test.desired)
						}
					})
				}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if got := readInstalledStatus(ctx, []byte(valid), arch, build.release); got != lifecycle.ProofUnknown {
					t.Fatalf("canceled read qualified the package tuple: %q", got)
				}
			})
		}
	}
}
