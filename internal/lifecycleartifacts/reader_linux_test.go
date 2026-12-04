//go:build linux

package lifecycleartifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestNoblePackageSchemaUsesLiveSerialization(t *testing.T) {
	packaged := []byte(`{"name":"Open_vSwitch","tables":{"Port":{"columns":{
		"optional":{"type":{"key":{"type":"string","enum":["set",["z","a"]]},"min":0,"max":1}},
		"count":{"type":{"key":{"type":"integer"},"min":1,"max":1}},
		"bridge":{"type":{"key":{"type":"uuid","refTable":"Bridge","refType":"strong"},"min":1,"max":1}},
		"trunks":{"type":{"key":"integer","min":0,"max":4}}
	}}}}`)
	wire := []byte(`{"name":"Open_vSwitch","tables":{"Port":{"columns":{
		"optional":{"type":{"key":{"type":"string","enum":["set",["a","z"]]},"min":0}},
		"count":{"type":"integer"},
		"bridge":{"type":{"key":{"type":"uuid","refTable":"Bridge"}}},
		"trunks":{"type":{"key":"integer","min":0,"max":4}}
	}}}}`)
	if got, want := packagedSchemaDigest(packaged), inventory.Digest(decodeNobleSchema(wire)); got != want {
		t.Fatalf("packaged schema digest %s does not match native representation %s", got, want)
	}
	changed := strings.Replace(string(packaged), `"max":4`, `"max":5`, 1)
	if packagedSchemaDigest([]byte(changed)) == packagedSchemaDigest(packaged) {
		t.Fatal("a non-default cardinality changed without a new digest")
	}
}

func TestNativeReviewedNoblePackagePair(t *testing.T) {
	source := os.Getenv("OVS_WEBUI_CI_NOBLE_PACKAGE_SOURCE")
	if source == "" || os.Geteuid() != 0 || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("requires the opted-in disposable native Noble CI")
	}
	live := os.Getenv("OVS_WEBUI_CI_NOBLE_LIVE_SCHEMAS")
	if !filepath.IsAbs(live) {
		t.Fatal("the native handoff's private live schemas are required")
	}
	ctx := t.Context()
	root := t.TempDir()
	pins := nobleBuilds[runtime.GOARCH]
	builds := [2]lifecycle.Build{}
	for i, stage := range []string{"prior", "candidate"} {
		slot := filepath.Join(root, stage)
		if err := os.Mkdir(slot, 0700); err != nil {
			t.Fatal(err)
		}
		schema := []pinnedFile{priorSchema, targetSchema}[i]
		pin := pins[i]
		for _, file := range []pinnedFile{pin.common, pin.network, pin.python, schema} {
			raw, err := os.ReadFile(filepath.Join(source, stage, file.name))
			if err != nil || int64(len(raw)) != file.size {
				t.Fatalf("fixture missing %s/%s: %v", stage, file.name, err)
			}
			if err := os.WriteFile(filepath.Join(slot, file.name), raw, 0600); err != nil {
				t.Fatal(err)
			}
			if file == schema {
				builds[i].SchemaSHA256 = observedSchemaDigest(t, live, stage)
				if projected := packagedSchemaDigest(raw); projected != builds[i].SchemaSHA256 {
					t.Fatalf("%s package projection %s differs from live get_schema digest %s", stage, projected, builds[i].SchemaSHA256)
				}
				t.Logf("%s exact get_schema digest %s", stage, builds[i].SchemaSHA256)
			}
		}
		builds[i].Source = lifecycle.SourceDEB
		builds[i].Version, _, _ = strings.Cut(pin.release, "-")
		builds[i].PackageRelease = pin.release
		builds[i].ManifestSHA256 = pin.network.hash // synthetic review identity
		builds[i].DatabaseSHA256, builds[i].SwitchSHA256 = pin.database, pin.switching
	}
	if builds[0].SchemaSHA256 == builds[1].SchemaSHA256 ||
		observedSchemaDigest(t, live, "restored") != builds[0].SchemaSHA256 {
		t.Fatal("candidate and restored live schemas do not prove the distinct reviewed schema pair")
	}
	scope := lifecycle.RecoveryEvidenceScope{
		GenerationID: repository.NewID(), RootUUID: repository.NewID(),
		SchemaSHA256: builds[0].SchemaSHA256, TargetManifestSHA256: builds[1].ManifestSHA256,
	}
	review := func(pair [2]lifecycle.Build) *lifecycle.ReviewedTransition {
		t.Helper()
		data, err := json.Marshal(map[string]any{
			"format": "ovs-webui.lifecycle-review.v1", "explicit_major": false,
			"expected_generation_id": scope.GenerationID,
			"platform":               lifecycle.Platform{Distribution: "ubuntu", Release: "24.04", Architecture: runtime.GOARCH},
			"from":                   pair[0], "to": pair[1], "rollback": lifecycle.RollbackDeclaration{
				Packages: lifecycle.RollbackSupported, NativeConfiguration: lifecycle.RollbackPartial, ManagementPath: lifecycle.RollbackUnsupported,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		out, err := lifecycle.ParseReviewedTransition(data, hex.EncodeToString(digest[:]))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	wrong := builds
	wrong[1].SchemaSHA256 = strings.Repeat("f", 64)
	if _, err := Open(ctx, root, review(wrong)); err == nil {
		t.Fatal("approved package set matched a different target schema")
	}
	reader, err := Open(ctx, root, review(builds))
	if err != nil {
		t.Fatal(err)
	}
	verified := reader(ctx, scope)
	if verified.TargetArtifacts.State != lifecycle.ProofVerified || verified.TargetArtifacts.Value != builds[1].ManifestSHA256 {
		t.Fatal("approved package input pair was not verified")
	}
	if verified.TransitionArchives.State != lifecycle.ProofVerified || verified.TransitionArchives.Value != builds[1].ManifestSHA256 ||
		verified.TransitionArchiveSetSHA256 != nobleArchiveSetSHA256(runtime.GOARCH, nobleBuilds[runtime.GOARCH]) {
		t.Fatal("the approved three-package upgrade and rollback archives were not verified")
	}
	if verified.PreviousPackages.State == lifecycle.ProofVerified {
		t.Fatal("retained package inputs were misreported as verified package recovery")
	}
	moved := scope
	moved.GenerationID = repository.NewID()
	if other := reader(ctx, moved); other.TargetArtifacts.State == lifecycle.ProofVerified ||
		other.TransitionArchives.State == lifecycle.ProofVerified {
		t.Fatal("package evidence was reused across generations")
	}
	python := filepath.Join(root, "candidate", pins[1].python.name)
	if err := os.Rename(python, python+".removed"); err != nil {
		t.Fatal(err)
	}
	if proof := reader(ctx, scope); proof.TargetArtifacts.State != lifecycle.ProofVerified ||
		proof.TransitionArchives.State != lifecycle.ProofUnknown {
		t.Fatal("only the full archive-set proof should expire when Python tooling is missing")
	}
	olderReader, err := Open(ctx, root, review(builds))
	if err != nil {
		t.Fatal("the existing two-package input is still supported:", err)
	}
	if proof := olderReader(ctx, scope); proof.TargetArtifacts.State != lifecycle.ProofVerified ||
		proof.TransitionArchives.State != lifecycle.ProofUnknown {
		t.Fatal("the two-package input was promoted to full archive evidence")
	}
	if err := os.Rename(python+".removed", python); err != nil {
		t.Fatal(err)
	}
	if proof := olderReader(ctx, scope); proof.TransitionArchives.State != lifecycle.ProofUnknown || proof.TransitionArchiveSetSHA256 != "" {
		t.Fatal("restaging a package at runtime must not record a new proof")
	}
	reader, err = Open(ctx, root, review(builds))
	if err != nil || reader(ctx, scope).TransitionArchives.State != lifecycle.ProofVerified {
		t.Fatal("fresh verification did not recover exact archive evidence:", err)
	}

	target := filepath.Join(root, "candidate", pins[1].common.name)
	wire, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(target, target+".replaced"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, wire, 0600); err != nil {
		t.Fatal(err)
	}
	if proof := reader(ctx, scope); proof.TargetArtifacts.State == lifecycle.ProofVerified ||
		proof.TransitionArchives.State == lifecycle.ProofVerified {
		t.Fatal("replaced artifact reused startup proof")
	}
}

func observedSchemaDigest(t *testing.T, root, role string) string {
	t.Helper()
	observed := filepath.Join(root, role+".json")
	info, err := os.Lstat(observed)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0400 || info.Size() > 512<<10 {
		t.Fatalf("private live schema %s unavailable: %v", role, err)
	}
	raw, err := os.ReadFile(observed)
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		ID     string
		Result json.RawMessage
	}
	if err := json.Unmarshal(raw, &reply); err != nil || reply.ID != "fixture" {
		t.Fatalf("private live schema envelope %s differs: %v", role, err)
	}
	schema := decodeNobleSchema(reply.Result)
	if schema == nil {
		t.Fatalf("live schema %s has invalid framing", role)
	}
	return inventory.Digest(schema)
}
