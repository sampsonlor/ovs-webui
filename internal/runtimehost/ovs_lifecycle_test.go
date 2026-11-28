package runtimehost

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fixtureOVSDeclaration() string {
	return fmt.Sprintf(`{"format":"ovs-webui.lifecycle-build.v1","distribution":"ubuntu","release":"24.04","architecture":"%s","version":"3.3.9","package_release":"3.3.9-1ubuntu1","source":"deb","schema_sha256":"%s","database_sha256":"%s","switch_sha256":"%s"}`,
		runtime.GOARCH, strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64))
}

func TestOVSLifecycleDeclarationStrict(t *testing.T) {
	raw := fixtureOVSDeclaration()
	got, ok := decodeOVSDeclaration([]byte(raw))
	if !ok || got.Version != "3.3.9" || got.Source != "deb" || got.PackageRelease != "3.3.9-1ubuntu1" {
		t.Fatalf("reviewed declaration was rejected: %+v, %v", got, ok)
	}
	for name, invalid := range map[string]string{
		"duplicate":    strings.TrimSuffix(raw, "}") + `,"version":"3.3.9"}`,
		"unknown key":  strings.TrimSuffix(raw, "}") + `,"command":"fixed-looking"}`,
		"trailing":     raw + "{}",
		"null":         strings.Replace(raw, `"3.3.9"`, "null", 1),
		"collection":   strings.Replace(raw, `"3.3.9"`, `["3.3.9"]`, 1),
		"unsupported":  strings.Replace(raw, "v1", "v2", 1),
		"wrong arch":   strings.Replace(raw, runtime.GOARCH, "unsupported", 1),
		"wrong source": strings.Replace(raw, `"deb"`, `"rpm"`, 1),
		"role alias":   strings.Replace(raw, strings.Repeat("c", 64), strings.Repeat("b", 64), 1),
		"oversized":    raw + strings.Repeat(" ", ovsDeclarationLimit),
	} {
		t.Run(name, func(t *testing.T) {
			if evidence, ok := decodeOVSDeclaration([]byte(invalid)); ok || evidence != (OVSPackageEvidence{}) {
				t.Fatalf("invalid declaration exposed evidence: %+v", evidence)
			}
		})
	}
}

func TestOVSLifecycleIndependentDaemonProof(t *testing.T) {
	declared, ok := decodeOVSDeclaration([]byte(fixtureOVSDeclaration()))
	if !ok {
		t.Fatal("declaration did not parse")
	}
	declared.ManifestSHA256 = strings.Repeat("d", 64)
	now := time.Now().UTC()
	original := unknownOVSLifecycle("unavailable")
	original.Database = OVSDaemonEvidence{State: OVSProofVerified, VersionState: OVSProofUnknown,
		ExecutableSHA256: declared.DatabaseSHA256, ObservedAt: now, ProcessIdentity: "first"}
	base := bindOVSDeclaration(original, declared, "ubuntu", "24.04", now)
	if base.Database.VersionState != OVSProofVerified || base.Database.Version != declared.Version ||
		base.Package.State != OVSProofUnknown || base.Package.Source != "" || base.Switch.Version != "" {
		t.Fatalf("one daemon incorrectly proved package source: %+v", base)
	}

	original.Switch = OVSDaemonEvidence{State: OVSProofVerified, VersionState: OVSProofUnknown,
		ExecutableSHA256: declared.SwitchSHA256, ObservedAt: now, ProcessIdentity: "second"}
	full := bindOVSDeclaration(original, declared, "ubuntu", "24.04", now)
	if full.Switch.VersionState != OVSProofVerified || full.Package.State != OVSProofVerified ||
		full.Package.ManifestSHA256 != declared.ManifestSHA256 || full.Package.DeclaredSchemaSHA256 != declared.DeclaredSchemaSHA256 ||
		full.Package.ObservedAt != now {
		t.Fatalf("independent proof was not retained: %+v", full)
	}
	for _, caseTest := range []struct {
		name, distribution, release, identity, digest, reason string
		pkg, version                                          OVSProofState
	}{
		{"unobserved platform", "", "", "second", declared.SwitchSHA256, "host-platform-unproven", OVSProofUnknown, OVSProofVerified},
		{"different platform", "debian", "12", "second", declared.SwitchSHA256, "host-platform-mismatch", OVSProofContradicted, OVSProofVerified},
		{"same listener", "ubuntu", "24.04", "first", declared.SwitchSHA256, "daemon-peer-not-independent", OVSProofContradicted, OVSProofVerified},
		{"changed running build", "ubuntu", "24.04", "second", strings.Repeat("e", 64), "running-build-digest-mismatch", OVSProofContradicted, OVSProofContradicted},
	} {
		t.Run(caseTest.name, func(t *testing.T) {
			input := original
			input.Switch.ProcessIdentity, input.Switch.ExecutableSHA256 = caseTest.identity, caseTest.digest
			got := bindOVSDeclaration(input, declared, caseTest.distribution, caseTest.release, now)
			if got.Package.State != caseTest.pkg || got.Package.Reason != caseTest.reason || got.Package.Source != "" ||
				got.Switch.VersionState != caseTest.version || got.Switch.ExecutableSHA256 != caseTest.digest ||
				got.Database.Version != declared.Version {
				t.Fatalf("lost independent proof or exposed an unproven source: %+v", got)
			}
		})
	}
}

func TestOVSLifecycleHostOSRelease(t *testing.T) {
	id, release := parseOVSOSRelease([]byte("# vendor\nID=rocky\nNAME=\"Rocky Linux\"\nVERSION_ID='9.5'\n"))
	if id != "rocky" || release != "9.5" {
		t.Fatalf("unexpected platform: %q / %q", id, release)
	}
	for _, raw := range []string{
		"ID=rocky\n",
		"ID=rocky\nVERSION_ID=$(missing)\n",
		"VERSION_ID=9.5\nID=\"rhel\"\nID='rocky'\n",
		"VERSION_ID=\"9.\"'5'\nID=rocky\n",
	} {
		if id, release := parseOVSOSRelease([]byte(raw)); id != "" || release != "" {
			t.Fatalf("ambiguous platform qualified: %q / %q", id, release)
		}
	}
}

func TestOVSLifecycleOptionsAndBoundedAdmission(t *testing.T) {
	good := OVSLifecycleOptions{
		Database: OVSDaemonEndpoint{Socket: "/run/ovs/db.sock", Executable: "/usr/sbin/ovsdb-server"},
		Switch:   OVSDaemonEndpoint{Socket: "/run/ovs/vswitchd.sock", Executable: "/usr/sbin/ovs-vswitchd"},
	}
	for _, edit := range []func(*OVSLifecycleOptions){
		func(o *OVSLifecycleOptions) { o.Database.Socket = "@arbitrary" },
		func(o *OVSLifecycleOptions) { o.Database.Socket = o.Switch.Socket },
		func(o *OVSLifecycleOptions) { o.Database.Socket = "/run/" + strings.Repeat("s", 104) },
		func(o *OVSLifecycleOptions) { o.Database.Executable = "/usr/bin/../sbin/ovsdb-server" },
		func(o *OVSLifecycleOptions) { o.Manifest = "/etc/ovs.json" },
		func(o *OVSLifecycleOptions) { o.ManifestSHA256 = strings.Repeat("a", 64) },
	} {
		bad := good
		edit(&bad)
		if source, err := NewOVSLifecycleObserver(bad); source != nil || err != ErrOVSLifecycleOptions {
			t.Fatal("untrusted options accepted")
		}
	}
	source, err := NewOVSLifecycleObserver(good)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := source.Observe(ctx); got.Package.State != OVSProofUnknown || got.Database.Reason != "observation-interrupted" {
		t.Fatalf("cancelled collection unexpectedly ran: %+v", got)
	}
	source.active <- struct{}{}
	if got := source.Observe(context.Background()); got.Package.State != OVSProofUnknown || got.Database.Reason != "observation-busy" {
		t.Fatalf("overlapping collection unexpectedly ran: %+v", got)
	}
	<-source.active
}
