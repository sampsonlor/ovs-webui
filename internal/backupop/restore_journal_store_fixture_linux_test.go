//go:build linux

package backupop

import (
	"errors"

	"golang.org/x/sys/unix"
)

const pendingName = "restore-install.pending"

// journalStore is scoped to the directory descriptor pinned by the paired
// startup gate. The coordinator holds that gate exclusively before creating
// this store, and holds both database guards before publishing a decision.
type journalStore struct {
	parent int
	owner  uint32
}

func (s journalStore) publishPending(j Journal) error {
	return s.publish(pendingName, j)
}

func (s journalStore) resumePending(review string) (Journal, error) {
	j, err := s.read(pendingName, review)
	if err != nil {
		return Journal{}, err
	}
	if err := unix.Fsync(s.parent); err != nil {
		return Journal{}, err
	}
	return j, nil
}

// finish durably records the terminal decision before clearing admission.
// The caller's observations must come from both closed and guarded databases,
// after their file and directory synchronizations and post-install checks.
func (s journalStore) finish(j Journal, observed Pair) error {
	if _, err := j.encode(); err != nil {
		return errJournal
	}
	step, err := Next(j.Decision, j.Images, observed)
	if err != nil || !step.Complete {
		return errJournal
	}
	receipt := "restore-install-complete-" + j.ID
	current, err := s.read(pendingName, j.ReviewSHA256)
	if errors.Is(err, unix.ENOENT) {
		return s.verifyTerminal(receipt, j)
	}
	if err != nil || current != j {
		return errJournal
	}
	if err := s.publish(receipt, j); err != nil {
		if !errors.Is(err, unix.EEXIST) {
			return err
		}
		if err := s.verifyTerminal(receipt, j); err != nil {
			return err
		}
	}
	if err := unix.Unlinkat(s.parent, pendingName, 0); err != nil {
		return err
	}
	return unix.Fsync(s.parent)
}

func (s journalStore) verifyTerminal(name string, j Journal) error {
	prior, err := s.read(name, j.ReviewSHA256)
	if err != nil || prior != j {
		return errJournal
	}
	// A preceding process can die between rename and directory sync.
	return unix.Fsync(s.parent)
}

func (s journalStore) read(name, review string) (Journal, error) {
	content, err := privateRestoreRecords(s).read(name, maxJournalBytes)
	if err != nil {
		return Journal{}, err
	}
	return decodeJournal(content, review)
}

func (s journalStore) publish(name string, j Journal) error {
	content, err := j.encode()
	if err != nil {
		return errJournal
	}
	return privateRestoreRecords(s).publish(name, content)
}
