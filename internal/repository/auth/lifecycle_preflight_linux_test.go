//go:build linux

package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

type lifecycleCommandMonitor lifecycle.OVSDBObservation

func (m lifecycleCommandMonitor) ReadLifecycleOVSDB() lifecycle.OVSDBObservation {
	result := lifecycle.OVSDBObservation(m)
	result.ObservedAt = time.Now().UTC()
	return result
}

type lifecycleCommandNative struct {
	view             runtimehost.OVSLifecycleEvidence
	archiveSetDigest string
	calls            int
	onVisit          func()
}

func (n *lifecycleCommandNative) Observe(context.Context) runtimehost.OVSLifecycleEvidence {
	n.calls++
	if n.onVisit != nil {
		n.onVisit()
	}
	result := n.view
	result.Database.ObservedAt = time.Now().UTC()
	result.Switch.ObservedAt = result.Database.ObservedAt
	result.Package.ObservedAt = result.Database.ObservedAt
	return result
}

func fixtureLifecycleCommand(t *testing.T, r *Repository) *lifecycleCommandNative {
	t.Helper()
	digest := func(n int) string { return fmt.Sprintf("%064x", n) }
	platform := lifecycle.Platform{Distribution: "ubuntu", Release: "24.04", Architecture: "amd64"}
	old := lifecycle.Build{
		Source: lifecycle.SourceDEB, Version: "3.3.0", PackageRelease: "3.3.0-1ubuntu3.2",
		ManifestSHA256: digest(1), SchemaSHA256: digest(2), DatabaseSHA256: digest(3), SwitchSHA256: digest(4),
	}
	next := lifecycle.Build{
		Source: lifecycle.SourceDEB, Version: "3.3.9", PackageRelease: "3.3.9-0ubuntu0.24.04.1",
		ManifestSHA256: digest(5), SchemaSHA256: digest(6), DatabaseSHA256: digest(7), SwitchSHA256: digest(8),
	}
	mon := lifecycleCommandMonitor{
		Proof: lifecycle.Proof{State: lifecycle.ProofVerified}, GenerationID: repository.NewID(), RootUUID: repository.NewID(),
		SchemaSHA256: old.SchemaSHA256, ProcessIdentity: digest(9), MonitorLossEpoch: 1,
	}
	native := &lifecycleCommandNative{view: runtimehost.OVSLifecycleEvidence{
		Database: runtimehost.OVSDaemonEvidence{
			State: runtimehost.OVSProofVerified, VersionState: runtimehost.OVSProofVerified,
			Version: old.Version, ProcessIdentity: mon.ProcessIdentity, ExecutableSHA256: old.DatabaseSHA256,
		},
		Switch: runtimehost.OVSDaemonEvidence{
			State: runtimehost.OVSProofVerified, VersionState: runtimehost.OVSProofVerified,
			Version: old.Version, ProcessIdentity: digest(10), ExecutableSHA256: old.SwitchSHA256,
		},
		Package: runtimehost.OVSPackageEvidence{
			State: runtimehost.OVSProofVerified, Distribution: platform.Distribution, Release: platform.Release,
			Architecture: platform.Architecture, Source: string(old.Source), Version: old.Version, PackageRelease: old.PackageRelease,
			ManifestSHA256: old.ManifestSHA256, DeclaredSchemaSHA256: old.SchemaSHA256,
			DatabaseSHA256: old.DatabaseSHA256, SwitchSHA256: old.SwitchSHA256,
		},
	}}
	raw, err := json.Marshal(map[string]any{
		"format": "ovs-webui.lifecycle-review.v1", "expected_generation_id": mon.GenerationID,
		"explicit_major": false, "platform": platform, "from": old, "to": next,
		"rollback": lifecycle.RollbackDeclaration{Packages: lifecycle.RollbackSupported,
			NativeConfiguration: lifecycle.RollbackSupported, ManagementPath: lifecycle.RollbackSupported},
	})
	if err != nil {
		t.Fatal(err)
	}
	review, err := lifecycle.ParseReviewedTransition(raw, fmt.Sprintf("%x", sha256.Sum256(raw)))
	if err != nil {
		t.Fatal(err)
	}
	recovery := func(_ context.Context, scope lifecycle.RecoveryEvidenceScope) lifecycle.RecoveryEvidence {
		if native.archiveSetDigest == "" {
			return lifecycle.RecoveryEvidence{}
		}
		proof := lifecycle.Proof{State: lifecycle.ProofVerified, ObservedAt: time.Now().UTC()}
		target := lifecycle.BoundObservation{Proof: proof, Value: scope.TargetManifestSHA256}
		pair := lifecycle.DurablePairIdentity{PairID: "2c0c5481-3341-4afa-b94d-2cb1c8353879", ManifestSHA256: digest(60)}
		return lifecycle.RecoveryEvidence{
			TargetArtifacts: target, TransitionArchives: target, TransitionArchiveSetSHA256: native.archiveSetDigest,
			PairIntegrity: lifecycle.PairIntegrityObservation{Proof: proof, DurablePairIdentity: pair},
			PairUse: lifecycle.PairUseObservation{Proof: proof, DurablePairIdentity: pair,
				GenerationID: scope.GenerationID, SchemaSHA256: scope.SchemaSHA256, RootUUID: scope.RootUUID},
		}
	}
	view := lifecycle.NewPreflightObserver(nil, native, mon, recovery)
	view.WithReviewedTransition(func(context.Context) *lifecycle.ReviewedTransition { return review })
	view.WithInstalledPackageObserver(func(context.Context, lifecycle.Platform, lifecycle.Build) lifecycle.BoundObservation {
		return lifecycle.BoundObservation{Proof: lifecycle.Proof{
			State: lifecycle.ProofVerified, ObservedAt: time.Now().UTC(),
		}, Value: strings.Repeat("b", 64)}
	})
	r.WithLifecycleObservation(view)
	return native
}

func TestLifecyclePreflightCommitsOriginalReportAndReplaysWithoutSampling(t *testing.T) {
	r, _ := fixture(t)
	native := fixtureLifecycleCommand(t, r)
	in := request(t, r, "POST", "/ovs-lifecycle/preflights", map[string]any{}, "")
	ordinary := login(t, r, "admin", false)
	_, err := r.ExecuteAuth(t.Context(), ordinary.Grant, in)
	wantCode(t, err, "REAUTHENTICATION_REQUIRED")
	admin := login(t, r, "admin", true)
	stale := in
	stale.Epoch = repository.NewID()
	_, err = r.ExecuteAuth(t.Context(), admin.Grant, stale)
	wantCode(t, err, "REQUEST_EPOCH_CHANGED")
	foreignInput := request(t, r, "POST", "/ovs-lifecycle/preflights", map[string]any{"target": "untrusted"}, "")
	if _, err = r.ExecuteAuth(t.Context(), admin.Grant, foreignInput); err == nil || native.calls != 0 {
		t.Fatal("invalid credentials, epoch or target reached native observation")
	}

	got, err := r.ExecuteAuth(t.Context(), admin.Grant, in)
	if err != nil || got.Status != 202 || got.Receipt.State != "completed" || got.Receipt.Job == nil || native.calls != 1 {
		t.Fatalf("read-only assessment did not commit one terminal job: %+v %v", got, err)
	}
	jobpath := "/jobs/" + got.Receipt.Job.ID
	details := read(t, r, admin, jobpath)
	status, ok := details["lifecycle_preflight"].(map[string]any)
	if !ok || status["state"] != "unknown" || details["state"] != "succeeded" ||
		details["dispatch_state"] != "not-started" || details["lifecycle_inspection"] != nil {
		t.Fatalf("assessment was promoted to an operation or omitted: %+v", details)
	}
	encoded, _ := json.Marshal(details)
	if strings.Contains(string(encoded), strings.Repeat("b", 64)) {
		t.Fatal("the installed package-state hash was disclosed")
	}
	r.WithLifecycleObservation(nil)
	if err := r.InitializeEvidence(t.Context()); err != nil {
		t.Fatal(err)
	}
	replay, err := r.ExecuteAuth(t.Context(), admin.Grant, in)
	if err != nil || !replay.Replayed || replay.Receipt.Job == nil || *replay.Receipt.Job != *got.Receipt.Job ||
		replay.Receipt.CorrelationID != got.Receipt.CorrelationID || native.calls != 1 {
		t.Fatalf("replay replaced the historical assessment: %+v %v", replay, err)
	}
	_, err = r.ExecuteAuth(t.Context(), ordinary.Grant, in)
	wantCode(t, err, "REAUTHENTICATION_REQUIRED")
	if err := r.store.Read(t.Context(), func(ctx context.Context, db *sql.Conn) error {
		var audits int
		query := "SELECT count(*) FROM evidence_records WHERE collection='audit' AND job_id=? AND json_extract(document,'$.operation')=?"
		if err := db.QueryRowContext(ctx, query, got.Receipt.Job.ID, lifecycle.InspectionOperation).Scan(&audits); err != nil {
			return err
		}
		if audits != 1 {
			t.Errorf("the source job has %d assessment audits", audits)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestLifecyclePreflightRevokedDuringObservationCommitsNothing(t *testing.T) {
	r, _ := fixture(t)
	native := fixtureLifecycleCommand(t, r)
	admin := login(t, r, "admin", true)
	in := request(t, r, "POST", "/ovs-lifecycle/preflights", map[string]any{}, "")
	native.onVisit = func() {
		if err := r.RevokeAuth(t.Context(), admin.Grant); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.ExecuteAuth(t.Context(), admin.Grant, in); err == nil || native.calls != 1 {
		t.Fatal("revoked authority committed an original assessment")
	}
	if err := r.store.Read(t.Context(), func(ctx context.Context, db *sql.Conn) error {
		var jobs, receipts int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM evidence_jobs WHERE operation=?", lifecycle.InspectionOperation).Scan(&jobs); err != nil {
			return err
		}
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM api_receipts WHERE request_id=?", in.RequestID).Scan(&receipts); err != nil {
			return err
		}
		if jobs != 0 || receipts != 0 {
			t.Errorf("revoked observation committed %d jobs and %d receipts", jobs, receipts)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestLifecyclePreflightReceiptDoesNotRecoverAChangedJobBinding(t *testing.T) {
	r, _ := fixture(t)
	native := fixtureLifecycleCommand(t, r)
	admin := login(t, r, "admin", true)
	in := request(t, r, "POST", "/ovs-lifecycle/preflights", map[string]any{}, "")
	out, err := r.ExecuteAuth(t.Context(), admin.Grant, in)
	if err != nil {
		t.Fatal(err)
	}
	path := "/requests/" + in.RequestID + "?domain=management&epoch=" + in.Epoch
	if got := read(t, r, admin, path); got["correlation_id"] != out.Receipt.CorrelationID {
		t.Fatalf("historical query did not return the original receipt: %+v", got)
	}

	altered := out.Receipt
	altered.CorrelationID = repository.NewID()
	raw, err := json.Marshal(altered)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.Write(t.Context(), func(ctx context.Context, db *sql.Tx) error {
		_, err := db.ExecContext(ctx, "UPDATE api_receipts SET receipt=? WHERE request_id=?", raw, in.RequestID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ExecuteAuth(t.Context(), admin.Grant, in); err == nil {
		t.Fatal("the repeated preflight accepted a different persisted correlation")
	} else {
		wantCode(t, err, "LIFECYCLE_PREFLIGHT_EVIDENCE_INVALID")
	}
	if _, err := r.ReadAuth(t.Context(), admin.Grant, authn.Query{Method: "GET", URI: "/api/v1" + path}); err == nil {
		t.Fatal("the recovery lookup accepted a different persisted correlation")
	} else {
		wantCode(t, err, "LIFECYCLE_PREFLIGHT_EVIDENCE_INVALID")
	}
	if native.calls != 1 {
		t.Fatalf("a read-only recovery sampled the native host %d times", native.calls)
	}
}

func TestOVSLifecycleRecheckBindsOriginalReceiptAndFreshInputs(t *testing.T) {
	r, _ := fixture(t)
	native := fixtureLifecycleCommand(t, r)
	native.archiveSetDigest = strings.Repeat("c", 64)
	admin := login(t, r, "admin", true)
	original := request(t, r, "POST", "/ovs-lifecycle/preflights", map[string]any{}, "")
	initial, err := r.ExecuteAuth(t.Context(), admin.Grant, original)
	if err != nil || initial.Receipt.Job == nil {
		t.Fatalf("original assessment could not be recorded: %v", err)
	}
	path := "/ovs-lifecycle/preflights/" + initial.Receipt.Job.ID + "/rechecks"
	createUser(t, r, admin, "other-lifecycle-owner", roleID(t, r, admin, "NetworkAdmin"))
	other := login(t, r, "other-lifecycle-owner", true)
	foreign := request(t, r, "POST", path, map[string]any{}, "")
	_, err = r.ExecuteAuth(t.Context(), other.Grant, foreign)
	wantCode(t, err, "NOT_FOUND")
	if native.calls != 1 {
		t.Fatal("another owner reached native observation")
	}

	recheck := func(state, reason string) (authn.Command, string) {
		t.Helper()
		compare := request(t, r, "POST", path, map[string]any{}, "")
		out, err := r.ExecuteAuth(t.Context(), admin.Grant, compare)
		if err != nil || out.Status != 202 || out.Receipt.Job == nil || out.Receipt.Job.ID == initial.Receipt.Job.ID {
			t.Fatalf("recheck did not record its own read-only Job: %v", err)
		}
		details := read(t, r, admin, "/jobs/"+out.Receipt.Job.ID)
		assessment, ok := details["lifecycle_preflight"].(map[string]any)
		if !ok {
			t.Fatal("recheck assessment missing")
		}
		comparison, ok := assessment["comparison"].(map[string]any)
		if !ok || comparison["original_job_id"] != initial.Receipt.Job.ID ||
			comparison["state"] != state || comparison["reason"] != reason ||
			details["dispatch_state"] != "not-started" || details["operation"] != lifecycle.RecheckOperation {
			t.Fatalf("incorrect read-only comparison: %+v", details)
		}
		wire, _ := json.Marshal(details)
		if strings.Contains(string(wire), strings.Repeat("c", 64)) ||
			strings.Contains(string(wire), strings.Repeat("b", 64)) || strings.Contains(string(wire), "plan_sha256") {
			t.Fatal("comparison disclosed private material")
		}
		return compare, out.Receipt.Job.ID
	}

	prior, recheckJob := recheck("unchanged", "recorded-inputs-match")
	native.archiveSetDigest = strings.Repeat("d", 64)
	recheck("changed", "stage-materials-changed")
	native.archiveSetDigest = strings.Repeat("c", 64)
	originalProcess := native.view.Switch.ProcessIdentity
	native.view.Switch.ProcessIdentity = strings.Repeat("e", 64)
	recheck("changed", "inspection-scope-changed")
	native.view.Switch.ProcessIdentity = originalProcess
	native.archiveSetDigest = ""
	recheck("unproven", "staged-inputs-unproven")

	if err := r.store.Read(t.Context(), func(ctx context.Context, conn *sql.Conn) error {
		var n int
		err := conn.QueryRowContext(ctx, "SELECT count(*) FROM evidence_records WHERE collection='audit' AND job_id=?", recheckJob).Scan(&n)
		if err == nil && n != 1 {
			t.Fatalf("expected one comparison audit, found %d", n)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	native.onVisit = func() {
		// Retire the original receipt between sampling and committing the new
		// Job. It must be checked again under the writer before admission.
		if err := r.store.Write(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "DELETE FROM api_receipts WHERE request_id=?", original.RequestID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	untrusted := request(t, r, "POST", path, map[string]any{}, "")
	_, err = r.ExecuteAuth(t.Context(), admin.Grant, untrusted)
	wantCode(t, err, "LIFECYCLE_PREFLIGHT_EVIDENCE_INVALID")
	beforeReplay := native.calls
	r.WithLifecycleObservation(nil)
	if err := r.InitializeEvidence(t.Context()); err != nil {
		t.Fatal(err)
	}
	replay, err := r.ExecuteAuth(t.Context(), admin.Grant, prior)
	if err != nil || !replay.Replayed || replay.Receipt.Job == nil || replay.Receipt.Job.ID != recheckJob || native.calls != beforeReplay {
		t.Fatalf("saved comparison could not be recovered without sampling: %v", err)
	}
	receiptPath := "/requests/" + prior.RequestID + "?domain=management&epoch=" + prior.Epoch
	if details := read(t, r, admin, receiptPath); details["correlation_id"] != replay.Receipt.CorrelationID {
		t.Fatal("the original comparison receipt was not linked")
	}
}
