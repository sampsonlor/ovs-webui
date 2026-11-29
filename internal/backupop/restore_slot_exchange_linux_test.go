//go:build linux

package backupop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"golang.org/x/sys/unix"
)

const testInstallJournal = "123456789abcdef0123456789abcdef0"

func requireNativePairedInstallFixture(t *testing.T) {
	t.Helper()
	if os.Getenv("OVS_WEBUI_PAIRED_INSTALL_NATIVE_TEST") != "1" {
		t.Skip("requires a native Linux filesystem with write leases and rename exchange")
	}
	path := filepath.Join(t.TempDir(), "write-lease-probe")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETLEASE, unix.F_WRLCK); err != nil {
		t.Fatalf("disposable fixture write lease unavailable: %v", err)
	}
}

func privateRestoreFixtureDirectory(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestClosedInstallSlotExchangesSQLiteImagesWithoutReplaying(t *testing.T) {
	requireNativePairedInstallFixture(t)
	for _, kind := range []repository.Kind{repository.Manager, repository.Web} {
		t.Run(string(kind), func(t *testing.T) {
			slot, name, spare := testClosedInstallSlot(t, kind, nil, nil)
			desiredPath := filepath.Join(privateRestoreFixtureDirectory(t), string(kind)+".db")
			for _, path := range []string{name, desiredPath} {
				if err := sqlite.Initialize(t.Context(), sqlite.Options{Path: path, Kind: kind, SoftwareVersion: "synthetic-test"}); err != nil {
					t.Fatal(err)
				}
			}
			before, desired := installFixtureDigest(t, name), installFixtureDigest(t, desiredPath)
			payload, err := os.ReadFile(desiredPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(spare, payload, 0600); err != nil {
				t.Fatal(err)
			}
			guard, err := slot.guard.Stat()
			if err != nil {
				t.Fatal(err)
			}
			if err := slot.exchange(t.Context(), testInstallJournal, before, desired); err != nil {
				t.Fatal(err)
			}
			assertInstallFixtureImages(t, name, spare, desired, before)
			if os.Geteuid() == 0 {
				observed, err := sqlite.InspectRestoreCopy(t.Context(), name, kind, slot.owner.uid)
				if err != nil || observed.SHA256 != desired {
					t.Fatalf("installed image failed SQLite proof: %+v %v", observed, err)
				}
			}
			if current, err := os.Lstat(name + ".lock"); err != nil || !os.SameFile(guard, current) {
				t.Fatal("changed the existing guard inode", err)
			}
			if err := slot.exchange(t.Context(), testInstallJournal, before, desired); !errors.Is(err, repository.ErrConflict) {
				t.Fatalf("replayed initial decision: %v", err)
			}
			assertInstallFixtureImages(t, name, spare, desired, before)
			// An independently authorized reverse decision can retain both images
			// for verification after it puts the original database back.
			if err := slot.exchange(t.Context(), testInstallJournal, desired, before); err != nil {
				t.Fatal(err)
			}
			assertInstallFixtureImages(t, name, spare, before, desired)
		})
	}
}

func TestClosedInstallSlotRefusesUnsealedImagesAndCompetingWriters(t *testing.T) {
	requireNativePairedInstallFixture(t)
	for _, test := range []struct {
		name   string
		change func(*testing.T, string, string) error
	}{
		{"canonical WAL", func(_ *testing.T, name, _ string) error { return os.WriteFile(name+"-wal", nil, 0600) }},
		{"spare shm", func(_ *testing.T, _, spare string) error { return os.WriteFile(spare+"-shm", nil, 0600) }},
		{"canonical writer", func(t *testing.T, name, _ string) error {
			file, err := os.OpenFile(name, os.O_RDWR, 0600)
			if err == nil {
				t.Cleanup(func() { _ = file.Close() })
			}
			return err
		}},
		{"another process guard", func(t *testing.T, name, _ string) error {
			file, err := os.Open(name + ".lock")
			if err != nil {
				return err
			}
			t.Cleanup(func() { _ = file.Close() })
			return unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		}},
		{"replaced process guard", func(_ *testing.T, name, _ string) error {
			if err := os.Rename(name+".lock", name+".retired-lock"); err != nil {
				return err
			}
			return os.WriteFile(name+".lock", nil, 0600)
		}},
		{"nonprivate custody", func(_ *testing.T, name, _ string) error { return os.Chmod(filepath.Dir(name), 0755) }},
		{"hard-linked spare", func(_ *testing.T, _, spare string) error { return os.Link(spare, spare+"-elsewhere") }},
		{"unexpected image mode", func(_ *testing.T, _, spare string) error { return os.Chmod(spare, 0644) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			slot, name, spare := testClosedInstallSlot(t, repository.Web, []byte("before"), []byte("prepared"))
			before, desired := installFixtureDigest(t, name), installFixtureDigest(t, spare)
			if err := test.change(t, name, spare); err != nil {
				t.Fatal(err)
			}
			if err := slot.exchange(t.Context(), testInstallJournal, before, desired); !errors.Is(err, repository.ErrUnavailable) {
				t.Fatalf("unsafe image accepted or dispatch attempted: %v", err)
			}
			assertInstallFixtureImages(t, name, spare, before, desired)
		})
	}
}

func TestClosedInstallSlotRejectsDifferentReviewAndCancellation(t *testing.T) {
	requireNativePairedInstallFixture(t)
	slot, name, spare := testClosedInstallSlot(t, repository.Manager, []byte("before"), []byte("prepared"))
	before, desired := installFixtureDigest(t, name), installFixtureDigest(t, spare)
	foreign := strings.Repeat("a", 64)
	for _, digests := range [][2]string{{foreign, desired}, {before, foreign}} {
		if err := slot.exchange(t.Context(), testInstallJournal, digests[0], digests[1]); !errors.Is(err, repository.ErrConflict) {
			t.Fatalf("mismatched digest review: %v", err)
		}
	}
	if err := slot.exchange(t.Context(), "../another-install", before, desired); !errors.Is(err, repository.ErrInvalid) {
		t.Fatalf("accepted a non-journal pathname: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := slot.exchange(ctx, testInstallJournal, before, desired); !errors.Is(err, repository.ErrCanceled) {
		t.Fatalf("canceled before dispatch: %v", err)
	}
	assertInstallFixtureImages(t, name, spare, before, desired)
}

func testClosedInstallSlot(t *testing.T, kind repository.Kind, before, prepared []byte) (closedInstallSlot, string, string) {
	t.Helper()
	directory := privateRestoreFixtureDirectory(t)
	name := filepath.Join(directory, string(kind)+".db")
	spare := filepath.Join(directory, restoreInstallSpareName(testInstallJournal))
	if err := os.WriteFile(name+".lock", nil, 0600); err != nil {
		t.Fatal(err)
	}
	for path, payload := range map[string][]byte{name: before, spare: prepared} {
		if payload != nil {
			if err := os.WriteFile(path, payload, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	open := func(path string) *os.File {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = file.Close() })
		return file
	}
	return closedInstallSlot{open(directory), open(name + ".lock"), kind, restoreOwner{uint32(os.Geteuid()), uint32(os.Getegid())}}, name, spare
}

func installFixtureDigest(t *testing.T, path string) string {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:])
}

func assertInstallFixtureImages(t *testing.T, name, spare, expected, desired string) {
	t.Helper()
	if installFixtureDigest(t, name) != expected || installFixtureDigest(t, spare) != desired {
		t.Fatal("did not retain the exact current and alternate image")
	}
}
