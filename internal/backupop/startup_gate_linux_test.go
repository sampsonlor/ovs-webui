//go:build linux

package backupop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPairedStartupSharesRootAndExcludesMaintenance(t *testing.T) {
	path, root, owner := testPairedStartupRoot(t, 0755)
	manager, err := holdPairedStartup(root, owner)
	if err != nil {
		t.Fatal(err)
	}
	web, err := holdPairedStartup(root, owner)
	if err != nil {
		manager()
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
		t.Error("service admission created state", entries, err)
	}
	assertPairedMaintenanceBlocked(t, root, owner, errPairedInstallPending)
	manager()
	assertPairedMaintenanceBlocked(t, root, owner, errPairedInstallPending)
	web()

	maintenance, err := lockPairedStateRoot(root, owner, unix.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(maintenance) })
	for range 2 {
		assertPairedStartupBlocked(t, root, owner, errPairedInstallPending)
	}
}

func TestPairedStartupBlocksAfterMaintenanceProcessDies(t *testing.T) {
	const childRoot = "OVS_WEBUI_TEST_PAIRED_GATE_CHILD"
	if path := os.Getenv(childRoot); path != "" {
		root, err := openPairedStateRoot(uint32(os.Geteuid()), path)
		if err != nil {
			t.Fatal(err)
		}
		maintenance, err := lockPairedStateRoot(root, uint32(os.Geteuid()), unix.LOCK_EX)
		if err != nil {
			t.Fatal(err)
		}
		journal, err := os.OpenFile(filepath.Join(path, pairedInstallPending), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err := journal.Sync(); err != nil {
			t.Fatal(err)
		}
		if err := journal.Close(); err != nil {
			t.Fatal(err)
		}
		if err := unix.Fsync(maintenance); err != nil {
			t.Fatal(err)
		}
		if err := unix.Kill(os.Getpid(), unix.SIGKILL); err != nil {
			t.Fatal(err)
		}
		return
	}

	path, root, owner := testPairedStartupRoot(t, 0755)
	test, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, test, "-test.run=^TestPairedStartupBlocksAfterMaintenanceProcessDies$")
	cmd.Env = append(os.Environ(), childRoot+"="+path)
	out, err := cmd.CombinedOutput()
	var failed *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &failed) || failed.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("fixture did not crash after syncing its pending journal: %v: %s", err, out)
	}
	maintenance, err := lockPairedStateRoot(root, owner, unix.LOCK_EX)
	if err != nil {
		t.Fatal("exclusive lease remained after fixture process death", err)
	}
	if err := unix.Close(maintenance); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		assertPairedStartupBlocked(t, root, owner, errPairedInstallPending)
	}
}

func TestPairedStartupRejectsUnsafeMarkerAndPath(t *testing.T) {
	for _, test := range []struct {
		name   string
		marker func(path string) error
	}{
		{"dangling symlink", func(path string) error { return os.Symlink("absent", path) }},
		{"directory", func(path string) error { return os.Mkdir(path, 0700) }},
		{"FIFO", func(path string) error { return unix.Mkfifo(path, 0600) }},
		{"wrong mode", func(path string) error {
			if err := os.WriteFile(path, []byte("private"), 0600); err != nil {
				return err
			}
			return os.Chmod(path, 0644)
		}},
		{"hard link", func(path string) error {
			origin := filepath.Join(filepath.Dir(path), "separate")
			if err := os.WriteFile(origin, nil, 0600); err != nil {
				return err
			}
			return os.Link(origin, path)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path, root, owner := testPairedStartupRoot(t, 0755)
			if err := test.marker(filepath.Join(path, pairedInstallPending)); err != nil {
				t.Fatal(err)
			}
			assertPairedStartupBlocked(t, root, owner, errPairedInstallUnavailable)
		})
	}
	path, root, owner := testPairedStartupRoot(t, 0755)
	assertPairedStartupBlocked(t, root, owner+1, errPairedInstallUnavailable)
	if err := os.Symlink(".", filepath.Join(path, "alias")); err != nil {
		t.Fatal(err)
	}
	if fd, err := openPairedStateRoot(owner, path, "alias"); err == nil {
		_ = unix.Close(fd)
		t.Fatal("followed state-root symlink")
	}
}

func TestPairedStartupKeepsSearchOnlyAndAlternateLayouts(t *testing.T) {
	path, root, owner := testPairedStartupRoot(t, 0710)
	release, err := holdPairedStartup(root, owner)
	if err != nil {
		t.Fatal(err)
	}
	release()
	assertPairedMaintenanceBlocked(t, root, owner, errPairedInstallUnavailable)
	if err := os.WriteFile(filepath.Join(path, pairedInstallPending), nil, 0600); err != nil {
		t.Fatal(err)
	}
	assertPairedStartupBlocked(t, root, owner, errPairedInstallPending)
	alternate := filepath.Join(path, "alternate.db")
	release, err = HoldPairedStartup(alternate)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func testPairedStartupRoot(t *testing.T, mode os.FileMode) (string, int, uint32) {
	t.Helper()
	path := t.TempDir()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	owner := uint32(os.Geteuid())
	root, err := openPairedStateRoot(owner, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(root) })
	return path, root, owner
}

func assertPairedStartupBlocked(t *testing.T, root int, owner uint32, want error) {
	t.Helper()
	release, err := holdPairedStartup(root, owner)
	if release != nil {
		release()
	}
	if !errors.Is(err, want) {
		t.Fatalf("startup admission = %v, want %v", err, want)
	}
}

func assertPairedMaintenanceBlocked(t *testing.T, root int, owner uint32, want error) {
	t.Helper()
	fd, err := lockPairedStateRoot(root, owner, unix.LOCK_EX)
	if err == nil {
		_ = unix.Close(fd)
	}
	if !errors.Is(err, want) {
		t.Fatalf("maintenance admission = %v, want %v", err, want)
	}
}
