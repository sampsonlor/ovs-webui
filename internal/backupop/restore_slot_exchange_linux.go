//go:build linux

package backupop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"golang.org/x/sys/unix"
)

// closedInstallSlot is the coordinator's filesystem-local dispatch boundary.
// The caller must already hold the exclusive pair admission lease and both
// owner guards, have authenticated a durable pending decision and both closed
// images, and pinned the original slot directory under private custody. The
// same owner guard inode stays in place throughout the exchange.
type closedInstallSlot struct {
	directory, guard *os.File
	kind             repository.Kind
	owner            restoreOwner
}

func restoreInstallSpareName(journalID string) string {
	id, err := hex.DecodeString(journalID)
	if err != nil || len(id) != 16 || hex.EncodeToString(id) != journalID {
		return ""
	}
	return ".restore-install-" + journalID + ".db"
}

// exchange installs one authenticated spare and retains the displaced image
// at the spare name. A repeated call with the original expected digest never
// exchanges the names back. The coordinator handles outcome uncertainty by
// reobserving both stores under the pending journal and both guards.
func (s closedInstallSlot) exchange(ctx context.Context, journalID, expected, desired string) error {
	spare := restoreInstallSpareName(journalID)
	if s.kind != repository.Manager && s.kind != repository.Web || spare == "" ||
		!validRestoreDigest(expected) || !validRestoreDigest(desired) || expected == desired {
		return repository.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return repository.ErrCanceled
	}
	name := string(s.kind) + ".db"
	if !s.guarded(name) {
		return repository.ErrUnavailable
	}
	current, before, err := s.openImage(name)
	if err != nil {
		return err
	}
	defer current.Close()
	next, prepared, err := s.openImage(spare)
	if err != nil {
		return err
	}
	defer next.Close()
	if before.Dev != prepared.Dev || before.Ino == prepared.Ino ||
		!s.imageMatches(name, current, before, false) || !s.imageMatches(spare, next, prepared, false) {
		return repository.ErrUnavailable
	}
	for _, image := range []struct {
		file   *os.File
		state  unix.Stat_t
		digest string
	}{{current, before, expected}, {next, prepared, desired}} {
		hash := sha256.New()
		n, err := io.Copy(hash, restoreReader{ctx, io.LimitReader(image.file, image.state.Size+1)})
		if ctx.Err() != nil {
			return repository.ErrCanceled
		}
		if err != nil || n != image.state.Size {
			return repository.ErrUnavailable
		}
		if hex.EncodeToString(hash.Sum(nil)) != image.digest {
			return repository.ErrConflict
		}
		if image.file.Sync() != nil {
			return repository.ErrUnavailable
		}
	}
	fd := int(s.directory.Fd())
	if s.directory.Sync() != nil || !s.guarded(name) ||
		!s.imageMatches(name, current, before, false) || !s.imageMatches(spare, next, prepared, false) {
		return repository.ErrUnavailable
	}
	if ctx.Err() != nil {
		return repository.ErrCanceled
	}
	if err := unix.Renameat2(fd, spare, fd, name, unix.RENAME_EXCHANGE); err != nil {
		return repository.ErrCommitUnknown
	}
	if s.directory.Sync() != nil || !s.guarded(name) ||
		!s.imageMatches(name, next, prepared, true) || !s.imageMatches(spare, current, before, true) {
		return repository.ErrCommitUnknown
	}
	return nil
}

func (s closedInstallSlot) guarded(name string) bool {
	if s.directory == nil || s.guard == nil {
		return false
	}
	var dir, held, linked unix.Stat_t
	fd, guardFD := int(s.directory.Fd()), int(s.guard.Fd())
	return unix.Fstat(fd, &dir) == nil && dir.Uid == uint32(os.Geteuid()) && dir.Mode == unix.S_IFDIR|0700 &&
		unix.Fstat(guardFD, &held) == nil && s.privateFile(held) && held.Size == 0 &&
		unix.Fstatat(fd, name+".lock", &linked, unix.AT_SYMLINK_NOFOLLOW) == nil && sameInstallImage(held, linked, false) &&
		unix.Flock(guardFD, unix.LOCK_EX|unix.LOCK_NB) == nil
}

func (s closedInstallSlot) openImage(name string) (*os.File, unix.Stat_t, error) {
	var state unix.Stat_t
	const flags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	fd, err := unix.Openat(int(s.directory.Fd()), name, flags, 0)
	if err != nil {
		return nil, state, repository.ErrUnavailable
	}
	if unix.Fstat(fd, &state) != nil || !s.privateFile(state) || state.Size <= 0 || state.Size > sqlite.MaxBackupPairDatabaseBytes {
		_ = unix.Close(fd)
		return nil, state, repository.ErrUnavailable
	}
	// A cooperative SQLite .lock alone cannot exclude a previously opened
	// file descriptor or mapping. Require the kernel's exclusive file lease
	// before reading either image. Unsupported filesystems fail closed.
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETLEASE, unix.F_WRLCK); err != nil {
		_ = unix.Close(fd)
		return nil, state, repository.ErrUnavailable
	}
	return os.NewFile(uintptr(fd), name), state, nil
}

func (s closedInstallSlot) imageMatches(name string, file *os.File, prior unix.Stat_t, exchanged bool) bool {
	var descriptor, linked unix.Stat_t
	fd := int(s.directory.Fd())
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := unix.Fstatat(fd, name+suffix, &linked, unix.AT_SYMLINK_NOFOLLOW); !errors.Is(err, unix.ENOENT) {
			return false
		}
	}
	lease, err := unix.FcntlInt(file.Fd(), unix.F_GETLEASE, 0)
	return err == nil && lease == unix.F_WRLCK && unix.Fstat(int(file.Fd()), &descriptor) == nil &&
		sameInstallImage(descriptor, prior, exchanged) &&
		unix.Fstatat(fd, name, &linked, unix.AT_SYMLINK_NOFOLLOW) == nil && sameInstallImage(descriptor, linked, false)
}

func (s closedInstallSlot) privateFile(state unix.Stat_t) bool {
	return state.Mode == unix.S_IFREG|0600 && state.Uid == s.owner.uid && state.Gid == s.owner.gid && state.Nlink == 1
}

func sameInstallImage(left, right unix.Stat_t, exchanged bool) bool {
	return left.Dev == right.Dev && left.Ino == right.Ino && left.Mode == right.Mode && left.Nlink == right.Nlink &&
		left.Uid == right.Uid && left.Gid == right.Gid && left.Size == right.Size && left.Mtim == right.Mtim &&
		(exchanged || left.Ctim == right.Ctim)
}
