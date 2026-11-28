package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func transitionPin(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func reviewedTransitionFixture(t *testing.T) ([]byte, Declaration) {
	t.Helper()
	row, intent, _ := reviewedFixture()
	raw, err := json.Marshal(reviewedTransitionDocument{
		Format: "ovs-webui.lifecycle-review.v1", ExpectedGeneration: intent.ExpectedGenerationID,
		ExplicitMajor: &intent.ExplicitMajor, Platform: row.Platform, From: row.From, To: row.To, Rollback: row.Rollback,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw, row
}

func TestReviewedTransitionRequiresExactPinnedTypedRootDocument(t *testing.T) {
	raw, row := reviewedTransitionFixture(t)
	pin := transitionPin(raw)
	plan, err := ParseReviewedTransition(raw, pin)
	if err != nil || plan.intent.TargetManifestSHA256 != row.To.ManifestSHA256 ||
		plan.plan.ReviewSHA256 != pin || plan.intent.ExpectedGenerationID != fixtureGeneration {
		t.Fatalf("exact declared target or root approval was lost: %v", err)
	}
	if _, err := ParseReviewedTransition(raw, episodeDigest(202)); !errors.Is(err, ErrInvalidReview) {
		t.Fatal("unapproved digest accepted")
	}
	for name, invalid := range map[string]string{
		"duplicate field":         strings.Replace(string(raw), `"explicit_major":`, `"explicit_major":false,"explicit_major":`, 1),
		"duplicate nested field":  strings.Replace(string(raw), `"manifest_sha256":`, `"manifest_sha256":"unexpected","manifest_sha256":`, 1),
		"case mismatch":           strings.Replace(string(raw), `"manifest_sha256":`, `"Manifest_SHA256":`, 1),
		"file path":               strings.Replace(string(raw), `"format":`, `"path":"/tmp/browser.deb","format":`, 1),
		"missing explicit review": strings.Replace(string(raw), `"explicit_major":false,`, "", 1),
		"invalid generation":      strings.ReplaceAll(string(raw), fixtureGeneration, "current"),
		"trailing document":       string(raw) + "{}",
	} {
		t.Run(name, func(t *testing.T) {
			data := []byte(invalid)
			if invalid == string(raw) {
				t.Fatal("invalid fixture was not modified")
			}
			if _, err := ParseReviewedTransition(data, transitionPin(data)); !errors.Is(err, ErrInvalidReview) {
				t.Fatalf("invalid reviewed document accepted: %v", err)
			}
		})
	}
}

func TestLifecycleStatusProjectsReviewedChecksWithoutInferringRecovery(t *testing.T) {
	raw, row := reviewedTransitionFixture(t)
	plan, err := ParseReviewedTransition(raw, transitionPin(raw))
	if err != nil {
		t.Fatal(err)
	}
	o, _, native, binding, _ := preflightObserverFixture(t)
	o.WithReviewedTransition(func(context.Context) *ReviewedTransition { return plan })
	status := o.Status(t.Context())
	preflight := status.Preflight
	if status.Binding.Generation != binding.GenerationID || preflight == nil ||
		preflight.State != Unknown || preflight.Reason != "required-evidence-unproven" ||
		preflight.TargetVersion != row.To.Version || preflight.ExpectedGeneration != binding.GenerationID ||
		preflight.Rollback == nil || preflight.Rollback.Declared != RollbackSupported || preflight.Rollback.Effective != RollbackUnknown {
		t.Fatalf("review or unknown recovery evidence was misrepresented: %+v", preflight)
	}
	checks := make(map[string]ProofState)
	for _, check := range preflight.Checks {
		checks[check.Key] = check.State
	}
	if len(checks) != 10 || checks["instance-generation"] != ProofVerified || checks["ovs-vswitchd"] != ProofVerified ||
		checks["target-artifacts"] != ProofUnknown || checks["management-backup-pair"] != ProofUnknown {
		t.Fatalf("unexpected reviewed checks: %+v", checks)
	}
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{row.To.ManifestSHA256, native.Database.ProcessIdentity, native.Database.ExecutableSHA256, binding.RootUUID} {
		if strings.Contains(string(encoded), private) {
			t.Fatal("public preflight disclosed a private file or native identity digest")
		}
	}
	plan = nil
	o.ovsdb = &lifecycleMonitorFixture{observations: [2]OVSDBObservation{binding, binding}}
	status = o.Status(t.Context())
	if status.Preflight == nil || status.Preflight.Reason != "reviewed-transition-unavailable" ||
		status.Preflight.TargetVersion != "" || len(status.Preflight.Checks) != 0 || status.Binding.Generation != binding.GenerationID {
		t.Fatalf("withdrawn review retained stale detail or masked the passive binding: %+v", status)
	}
}
