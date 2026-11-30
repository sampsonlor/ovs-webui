//go:build linux

package backupop

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"golang.org/x/sys/unix"
)

// The caller holds the exclusive paired startup lock for parent.
type privateRestoreRecords struct {
	parent int
	owner  uint32
}

func (s privateRestoreRecords) safeParent() bool {
	_, err := pairedStateDirectory(s.parent, s.owner)
	return uint32(os.Geteuid()) == s.owner && err == nil
}

func (s privateRestoreRecords) read(name string, limit int) ([]byte, error) {
	if !s.safeParent() {
		return nil, repository.ErrUnavailable
	}
	fd, err := unix.Openat(s.parent, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	var before, after, linked unix.Stat_t
	if unix.Fstat(fd, &before) != nil || before.Uid != s.owner || before.Nlink != 1 ||
		before.Mode != unix.S_IFREG|0600 || before.Size < 1 || before.Size > int64(limit) {
		return nil, repository.ErrConflict
	}
	content, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || int64(len(content)) != before.Size ||
		unix.Fstat(fd, &after) != nil || !sameInstallImage(before, after, false) ||
		unix.Fstatat(s.parent, name, &linked, unix.AT_SYMLINK_NOFOLLOW) != nil || !sameInstallImage(after, linked, false) {
		return nil, repository.ErrConflict
	}
	return content, nil
}

func (s privateRestoreRecords) publish(name string, content []byte) error {
	if !s.safeParent() {
		return repository.ErrUnavailable
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	temp := ".restore-record-" + hex.EncodeToString(nonce[:])
	fd, err := unix.Openat(s.parent, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(s.parent, temp, 0)
	if err := writePrivateRestoreRecord(os.NewFile(uintptr(fd), temp), content); err != nil {
		return err
	}
	if err := unix.Renameat2(s.parent, temp, s.parent, name, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	// Preserve the visible intent if its directory sync fails. A retry can
	// verify and synchronize the same record before performing any effect.
	if unix.Fsync(s.parent) != nil {
		return repository.ErrCommitUnknown
	}
	return nil
}

func writePrivateRestoreRecord(file *os.File, content []byte) (result error) {
	defer func() { result = errors.Join(result, file.Close()) }()
	if err := file.Chmod(0600); err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		return err
	}
	return file.Sync()
}
