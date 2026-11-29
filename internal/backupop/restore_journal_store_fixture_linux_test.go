//go:build linux

package backupop

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"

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

func (s journalStore) safeParent() bool {
	var st unix.Stat_t
	return uint32(os.Geteuid()) == s.owner && unix.Fstat(s.parent, &st) == nil &&
		st.Uid == s.owner && st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Mode&0022 == 0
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
	if !s.safeParent() {
		return Journal{}, errJournal
	}
	const flags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	fd, err := unix.Openat(s.parent, name, flags, 0)
	if err != nil {
		return Journal{}, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Uid != s.owner || st.Nlink != 1 ||
		st.Mode != unix.S_IFREG|0600 || st.Size < 1 || st.Size > maxJournalBytes {
		return Journal{}, errJournal
	}
	content, err := io.ReadAll(io.LimitReader(file, maxJournalBytes+1))
	if err != nil || int64(len(content)) != st.Size {
		return Journal{}, errJournal
	}
	return decodeJournal(content, review)
}

func (s journalStore) publish(name string, j Journal) error {
	content, err := j.encode()
	if err != nil || !s.safeParent() {
		return errJournal
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	temp := ".restore-install-" + hex.EncodeToString(nonce[:])
	const flags = unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL | unix.O_CLOEXEC | unix.O_NOFOLLOW
	fd, err := unix.Openat(s.parent, temp, flags, 0600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(s.parent, temp, 0)
	file := os.NewFile(uintptr(fd), temp)
	if err := writePrivateJournal(file, content); err != nil {
		return err
	}
	if err := unix.Renameat2(s.parent, temp, s.parent, name, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	// A visible decision stays in place when synchronization fails. No
	// database replacement can be attempted without a successful sync.
	return unix.Fsync(s.parent)
}

func writePrivateJournal(file *os.File, content []byte) (result error) {
	defer func() {
		result = errors.Join(result, file.Close())
	}()
	if err := file.Chmod(0600); err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		return err
	}
	return file.Sync()
}
