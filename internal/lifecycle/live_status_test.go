package lifecycle

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestLifecycleStatusKeepsProcessAndPackageEvidenceSeparate(t *testing.T) {
	o, _, native, binding, _ := preflightObserverFixture(t)
	o.recovery = func(context.Context, RecoveryEvidenceScope) RecoveryEvidence {
		t.Fatal("a status read acquired recovery evidence for an upgrade")
		return RecoveryEvidence{}
	}
	report := o.Status(t.Context())
	if report.Database.Identity != ProofVerified || report.Binding.Generation != binding.GenerationID ||
		report.Package.State != ProofVerified || report.Package.Version != native.Package.Version {
		t.Fatalf("qualified current installation was lost: %+v", report)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{native.Database.ProcessIdentity, native.Database.ExecutableSHA256, native.Package.ManifestSHA256, binding.RootUUID} {
		if private != "" && strings.Contains(string(encoded), private) {
			t.Fatal("public status disclosed private native or manifest identity")
		}
	}

	untied := binding
	untied.ProcessIdentity = episodeDigest(101)
	o.ovsdb = &lifecycleMonitorFixture{observations: [2]OVSDBObservation{untied, untied}}
	report = o.Status(t.Context())
	if report.Database.Identity != ProofVerified || report.Binding.State != ProofUnknown ||
		report.Binding.Generation != "" || report.Package.State != ProofUnknown || report.Package.Version != "" {
		t.Fatalf("unbound install evidence leaked into current scope: %+v", report)
	}

	binding.SchemaSHA256 = episodeDigest(102)
	o.ovsdb = &lifecycleMonitorFixture{observations: [2]OVSDBObservation{binding, binding}}
	report = o.Status(t.Context())
	if report.Binding.State != ProofVerified || report.Package.State != ProofContradicted || report.Package.Version != "" {
		t.Fatalf("contradictory schema was treated as qualified: %+v", report)
	}
}
