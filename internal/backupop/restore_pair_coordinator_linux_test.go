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

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/runtimecontrol"
	"golang.org/x/sys/unix"
)

func TestFixturePairedRestoreResumesAfterLostFirstExchange(t *testing.T) {
	requireNativePairedInstallFixture(t)
	const rootEnv = "OVS_WEBUI_PAIRED_RESTORE_TEST_ROOT"
	const reviewEnv = "OVS_WEBUI_PAIRED_RESTORE_TEST_REVIEW"
	if root := os.Getenv(rootEnv); root != "" {
		pair := openPairedFixture(t, root, nil)
		step, err := pair.advance(t.Context(), os.Getenv(reviewEnv))
		if err != nil || step.Slot != "manager" || step.Complete {
			t.Fatalf("fixture did not finish the first exchange: %+v, %v", step, err)
		}
		// Kernel teardown drops every advisory lock and file lease. There is
		// deliberately no progress acknowledgment or receipt on this path.
		if err := unix.Kill(os.Getpid(), unix.SIGKILL); err != nil {
			t.Fatal(err)
		}
		return
	}
	root, journal := preparePairedFixture(t)
	assertFixtureStartupPending(t, root)
	assertFixtureCurrentPair(t, root, journal.Images.Before)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "-test.run=^TestFixturePairedRestoreResumesAfterLostFirstExchange$")
	cmd.Env = append(os.Environ(), rootEnv+"="+root, reviewEnv+"="+journal.ReviewSHA256)
	output, err := cmd.CombinedOutput()
	var failed *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &failed) || failed.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("fixture did not crash immediately after the exchange: %v: %s", err, output)
	}
	assertFixtureCurrentPair(t, root, Pair{Manager: journal.Images.Prepared.Manager, Web: journal.Images.Before.Web})
	assertFixtureStartupPending(t, root)
	if _, err := os.Lstat(filepath.Join(root, "restore-install-complete-"+journal.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("mixed pair received a terminal receipt", err)
	}

	allow := true
	recheck := func(context.Context) error {
		if !allow {
			return repository.ErrUnavailable
		}
		return nil
	}
	pair := openPairedFixture(t, root, recheck)
	step, err := pair.advance(t.Context(), journal.ReviewSHA256)
	pair.close()
	if err != nil || step.Slot != "web" || step.Complete {
		t.Fatalf("resumption did not advance only Web: %+v, %v", step, err)
	}
	assertFixtureCurrentPair(t, root, journal.Images.Prepared)
	assertFixtureStartupPending(t, root)

	pair = openPairedFixture(t, root, recheck)
	allow = false
	step, err = pair.advance(t.Context(), journal.ReviewSHA256)
	pair.close()
	if step.Complete || !errors.Is(err, repository.ErrUnavailable) {
		t.Fatalf("terminal report ignored changed custody: %+v, %v", step, err)
	}
	assertFixtureStartupPending(t, root)

	allow = true
	pair = openPairedFixture(t, root, recheck)
	step, err = pair.advance(t.Context(), journal.ReviewSHA256)
	if err != nil || !step.Complete {
		pair.close()
		t.Fatalf("terminal pair failed: %+v, %v", step, err)
	}
	if err := pair.journal.verifyTerminal("restore-install-complete-"+journal.ID, journal); err != nil {
		pair.close()
		t.Fatal(err)
	}
	pair.close()
	assertFixtureCurrentPair(t, root, journal.Images.Prepared)
	rootFD, owner := openFixtureGate(t, root)
	first, err := holdPairedStartup(rootFD, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	second, err := holdPairedStartup(rootFD, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer second()
}

func TestFixturePairedRestoreRefusesLostIdentityBeforeEitherExchange(t *testing.T) {
	requireNativePairedInstallFixture(t)
	for _, test := range []struct {
		name   string
		tamper func(*testing.T, string)
	}{
		{"same bytes at another Web image inode", func(t *testing.T, root string) {
			path := filepath.Join(root, "web", "web.db")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeFixtureRestoreFile(t, path+".replacement", data)
			if err := os.Rename(path+".replacement", path); err != nil {
				t.Fatal(err)
			}
		}},
		{"replaced Web lock inode", func(t *testing.T, root string) {
			path := filepath.Join(root, "web", "web.db.lock")
			writeFixtureRestoreFile(t, path+".replacement", nil)
			if err := os.Rename(path+".replacement", path); err != nil {
				t.Fatal(err)
			}
		}},
		{"mutated review payload", func(t *testing.T, root string) {
			writeFixtureRestoreFile(t, filepath.Join(root, fixtureReviewName), []byte("{}"))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, journal := preparePairedFixture(t)
			test.tamper(t, root)
			pair := openPairedFixture(t, root, nil)
			step, err := pair.advance(t.Context(), journal.ReviewSHA256)
			pair.close()
			if step != (Step{}) || !errors.Is(err, repository.ErrConflict) {
				t.Fatalf("unreviewed identity allowed an exchange: %+v, %v", step, err)
			}
			assertFixtureCurrentPair(t, root, journal.Images.Before)
			assertFixtureStartupPending(t, root)
		})
	}
}

func TestFixturePairedRestoreCannotSubstituteEmptyServiceWitness(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	// The real recheck refuses an empty witness before opening the system
	// bus. Tests exercise the adapter without addressing any installed unit.
	recheck := func(ctx context.Context) error {
		return runtimecontrol.RecheckOfflineRestoreIsolation(ctx, runtimecontrol.RestoreIsolationWitness{})
	}
	pair, err := openFixtureRestorePair(t.Context(), root, recheck)
	if pair != nil {
		pair.close()
	}
	if pair != nil || err == nil || err.Error() != "RESTORE_SERVICE_EXCLUSION_UNPROVEN" {
		t.Fatalf("empty service witness was accepted: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatal("rejected custody admission created state", err)
	}
}

func preparePairedFixture(t *testing.T) (string, Journal) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []repository.Kind{repository.Manager, repository.Web} {
		parent := filepath.Join(root, string(kind))
		if err := os.Mkdir(parent, 0700); err != nil {
			t.Fatal(err)
		}
		name := string(kind) + ".db"
		prepared := filepath.Join(privateRestoreFixtureDirectory(t), name)
		for _, path := range []string{filepath.Join(parent, name), prepared} {
			if err := sqlite.Initialize(t.Context(), sqlite.Options{Path: path, Kind: kind, SoftwareVersion: "synthetic-test"}); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(prepared)
		if err != nil {
			t.Fatal(err)
		}
		writeFixtureRestoreFile(t, filepath.Join(parent, restoreInstallSpareName(testInstallJournal)), data)
	}
	pair := openPairedFixture(t, root, nil)
	defer pair.close()
	journal, err := pair.publish(t.Context(), testInstallJournal)
	if err != nil {
		t.Fatal(err)
	}
	return root, journal
}

func openPairedFixture(t *testing.T, root string, recheck func(context.Context) error) *fixtureRestorePair {
	t.Helper()
	if recheck == nil {
		recheck = func(ctx context.Context) error { return ctx.Err() }
	}
	pair, err := openFixtureRestorePair(t.Context(), root, recheck)
	if err != nil {
		t.Fatal(err)
	}
	return pair
}

func writeFixtureRestoreFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func openFixtureGate(t *testing.T, path string) (int, uint32) {
	t.Helper()
	owner := uint32(os.Geteuid())
	fd, err := openPairedStateRoot(owner, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return fd, owner
}

func assertFixtureStartupPending(t *testing.T, root string) {
	t.Helper()
	fd, owner := openFixtureGate(t, root)
	for range 2 {
		assertPairedStartupBlocked(t, fd, owner, errPairedInstallPending)
	}
}

func assertFixtureCurrentPair(t *testing.T, root string, expected Pair) {
	t.Helper()
	if installFixtureDigest(t, filepath.Join(root, "manager", "manager.db")) != expected.Manager ||
		installFixtureDigest(t, filepath.Join(root, "web", "web.db")) != expected.Web {
		t.Fatal("current SQLite pair did not match its reviewed state")
	}
}
