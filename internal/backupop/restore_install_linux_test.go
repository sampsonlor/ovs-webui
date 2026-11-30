//go:build linux

package backupop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"golang.org/x/sys/unix"
)

func TestNativeOfflineRestoreInstallLifecycle(t *testing.T) {
	if os.Getenv("OVS_WEBUI_CI_RESTORE_CROSS_OWNER") != "1" || os.Getenv("GITHUB_ACTIONS") != "true" ||
		os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" || os.Geteuid() != 0 {
		t.Skip("requires an opted-in disposable hosted Linux root fixture")
	}
	for _, terminal := range []string{"installed", "aborted"} {
		t.Run(terminal, func(t *testing.T) {
			const id = "00000000-0000-4000-8000-000000000063"
			const stageID = "00000000-0000-4000-8000-000000000064"
			const backupID = "00000000-0000-4000-8000-000000000065"
			root, prepared := t.TempDir(), t.TempDir()
			if err := os.Chmod(root, 0755); err != nil {
				t.Fatal(err)
			}
			owner := restoreOwner{fixtureWebUID, fixtureWebGID}
			var original, candidate [2]string
			var preparedSlots [2]PreparedRestoreSlot
			for index, kind := range restoreInstallKinds {
				actor := restoreOwner{}
				if kind == repository.Web {
					actor = owner
				}
				for _, base := range []string{root, filepath.Join(prepared, freshRestorePrefix+stageID)} {
					dir := filepath.Join(base, string(kind))
					if err := os.MkdirAll(dir, 0700); err != nil {
						t.Fatal(err)
					}
					name := filepath.Join(dir, string(kind)+".db")
					initializeCrossOwnerSQLite(t, name, kind)
					for _, path := range []string{name, name + ".lock", dir} {
						if err := os.Chown(path, int(actor.uid), int(actor.gid)); err != nil {
							t.Fatal(err)
						}
					}
					digest := installFixtureDigest(t, name)
					if base == root {
						original[index] = digest
					} else {
						candidate[index] = digest
						preparedSlots[index] = PreparedRestoreSlot{
							File: string(kind) + "/" + string(kind) + ".db", UID: actor.uid, GID: actor.gid, SHA256: digest,
							ExecutableSHA256: strings.Repeat("a", 64),
						}
					}
				}
			}
			rootFD, _ := openFixtureGate(t, root)
			acquire := func() *os.File {
				t.Helper()
				fd, err := lockPairedStateRoot(rootFD, 0, unix.LOCK_EX)
				if err != nil {
					t.Fatal(err)
				}
				return os.NewFile(uintptr(fd), "test-root-gate")
			}
			custody := func(action string) (RestoreCustodyReport, error) {
				t.Helper()
				file := acquire()
				defer file.Close()
				return reconcileRestoreCustody(t.Context(), file, owner, action, id, context.Context.Err)
			}
			webDirectory := filepath.Join(root, "web")
			originalWeb := crossOwnerPathMeta(t, webDirectory)
			if result, err := custody(RestoreCustodyHold); err != nil || result.Status != "held" {
				t.Fatalf("custody hold %+v, %v", result, err)
			}
			request := VerifyFreshRestoreRequest{StageRoot: "/sealed-fixture", StageID: stageID, DestinationRoot: prepared,
				ManagerExecutableSHA256: preparedSlots[0].ExecutableSHA256, WebExecutableSHA256: preparedSlots[1].ExecutableSHA256}
			manifest := FreshRestoreManifest{Format: 1, StageID: stageID, BackupPairID: backupID, State: "offline-prepared",
				Manager: preparedSlots[0], Web: preparedSlots[1], OVSReconciliationRequired: true}
			var interruptAt int
			interruption := errors.New("process interrupted after returning directory")
			run := func(action, review string, expectedError error) RestoreInstallReport {
				t.Helper()
				file := acquire()
				defer file.Close()
				req := RestoreInstallRequest{Action: action, ID: id, ReviewSHA256: review}
				if action == RestoreInstallReview {
					req.Prepared = &request
				}
				var checks int
				session := restoreInstallSession{root: file, owner: owner, id: id,
					recheck: func(ctx context.Context) error {
						checks++
						if checks == interruptAt {
							return interruption
						}
						return ctx.Err()
					},
					verifyPrepared: func(_ context.Context, given VerifyFreshRestoreRequest) (FreshRestoreManifest, error) {
						if given != request {
							return FreshRestoreManifest{}, repository.ErrConflict
						}
						return manifest, nil
					},
					verifyExecutables: func(_ context.Context, given FreshRestoreManifest) error {
						if given != manifest {
							return repository.ErrConflict
						}
						return nil
					},
				}
				report, err := session.run(t.Context(), req)
				if !errors.Is(err, expectedError) {
					t.Fatalf("%s got %+v, %v, expected %v", action, report, err, expectedError)
				}
				return report
			}
			expectPair := func(manager, web string) {
				t.Helper()
				assertFixtureCurrentPair(t, root, Pair{Manager: manager, Web: web})
			}
			expectStatus := func(report RestoreInstallReport, wanted string) {
				t.Helper()
				if report.Status != wanted || !validRestoreDigest(report.ReviewSHA256) ||
					report.ManagerBefore != original[0] || report.WebBefore != original[1] ||
					report.ManagerAfter != candidate[0] || report.WebAfter != candidate[1] {
					t.Fatalf("report %+v expected %s", report, wanted)
				}
			}
			first := run(RestoreInstallReview, "", nil)
			expectStatus(first, "reviewed")
			expectStatus(run(RestoreInstallReview, "", nil), "reviewed")
			expectPair(original[0], original[1])
			run(RestoreInstallApply, strings.Repeat("0", 64), repository.ErrConflict)
			if _, err := custody(RestoreCustodyRelease); !errors.Is(err, repository.ErrConflict) {
				t.Fatalf("standalone release bypassed reviewed install: %v", err)
			}
			spare := filepath.Join(root, restoreInstallDirectory(id), "manager.db")
			contents, err := os.ReadFile(spare)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(spare, spare+".saved"); err != nil {
				t.Fatal(err)
			}
			writeFixtureRestoreFile(t, spare, contents)
			run(RestoreInstallAdvance, first.ReviewSHA256, repository.ErrConflict)
			if err := os.Rename(spare+".saved", spare); err != nil {
				t.Fatal(err)
			}
			heldFD, err := os.Open(filepath.Join(webDirectory, "web.db"))
			if err != nil {
				t.Fatal(err)
			}
			run(RestoreInstallAdvance, first.ReviewSHA256, repository.ErrUnavailable)
			if err := heldFD.Close(); err != nil {
				t.Fatal(err)
			}
			expectPair(original[0], original[1])
			expectStatus(run(RestoreInstallAdvance, first.ReviewSHA256, nil), "installing")
			expectPair(candidate[0], original[1])
			expectStatus(run(RestoreInstallVerify, first.ReviewSHA256, nil), "installing")
			if !errors.Is(checkPairedInstallPending(rootFD, 0), errPairedInstallPending) {
				t.Fatal("a mixed pair lost its startup block")
			}
			action, desired, retained := RestoreInstallApply, candidate, original
			if terminal == "aborted" {
				action, desired, retained = RestoreInstallAbort, original, candidate
			}
			// A fresh invocation crosses the remaining exchange, publishes
			// release, returns Web ownership and stops before clearing the gate.
			interruptAt = 6
			run(action, first.ReviewSHA256, repository.ErrCommitUnknown)
			interruptAt = 0
			expectPair(desired[0], desired[1])
			if !errors.Is(checkPairedInstallPending(rootFD, 0), errPairedInstallPending) ||
				crossOwnerPathMeta(t, webDirectory) != originalWeb {
				t.Fatal("released owner or pending gate differs across interruption")
			}
			expectStatus(run(action, first.ReviewSHA256, nil), terminal)
			expectStatus(run(RestoreInstallVerify, first.ReviewSHA256, nil), terminal)
			expectStatus(run(action, first.ReviewSHA256, nil), terminal)
			if err := checkPairedInstallPending(rootFD, 0); err != nil {
				t.Fatal(err)
			}
			archived := filepath.Join(root, restoreInstallDirectory(id))
			if store := crossOwnerPathMeta(t, archived); store.UID != 0 || store.GID != 0 || store.Mode != unix.S_IFDIR|0700 {
				t.Fatalf("private archive ownership or mode differs: %+v", store)
			}
			for index, kind := range restoreInstallKinds {
				path := filepath.Join(archived, string(kind)+".db")
				if got := installFixtureDigest(t, path); got != retained[index] {
					t.Fatal("closed alternate image in private directory differs")
				}
			}
		})
	}
}
