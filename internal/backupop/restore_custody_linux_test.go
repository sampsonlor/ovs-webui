//go:build linux

package backupop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"golang.org/x/sys/unix"
)

func TestNativeRestoreCustodyLifecycle(t *testing.T) {
	if os.Getenv("OVS_WEBUI_CI_RESTORE_CROSS_OWNER") != "1" || os.Getenv("GITHUB_ACTIONS") != "true" ||
		os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" || os.Geteuid() != 0 {
		t.Skip("requires an opted-in disposable hosted Linux root fixture")
	}
	const id = "00000000-0000-4000-8000-000000000051"
	const another = "00000000-0000-4000-8000-000000000052"
	root := t.TempDir()
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	owner := restoreOwner{fixtureWebUID, fixtureWebGID}
	for _, kind := range []repository.Kind{repository.Manager, repository.Web} {
		dir := filepath.Join(root, string(kind))
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		db := filepath.Join(dir, string(kind)+".db")
		initializeCrossOwnerSQLite(t, db, kind)
		if kind == repository.Web {
			for _, name := range []string{db, db + ".lock", dir} {
				if err := os.Chown(name, int(owner.uid), int(owner.gid)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	rootFD, _ := openFixtureGate(t, root)
	marker := filepath.Join(root, pairedInstallPending)
	receipt := filepath.Join(root, "restore-custody-release-"+id)
	webDir := filepath.Join(root, "web")
	webDB := filepath.Join(webDir, "web.db")
	guard := webDB + ".lock"
	original := crossOwnerPathMeta(t, webDir)
	originalPair := Pair{Manager: installFixtureDigest(t, filepath.Join(root, "manager/manager.db")), Web: installFixtureDigest(t, webDB)}
	interrupted := errors.New("fixture interruption")

	run := func(action, which string, stopAt int) (RestoreCustodyReport, error) {
		t.Helper()
		fd, err := lockPairedStateRoot(rootFD, 0, unix.LOCK_EX)
		if err != nil {
			t.Fatal(err)
		}
		file := os.NewFile(uintptr(fd), "fixture-restore-lock")
		defer file.Close()
		checks := 0
		return reconcileRestoreCustody(t.Context(), file, owner, action, which, func(ctx context.Context) error {
			checks++
			if checks == stopAt {
				return interrupted
			}
			return ctx.Err()
		})
	}
	require := func(action, which string, stopAt int, status string, expected error) {
		t.Helper()
		report, err := run(action, which, stopAt)
		if !errors.Is(err, expected) || report != (RestoreCustodyReport{ID: which, Status: status}) {
			t.Fatalf("%s for %s got %+v, %v", action, which, report, err)
		}
	}
	requireMissing := func(path string) {
		t.Helper()
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected restore record", err)
		}
	}

	// A preexisting SQLite descriptor prevents even the first journal from
	// being written. A lookup later in the same fixture is a fresh process gate.
	stale, err := os.Open(webDB)
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Close()
	require(RestoreCustodyHold, id, 0, "", repository.ErrUnavailable)
	requireMissing(marker)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}

	require(RestoreCustodyHold, id, 2, "", interrupted)
	require(RestoreCustodyVerify, id, 0, "acquiring", nil)
	if crossOwnerPathMeta(t, webDir) != original {
		t.Fatal("directory changed before the ownership transition")
	}
	require(RestoreCustodyHold, another, 0, "", repository.ErrConflict)
	require(RestoreCustodyHold, id, 0, "held", nil)
	require(RestoreCustodyHold, id, 0, "held", nil)
	require(RestoreCustodyVerify, id, 0, "held", nil)
	expectedHeld := original
	expectedHeld.UID, expectedHeld.GID = 0, 0
	if crossOwnerPathMeta(t, webDir) != expectedHeld {
		t.Fatal("custody changed the identity, mode or SELinux label of the directory")
	}

	// A byte-identical substitute guard cannot be used to release custody.
	if err := os.Rename(guard, guard+".saved"); err != nil {
		t.Fatal(err)
	}
	writeFixtureRestoreFile(t, guard, nil)
	if err := os.Chown(guard, int(owner.uid), int(owner.gid)); err != nil {
		t.Fatal(err)
	}
	require(RestoreCustodyRelease, id, 0, "", repository.ErrConflict)
	requireMissing(receipt)
	if err := os.Rename(guard+".saved", guard); err != nil {
		t.Fatal(err)
	}

	require(RestoreCustodyRelease, id, 2, "", interrupted)
	require(RestoreCustodyVerify, id, 0, "releasing", nil)
	require(RestoreCustodyHold, id, 0, "", repository.ErrConflict)
	if crossOwnerPathMeta(t, webDir) != expectedHeld {
		t.Fatal("interrupted release changed ownership before the durable decision")
	}

	require(RestoreCustodyRelease, id, 3, "", repository.ErrCommitUnknown)
	require(RestoreCustodyVerify, id, 0, "releasing", nil)
	require(RestoreCustodyHold, id, 0, "", repository.ErrConflict)
	if _, err := os.Lstat(marker); err != nil || crossOwnerPathMeta(t, webDir) != original {
		t.Fatal("lost result did not preserve the original owner and pending decision", err)
	}
	require(RestoreCustodyRelease, id, 0, "released", nil)
	require(RestoreCustodyRelease, id, 0, "released", nil)
	require(RestoreCustodyVerify, id, 0, "released", nil)
	require(RestoreCustodyHold, id, 0, "", repository.ErrConflict)
	requireMissing(marker)
	assertFixtureCurrentPair(t, root, originalPair)
	if crossOwnerPathMeta(t, webDir) != original {
		t.Fatal("release did not recover original Web directory metadata")
	}
}
