//go:build linux

package backupop

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func journalDirectoryFixture(t *testing.T) (journalStore, string) {
	t.Helper()
	path := t.TempDir()
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return journalStore{parent: fd, owner: uint32(os.Geteuid())}, path
}

func TestJournalPublicationAndTerminalRetry(t *testing.T) {
	s, _ := journalDirectoryFixture(t)
	j := journalFixture()
	if err := s.publishPending(j); err != nil {
		t.Fatal(err)
	}
	other := j
	other.Decision = Rollback
	if err := s.publishPending(other); !errors.Is(err, unix.EEXIST) {
		t.Fatalf("pending journal was replaceable: %v", err)
	}
	mixed := Pair{Manager: j.Images.Prepared.Manager, Web: j.Images.Before.Web}
	if err := s.finish(j, mixed); !errors.Is(err, errJournal) {
		t.Fatalf("mixed pair cleared guard: %v", err)
	}
	if got, err := s.resumePending(j.ReviewSHA256); err != nil || got != j {
		t.Fatalf("sealed pending journal = %#v, %v", got, err)
	}
	// Simulate stopping after the receipt was published but before clearing
	// the pending marker. Recovery must retain the receipt and finish once.
	receipt := "restore-install-complete-" + j.ID
	if err := s.publish(receipt, j); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := s.finish(j, j.Images.Prepared); err != nil {
			t.Fatalf("finish attempt %d: %v", attempt+1, err)
		}
	}
	if _, err := s.resumePending(j.ReviewSHA256); !errors.Is(err, unix.ENOENT) {
		t.Fatalf("pending marker survived completion: %v", err)
	}
	if got, err := s.read(receipt, j.ReviewSHA256); err != nil || got != j {
		t.Fatalf("terminal receipt = %#v, %v", got, err)
	}
}

func TestJournalRefusesLinkedPendingAndKeepsConflictingReceipt(t *testing.T) {
	s, path := journalDirectoryFixture(t)
	j := journalFixture()
	if err := os.Symlink("missing", filepath.Join(path, pendingName)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.resumePending(j.ReviewSHA256); !errors.Is(err, unix.ELOOP) {
		t.Fatalf("pending link was followed: %v", err)
	}
	if err := s.publishPending(j); !errors.Is(err, unix.EEXIST) {
		t.Fatalf("pending link was replaced: %v", err)
	}
	if err := os.Remove(filepath.Join(path, pendingName)); err != nil {
		t.Fatal(err)
	}
	if err := s.publishPending(j); err != nil {
		t.Fatal(err)
	}
	other := j
	other.Decision = Rollback
	if err := s.publish("restore-install-complete-"+j.ID, other); err != nil {
		t.Fatal(err)
	}
	if err := s.finish(j, j.Images.Prepared); !errors.Is(err, errJournal) {
		t.Fatalf("conflicting receipt was accepted: %v", err)
	}
	if got, err := s.resumePending(j.ReviewSHA256); err != nil || got != j {
		t.Fatalf("pending guard changed: %#v, %v", got, err)
	}
}
