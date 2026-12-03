//go:build linux

package fieldexecution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/lifecyclebackup"
	"github.com/sampsonlor/ovs-webui/internal/provider/ovsdb"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	registry "github.com/sampsonlor/ovs-webui/internal/repository/inventory"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

func TestNativeLifecyclePreflight(t *testing.T) {
	if os.Getenv("OVS_LIFECYCLE_NATIVE_TEST") != "1" {
		t.Skip("requires an explicitly enabled isolated native OVS fixture")
	}
	selfNS, err := os.Stat("/proc/self/ns/net")
	must(t, err)
	hostNS, err := os.Stat("/proc/1/ns/net")
	must(t, err)
	if os.Getenv("OVS_EXECUTION_NATIVE_TEST") != "1" || os.Geteuid() != 0 || os.SameFile(selfNS, hostNS) {
		t.Fatal("root and an isolated Linux network namespace are required")
	}
	t.Setenv("OVS_MIRROR_NATIVE_TEST", "")
	f := newFixture(t)

	// Use an independent persisted production monitor with a direct connection.
	// The field fixture's ordinary monitor intentionally reaches OVS via a relay.
	dir := filepath.Join(f.root, "lifecycle-manager")
	must(t, os.Mkdir(dir, 0700))
	storeOptions := sqlite.Options{
		Path: filepath.Join(dir, "manager.db"), Kind: repository.Manager, SoftwareVersion: "native-lifecycle-preflight-test",
	}
	ctx := t.Context()
	must(t, sqlite.Initialize(ctx, storeOptions))
	store, err := sqlite.Open(ctx, storeOptions)
	must(t, err)
	defer store.Close()
	identities, err := registry.New(store)
	must(t, err)
	inv := inventory.New(identities)
	provider, err := ovsdb.New(ovsdb.Options{Socket: f.dbSocket, DatabaseFile: f.conf, PeerUID: 0})
	must(t, err)
	monitorContext, stopMonitor := context.WithCancel(ctx)
	monitorDone := make(chan struct{})
	go func() { defer close(monitorDone); provider.Run(monitorContext, inv) }()
	defer func() { stopMonitor(); <-monitorDone }()

	database := nativeLifecycleExecutable(t, "ovsdb-server")
	switchd := nativeLifecycleExecutable(t, "ovs-vswitchd")
	options := runtimehost.OVSLifecycleOptions{
		Database: runtimehost.OVSDaemonEndpoint{Socket: f.dbSocket, Executable: database, PeerUID: 0},
		Switch:   runtimehost.OVSDaemonEndpoint{Socket: filepath.Join(f.root, "switch.ctl"), Executable: switchd, PeerUID: 0},
	}
	native, err := runtimehost.NewOVSLifecycleObserver(options)
	must(t, err)
	policy, err := lifecycle.NewPolicy(nil)
	must(t, err)
	preflight := lifecycle.NewPreflightObserver(policy, native, inv, func(context.Context, lifecycle.RecoveryEvidenceScope) lifecycle.RecoveryEvidence {
		t.Error("unreviewed stock build attempted to read recovery evidence")
		return lifecycle.RecoveryEvidence{}
	})

	var before lifecycle.OVSDBObservation
	waitFor(t, func() bool {
		before = inv.ReadLifecycleOVSDB()
		return before.State == lifecycle.ProofVerified
	})
	databaseDigest := nativeLifecycleExecutableDigest(t, database)
	switchDigest := nativeLifecycleExecutableDigest(t, switchd)
	databaseIdentity := nativeLifecyclePIDIdentity(t, f.pid("db"))
	switchIdentity := nativeLifecyclePIDIdentity(t, f.pid("switch"))
	if before.ProcessIdentity != databaseIdentity || databaseIdentity == switchIdentity || databaseDigest == switchDigest {
		t.Fatal("the inventory monitor and two distinct OVS process roles did not resolve to the owned daemons")
	}
	var schema map[string]any
	decoder := json.NewDecoder(strings.NewReader(f.run("ovsdb-client", "get-schema", "unix:"+f.dbSocket, "Open_vSwitch")))
	decoder.UseNumber()
	must(t, decoder.Decode(&schema))
	expectedSchema := inventory.Digest(schema)
	expectedRoot := strings.Trim(f.vs("get", "Open_vSwitch", ".", "_uuid"), `"`)
	topology := f.vs("get", "Open_vSwitch", ".", "bridges")
	if schema["name"] != "Open_vSwitch" || before.SchemaSHA256 != expectedSchema || before.RootUUID != expectedRoot {
		t.Fatal("the confirmed monitor did not report the actual native schema and root")
	}
	intent := lifecycle.Intent{
		ExpectedGenerationID: before.GenerationID, TargetManifestSHA256: strings.Repeat("f", 64),
	}

	t.Run("native_processes_and_live_schema_remain_observe_only", func(t *testing.T) {
		facts := native.Observe(t.Context())
		assertNativeLifecycleDaemon(t, facts.Database, databaseDigest, databaseIdentity)
		assertNativeLifecycleDaemon(t, facts.Switch, switchDigest, switchIdentity)
		if facts.Package.State != runtimehost.OVSProofUnknown || facts.Package.Source != "" {
			t.Fatalf("an unpinned local artifact claimed package provenance: %+v", facts.Package)
		}
		assertNativeLifecycleReadOnly(t, preflight.Check(t.Context(), intent), expectedSchema, before.GenerationID)
	})

	reviewed, review := nativeReviewedLifecycle(t, f, options, expectedSchema, databaseDigest, switchDigest)
	reviewedPolicy, err := lifecycle.NewPolicy([]lifecycle.Declaration{review})
	must(t, err)
	reviewedIntent := lifecycle.Intent{ExpectedGenerationID: before.GenerationID, TargetManifestSHA256: review.To.ManifestSHA256}
	var recoveryScopes []lifecycle.RecoveryEvidenceScope
	reviewedPreflight := lifecycle.NewPreflightObserver(reviewedPolicy, reviewed, inv,
		func(ctx context.Context, scope lifecycle.RecoveryEvidenceScope) lifecycle.RecoveryEvidence {
			must(t, ctx.Err())
			recoveryScopes = append(recoveryScopes, scope)
			// This native fixture has no target package, reviewed recovery
			// anchor or management-path backup to contribute.
			missing := lifecycle.Proof{State: lifecycle.ProofMissing, ObservedAt: time.Now().UTC()}
			return lifecycle.RecoveryEvidence{
				TargetArtifacts:     lifecycle.BoundObservation{Proof: missing},
				PairIntegrity:       lifecycle.PairIntegrityObservation{Proof: missing},
				PreviousPackages:    lifecycle.BoundObservation{Proof: missing},
				NativeConfiguration: lifecycle.NativeRecoveryObservation{Proof: missing},
				RecoverablePath:     lifecycle.BoundObservation{Proof: missing},
			}
		})

	t.Run("reviewed_native_source_never_substitutes_for_target_or_recovery_evidence", func(t *testing.T) {
		original := nativeLifecycleConfiguration(f)
		defer func() {
			if nativeLifecycleConfiguration(f) != original {
				t.Fatal("read-only preflight changed the owned OVS configuration or next_cfg")
			}
		}()
		unknownTarget := reviewedPreflight.Check(t.Context(), intent)
		assertReviewedLifecycleSource(t, unknownTarget, review, before)
		if unknownTarget.Assessment.State != lifecycle.Unknown || unknownTarget.Assessment.Reason != "transition-not-reviewed" ||
			unknownTarget.Assessment.Rollback != lifecycle.RollbackUnknown || len(recoveryScopes) != 0 {
			t.Fatalf("a different target qualified for recovery: %+v", unknownTarget)
		}

		stale := reviewedIntent
		stale.ExpectedGenerationID = repository.NewID()
		wrongGeneration := reviewedPreflight.Check(t.Context(), stale)
		assertReviewedLifecycleSource(t, wrongGeneration, review, before)
		if wrongGeneration.Assessment.State != lifecycle.Missing || len(recoveryScopes) != 0 {
			t.Fatalf("a different generation qualified for recovery: %+v", wrongGeneration)
		}
		assertNativeLifecycleCheck(t, wrongGeneration, "instance-generation", lifecycle.ProofContradicted)

		missing := reviewedPreflight.Check(t.Context(), reviewedIntent)
		assertReviewedLifecycleSource(t, missing, review, before)
		if missing.Assessment.State != lifecycle.Missing || missing.Assessment.Reason != "required-evidence-failed" ||
			missing.Assessment.ReviewSHA256 != review.ReviewSHA256 || missing.Assessment.ProviderRollback != lifecycle.RollbackSupported ||
			missing.Assessment.Rollback == lifecycle.RollbackSupported || missing.DurablePair != (lifecycle.DurablePairIdentity{}) {
			t.Fatalf("a reviewed source erased missing recovery prerequisites: %+v", missing)
		}
		expectedScope := lifecycle.RecoveryEvidenceScope{
			GenerationID: before.GenerationID, SchemaSHA256: expectedSchema, RootUUID: expectedRoot,
			TargetManifestSHA256: reviewedIntent.TargetManifestSHA256,
		}
		if len(recoveryScopes) != 1 || recoveryScopes[0] != expectedScope {
			t.Fatalf("the reader was not pinned to the exact current instance and target: %+v", recoveryScopes)
		}
		for _, check := range []string{"ovsdb-server", "ovs-vswitchd", "native-schema", "instance-generation"} {
			assertNativeLifecycleCheck(t, missing, check, lifecycle.ProofVerified)
		}
		for _, check := range []string{"target-artifacts", "management-backup-pair", "package-recovery",
			"native-configuration-recovery", "management-path-recovery"} {
			assertNativeLifecycleCheck(t, missing, check, lifecycle.ProofMissing)
		}
	})

	t.Run("root_pinned_preflight_read_detects_revoked_declaration", func(t *testing.T) {
		original := nativeLifecycleConfiguration(f)
		defer func() {
			if nativeLifecycleConfiguration(f) != original {
				t.Fatal("root-reviewed read changed the owned OVS configuration or next_cfg")
			}
		}()
		blob, err := json.Marshal(map[string]any{
			"format": "ovs-webui.lifecycle-review.v1", "expected_generation_id": before.GenerationID,
			"explicit_major": review.AllowsExplicitMajor, "platform": review.Platform, "from": review.From,
			"to": review.To, "rollback": review.Rollback,
		})
		must(t, err)
		hash := sha256.Sum256(blob)
		pin := hex.EncodeToString(hash[:])
		path := filepath.Join(f.root, "lifecycle-review.json")
		must(t, os.WriteFile(path, blob, 0600))
		observer := lifecycle.NewPreflightObserver(nil, reviewed, inv, nil)
		observer.WithReviewedTransition(func(ctx context.Context) *lifecycle.ReviewedTransition {
			raw, ok := runtimehost.ReadApprovedOVSLifecycleReview(ctx, path, pin)
			if !ok {
				return nil
			}
			selected, _ := lifecycle.ParseReviewedTransition(raw, pin)
			return selected
		})
		statusPin := strings.Repeat("d", 64)
		var installedReads int
		observer.WithInstalledPackageObserver(func(ctx context.Context, p lifecycle.Platform, b lifecycle.Build) lifecycle.BoundObservation {
			must(t, ctx.Err())
			if p != review.Platform || b != review.From {
				t.Fatal("installed-state provider received an unreviewed build")
			}
			installedReads++
			return lifecycle.BoundObservation{
				Proof: lifecycle.Proof{State: lifecycle.ProofVerified, ObservedAt: time.Now().UTC()}, Value: statusPin,
			}
		})
		passive := lifecycle.NewPreflightObserver(nil, reviewed, inv, nil).Status(t.Context())
		if passive.Preflight != nil {
			t.Fatal("default observation advertised an opted-in review")
		}
		current := observer.Status(t.Context())
		if current.Preflight == nil || current.Preflight.TargetVersion != review.To.Version ||
			current.Preflight.ExpectedGeneration != before.GenerationID ||
			current.Preflight.Reason != "required-evidence-unproven" || current.Preflight.Rollback == nil ||
			current.Preflight.Rollback.Effective != lifecycle.RollbackUnknown {
			t.Fatalf("approved file did not produce bounded read-only evidence: %+v", current.Preflight)
		}
		if installedReads != 1 || !slices.Contains(current.Preflight.Checks,
			lifecycle.Check{Key: "installed-package-state", State: lifecycle.ProofVerified}) {
			t.Fatalf("bound package status did not reach the public preflight check: %+v", current.Preflight)
		}
		wire, err := json.Marshal(current)
		must(t, err)
		if strings.Contains(string(wire), statusPin) {
			t.Fatal("the private status digest appeared in the public preflight")
		}
		must(t, os.Chmod(path, 0620))
		revoked := observer.Status(t.Context())
		if revoked.Preflight == nil || revoked.Preflight.Reason != "reviewed-transition-unavailable" ||
			revoked.Preflight.TargetVersion != "" || revoked.Package.State != lifecycle.ProofVerified ||
			installedReads != 1 || len(revoked.Preflight.Checks) != 0 {
			t.Fatalf("untrusted file retained an approved target or concealed live state: %+v", revoked)
		}
	})

	t.Run("verified_management_pair_binds_only_to_the_reviewed_live_instance", func(t *testing.T) {
		original := nativeLifecycleConfiguration(f)
		defer func() {
			if nativeLifecycleConfiguration(f) != original {
				t.Fatal("backup evidence observation changed OVS configuration or next_cfg")
			}
		}()
		webDirectory := filepath.Join(f.root, "lifecycle-web")
		pairRoot := filepath.Join(f.root, "lifecycle-backups")
		must(t, os.Mkdir(webDirectory, 0700))
		must(t, os.Mkdir(pairRoot, 0700))
		webOptions := sqlite.Options{Path: filepath.Join(webDirectory, "web.db"), Kind: repository.Web, SoftwareVersion: "native-lifecycle-preflight-test"}
		must(t, sqlite.Initialize(t.Context(), webOptions))
		web, err := sqlite.Open(t.Context(), webOptions)
		must(t, err)
		defer web.Close()
		pair, err := sqlite.PublishBackupPair(t.Context(), pairRoot, store, web)
		must(t, err)
		identity, err := sqlite.VerifyBackupPairIdentity(t.Context(), pairRoot, pair.ID)
		must(t, err)
		use, err := json.Marshal(map[string]string{
			"format": "ovs-webui.lifecycle-pair-use.v1", "pair_id": pair.ID, "pair_manifest_sha256": identity.ManifestSHA256,
			"expected_generation_id": before.GenerationID, "expected_schema_sha256": expectedSchema, "expected_ovsdb_root_uuid": expectedRoot,
			"target_manifest_sha256": reviewedIntent.TargetManifestSHA256,
		})
		must(t, err)
		pin := fmt.Sprintf("%x", sha256.Sum256(use))
		path := filepath.Join(f.root, "lifecycle-pair-use.json")
		must(t, os.WriteFile(path, use, 0600))
		reader, err := lifecyclebackup.Open(t.Context(), pairRoot, path, pin)
		must(t, err)
		observer := lifecycle.NewPreflightObserver(reviewedPolicy, reviewed, inv, reader)
		report := observer.Check(t.Context(), reviewedIntent)
		assertNativeLifecycleCheck(t, report, "management-backup-pair", lifecycle.ProofVerified)
		for _, name := range []string{"target-artifacts", "package-recovery", "native-configuration-recovery", "management-path-recovery"} {
			assertNativeLifecycleCheck(t, report, name, lifecycle.ProofUnknown)
		}
		if report.DurablePair != (lifecycle.DurablePairIdentity{PairID: pair.ID, ManifestSHA256: identity.ManifestSHA256}) ||
			report.Assessment.State != lifecycle.Unknown || report.Assessment.Rollback != lifecycle.RollbackUnknown {
			t.Fatalf("backup evidence changed unrelated preflight or rollback authority: %+v", report)
		}
		wrongRoot := lifecycle.RecoveryEvidenceScope{
			GenerationID: before.GenerationID, SchemaSHA256: expectedSchema, RootUUID: repository.NewID(),
			TargetManifestSHA256: reviewedIntent.TargetManifestSHA256,
		}
		if got := reader(t.Context(), wrongRoot); got.PairIntegrity.State == lifecycle.ProofVerified || got.PairUse.State == lifecycle.ProofVerified {
			t.Fatal("archive evidence qualified a different OVS root")
		}
		must(t, os.Chmod(path, 0620))
		report = observer.Check(t.Context(), reviewedIntent)
		assertNativeLifecycleCheck(t, report, "management-backup-pair", lifecycle.ProofUnknown)
		if report.DurablePair != (lifecycle.DurablePairIdentity{}) || report.OVSDBReason != "monitor-binding-current" {
			t.Fatalf("revoked pair use survived or concealed current OVS: %+v", report)
		}
	})

	t.Run("same_uid_forwarder_cannot_supply_native_process_proof", func(t *testing.T) {
		foreign := options
		foreign.Database.Socket = f.proxySocket
		observer, err := runtimehost.NewOVSLifecycleObserver(foreign)
		must(t, err)
		facts := observer.Observe(t.Context())
		if facts.Database.State != runtimehost.OVSProofContradicted || facts.Database.ExecutableSHA256 != "" {
			t.Fatalf("a same-UID process forwarding requests appeared to be ovsdb-server: %+v", facts.Database)
		}
		report := lifecycle.NewPreflightObserver(policy, observer, inv, nil).Check(t.Context(), intent)
		if report.OVSDBReason != "database-process-unproven" || report.Observations.Schema.Value != "" ||
			report.Observations.Generation.Value != "" || report.Assessment.State != lifecycle.Unknown {
			t.Fatalf("the unrelated Unix peer supplied managed instance evidence: %+v", report)
		}
	})

	t.Run("database_disconnect_clears_evidence_and_reconnect_reidentifies", func(t *testing.T) {
		f.stop("db")
		waitFor(t, func() bool { return inv.ReadLifecycleOVSDB().State == lifecycle.ProofUnknown })
		lost := preflight.Check(t.Context(), intent)
		if lost.OVSDBReason != "monitor-binding-unavailable" || lost.Assessment.State != lifecycle.Unknown ||
			lost.Observations.Schema.Value != "" || lost.Observations.Generation.Value != "" ||
			lost.Observations.Database.State == lifecycle.ProofVerified || lost.DurablePair != (lifecycle.DurablePairIdentity{}) {
			t.Fatalf("database disconnect left stale evidence usable: %+v", lost)
		}
		reads := len(recoveryScopes)
		lostReview := reviewedPreflight.Check(t.Context(), reviewedIntent)
		if lostReview.OVSDBReason != "monitor-binding-unavailable" || lostReview.Assessment.State != lifecycle.Unknown ||
			lostReview.Observations.Installed.State == lifecycle.ProofVerified || len(recoveryScopes) != reads {
			t.Fatalf("a reviewed package survived loss of the live OVSDB binding: %+v", lostReview)
		}
		f.startDB()
		var after lifecycle.OVSDBObservation
		waitFor(t, func() bool {
			after = inv.ReadLifecycleOVSDB()
			return after.State == lifecycle.ProofVerified
		})
		restarted := nativeLifecyclePIDIdentity(t, f.pid("db"))
		if after.ProcessIdentity != restarted || restarted == databaseIdentity || after.MonitorLossEpoch <= before.MonitorLossEpoch ||
			after.GenerationID != before.GenerationID || after.RootUUID != expectedRoot || after.SchemaSHA256 != expectedSchema {
			t.Fatalf("reconnect failed to bind the new process to the same durable instance: before=%+v after=%+v", before, after)
		}
		facts := native.Observe(t.Context())
		assertNativeLifecycleDaemon(t, facts.Database, databaseDigest, restarted)
		assertNativeLifecycleDaemon(t, facts.Switch, switchDigest, switchIdentity)
		assertNativeLifecycleReadOnly(t, preflight.Check(t.Context(), intent), expectedSchema, before.GenerationID)
		restoredReview := reviewedPreflight.Check(t.Context(), reviewedIntent)
		assertReviewedLifecycleSource(t, restoredReview, review, after)
		if restoredReview.Assessment.State != lifecycle.Missing || len(recoveryScopes) != reads+1 {
			t.Fatalf("reconnect did not restore the reviewed source with recovery still missing: %+v", restoredReview)
		}
		if f.vs("get", "Open_vSwitch", ".", "bridges") != topology {
			t.Fatal("owned OVS bridge configuration changed during the read-only test")
		}
	})
}

func nativeReviewedLifecycle(t *testing.T, f *fixture, options runtimehost.OVSLifecycleOptions, schema, databaseHash, switchHash string) (*runtimehost.OVSLifecycleObserver, lifecycle.Declaration) {
	t.Helper()
	release, err := os.ReadFile("/etc/os-release")
	must(t, err)
	platform := lifecycle.Platform{Architecture: runtime.GOARCH}
	for line := range strings.SplitSeq(string(release), "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "ID":
			platform.Distribution = strings.Trim(value, `"'`)
		case "VERSION_ID":
			platform.Release = strings.Trim(value, `"'`)
		}
	}
	version, packageRelease := fixtureOVSPackage(t, f, options.Database.Executable, "ovsdb-server", "openvswitch-common")
	switchVersion, switchRelease := fixtureOVSPackage(t, f, options.Switch.Executable, "ovs-vswitchd", "openvswitch-switch")
	if switchVersion != version || switchRelease != packageRelease {
		t.Fatal("the two installed distro daemons do not belong to the same OVS package release")
	}
	manifest, err := json.Marshal(map[string]string{
		"format": "ovs-webui.lifecycle-build.v1", "distribution": platform.Distribution, "release": platform.Release,
		"architecture": platform.Architecture, "version": version, "package_release": packageRelease, "source": "deb",
		"schema_sha256": schema, "database_sha256": databaseHash, "switch_sha256": switchHash,
	})
	must(t, err)
	options.Manifest = filepath.Join(f.root, "installed-ovs-source.json")
	options.ManifestSHA256 = fmt.Sprintf("%x", sha256.Sum256(manifest))
	must(t, os.WriteFile(options.Manifest, manifest, 0600))
	observer, err := runtimehost.NewOVSLifecycleObserver(options)
	must(t, err)
	from := lifecycle.Build{
		Version: version, PackageRelease: packageRelease, Source: lifecycle.SourceDEB,
		ManifestSHA256: options.ManifestSHA256, SchemaSHA256: schema, DatabaseSHA256: databaseHash, SwitchSHA256: switchHash,
	}
	// No installation is provided for this fixture-only target. Its unique
	// review exercises preflight's recovery gates without certifying an upgrade.
	to := from
	to.PackageRelease += "+fixture-target"
	to.ManifestSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("fixture target/"+from.ManifestSHA256)))
	to.DatabaseSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("fixture target database/"+databaseHash)))
	to.SwitchSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("fixture target switch/"+switchHash)))
	return observer, lifecycle.Declaration{
		Platform: platform, From: from, To: to,
		ReviewSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("fixture preflight review/"+to.ManifestSHA256))),
		Rollback: lifecycle.RollbackDeclaration{
			Packages: lifecycle.RollbackSupported, NativeConfiguration: lifecycle.RollbackSupported,
			ManagementPath: lifecycle.RollbackSupported,
		},
	}
}

func fixtureOVSPackage(t *testing.T, f *fixture, path, daemon, name string) (string, string) {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	must(t, err)
	ownerOutput := fixtureOVSPackageOutput(t, f, "dpkg-query", "-S", resolved)
	owner, ownedPath, found := strings.Cut(ownerOutput, ": ")
	if !found || ownedPath != resolved || (owner != name && owner != name+":"+runtime.GOARCH) {
		t.Fatalf("%s is not the installed executable from %s", daemon, name)
	}
	packageOutput := fixtureOVSPackageOutput(t, f, "dpkg-query", "-W", "-f=${Package} ${Version} ${Architecture} ${db:Status-Status}", name)
	versionOutput := fixtureOVSPackageOutput(t, f, path, "--version")
	version, release, err := fixtureOVSPackageRelease(packageOutput, versionOutput, daemon, name, runtime.GOARCH)
	if err != nil {
		t.Fatalf("could not bind %s version to the installed distro release: %v", daemon, err)
	}
	return version, release
}

func fixtureOVSPackageOutput(t *testing.T, f *fixture, executable string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C", "OVS_RUNDIR="+f.root, "OVS_DBDIR="+f.root, "OVS_LOGDIR="+f.root)
	// Successful commands may emit diagnostics on stderr. Only stdout carries
	// the package and binary records that establish installed-build identity.
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("read package evidence using %s: %v", filepath.Base(executable), err)
	}
	return strings.TrimSpace(string(stdout))
}

func fixtureOVSPackageRelease(packageOutput, versionOutput, daemon, name, arch string) (string, string, error) {
	fields := strings.Fields(packageOutput)
	if len(fields) != 4 {
		return "", "", fmt.Errorf("expected four package fields, received %d", len(fields))
	}
	if fields[0] != name || fields[2] != arch || fields[3] != "installed" {
		return "", "", fmt.Errorf("package identity mismatch (name=%t, architecture=%t, installed=%t)",
			fields[0] == name, fields[2] == arch, fields[3] == "installed")
	}
	head, _, _ := strings.Cut(versionOutput, "\n")
	version, ok := strings.CutPrefix(head, daemon+" (Open vSwitch) ")
	if !ok || version == "" || len(strings.Fields(version)) != 1 || strings.TrimSpace(version) != version {
		return "", "", fmt.Errorf("unexpected executable version line")
	}
	release := fields[1]
	revision := strings.LastIndexByte(release, '-')
	if revision <= 0 || revision == len(release)-1 || release[:revision] != version {
		return "", "", fmt.Errorf("package upstream version differs from executable version or revision is absent")
	}
	return version, release, nil
}

func TestLifecycleFixtureInstalledPackageRelease(t *testing.T) {
	const (
		name        = "openvswitch-common"
		daemon      = "ovsdb-server"
		version     = "3.3.9"
		release     = version + "-0ubuntu0.24.04.1"
		arch        = "amd64"
		status      = "installed"
		versionLine = daemon + " (Open vSwitch) " + version
		packageLine = name + " " + release + " " + arch + " " + status
	)
	for _, tt := range []struct {
		name, metadata, output, errorContains string
	}{
		{"exact installed build", packageLine, versionLine + "\nDB Schema 8.5.1", ""},
		{"extra package fields", packageLine + " diagnostic", versionLine, "expected four package fields"},
		{"foreign package", "openvswitch-switch" + packageLine[len(name):], versionLine, "name=false"},
		{"wrong architecture", name + " " + release + " arm64 " + status, versionLine, "architecture=false"},
		{"unpacked package", name + " " + release + " " + arch + " unpacked", versionLine, "installed=false"},
		{"wrong binary name", packageLine, "ovs-vswitchd (Open vSwitch) " + version, "unexpected executable version line"},
		{"mismatched executable version", packageLine, daemon + " (Open vSwitch) 3.3.8", "package upstream version differs"},
		{"unreviewed version epoch", name + " 1:" + release + " " + arch + " " + status, versionLine, "package upstream version differs"},
		{"extended upstream version", name + " " + version + "-custom-1 " + arch + " " + status, versionLine, "package upstream version differs"},
		{"missing package revision", name + " " + version + "- " + arch + " " + status, versionLine, "revision is absent"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gotVersion, gotRelease, err := fixtureOVSPackageRelease(tt.metadata, tt.output, daemon, name, arch)
			if tt.errorContains == "" {
				if err != nil || gotVersion != version || gotRelease != release {
					t.Fatalf("unexpected package evidence version=%q release=%q error=%v", gotVersion, gotRelease, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.errorContains) || gotVersion != "" || gotRelease != "" {
				t.Fatalf("expected %q without package evidence, got version=%q release=%q error=%v", tt.errorContains, gotVersion, gotRelease, err)
			}
		})
	}
}

func nativeLifecycleConfiguration(f *fixture) string {
	f.t.Helper()
	var snapshot []string
	for _, table := range []struct{ name, columns string }{
		{"Open_vSwitch", "_uuid,bridges,next_cfg"},
		{"Bridge", "_uuid,name,ports,datapath_type,other_config,external_ids"},
		{"Port", "_uuid,name,interfaces,tag,trunks,vlan_mode,other_config,external_ids"},
		{"Interface", "_uuid,name,type,options,other_config,external_ids"},
	} {
		var reply struct {
			Headings []string            `json:"headings"`
			Data     [][]json.RawMessage `json:"data"`
		}
		must(f.t, json.Unmarshal([]byte(f.vs("--format=json", "--columns="+table.columns, "list", table.name)), &reply))
		if !slices.Equal(reply.Headings, strings.Split(table.columns, ",")) || reply.Data == nil {
			f.t.Fatalf("native %s configuration columns were not returned", table.name)
		}
		// ovs-vsctl can list the same IDL rows in a different order. Compare
		// all selected values by native UUID, with stable JSON object keys.
		byUUID := make(map[string][]json.RawMessage, len(reply.Data))
		for _, row := range reply.Data {
			var uuid []string
			if len(row) != len(reply.Headings) || json.Unmarshal(row[0], &uuid) != nil ||
				len(uuid) != 2 || uuid[0] != "uuid" || !apitypes.UUID(uuid[1]) || byUUID[uuid[1]] != nil {
				f.t.Fatalf("native %s configuration row has an invalid or duplicate UUID", table.name)
			}
			byUUID[uuid[1]] = row[1:]
		}
		encoded, err := json.Marshal(byUUID)
		must(f.t, err)
		snapshot = append(snapshot, string(encoded))
	}
	return strings.Join(snapshot, "\n")
}

func assertReviewedLifecycleSource(t *testing.T, report lifecycle.PreflightReport, review lifecycle.Declaration, live lifecycle.OVSDBObservation) {
	t.Helper()
	o := report.Observations
	if report.OVSDBReason != "monitor-binding-current" || o.Installed.State != lifecycle.ProofVerified ||
		o.Installed.Platform != review.Platform || o.Installed.Build != review.From ||
		report.Assessment.Source != lifecycle.SourceDEB || o.Generation.State != lifecycle.ProofVerified ||
		o.Generation.Value != live.GenerationID || o.Schema.State != lifecycle.ProofVerified || o.Schema.Value != live.SchemaSHA256 ||
		o.Database.State != lifecycle.ProofVerified || o.Database.ExecutableSHA256 != review.From.DatabaseSHA256 ||
		o.Switch.State != lifecycle.ProofVerified || o.Switch.ExecutableSHA256 != review.From.SwitchSHA256 {
		t.Fatalf("installed source was not bound to the live schema and both owned daemons: %+v", report)
	}
}

func assertNativeLifecycleCheck(t *testing.T, report lifecycle.PreflightReport, name string, state lifecycle.ProofState) {
	t.Helper()
	for _, check := range report.Assessment.Checks {
		if check.Key == name && check.State == state {
			return
		}
	}
	t.Fatalf("preflight check %q did not report %q: %+v", name, state, report.Assessment.Checks)
}

func nativeLifecycleExecutable(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	must(t, err)
	absolute, err := filepath.Abs(path)
	must(t, err)
	return absolute
}

func nativeLifecycleExecutableDigest(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	must(t, err)
	defer file.Close()
	hash := sha256.New()
	const limit = 128 << 20
	n, err := io.Copy(hash, io.LimitReader(file, limit+1))
	must(t, err)
	if n == 0 || n > limit {
		t.Fatal("native fixture executable exceeded the bounded witness size")
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func nativeLifecyclePIDIdentity(t *testing.T, pid int) string {
	t.Helper()
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	must(t, err)
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	must(t, err)
	index := strings.LastIndexByte(string(stat), ')')
	if index < 0 {
		t.Fatal("owned process stat has no command terminator")
	}
	fields := strings.Fields(string(stat[index+1:]))
	if len(fields) <= 19 {
		t.Fatal("owned process stat has no start ticks")
	}
	identity := runtimehost.OVSDBProcessIdentity(strings.TrimSpace(string(boot)), strconv.Itoa(pid)+":"+fields[19])
	if identity == "" {
		t.Fatal("owned process did not yield a valid incarnation identity")
	}
	return identity
}

func assertNativeLifecycleDaemon(t *testing.T, out runtimehost.OVSDaemonEvidence, executableDigest, identity string) {
	t.Helper()
	if out.State != runtimehost.OVSProofVerified || out.ExecutableSHA256 != executableDigest || out.ProcessIdentity != identity ||
		out.VersionState != runtimehost.OVSProofUnknown || out.Version != "" || out.ObservedAt.IsZero() {
		t.Fatalf("native ref or unpinned version proof was incorrect: %+v", out)
	}
}

func assertNativeLifecycleReadOnly(t *testing.T, report lifecycle.PreflightReport, schema, generation string) {
	t.Helper()
	if report.OVSDBReason != "monitor-binding-current" || report.Observations.Schema.State != lifecycle.ProofVerified ||
		report.Observations.Schema.Value != schema || report.Observations.Generation.State != lifecycle.ProofVerified ||
		report.Observations.Generation.Value != generation || report.Assessment.State != lifecycle.Unknown ||
		report.Assessment.Source != lifecycle.SourceUnknown || report.Assessment.Rollback != lifecycle.RollbackUnknown ||
		report.DurablePair != (lifecycle.DurablePairIdentity{}) {
		t.Fatalf("the unreviewed native build did not stay in read-only preflight: %+v", report)
	}
}
