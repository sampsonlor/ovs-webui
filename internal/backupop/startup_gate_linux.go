//go:build linux

package backupop

import (
	"errors"

	"golang.org/x/sys/unix"
)

const (
	CanonicalManagerDatabase = "/var/lib/ovs-webui/manager/manager.db"
	CanonicalWebDatabase     = "/var/lib/ovs-webui/web/web.db"
	pairedInstallPending     = "restore-install.pending"
)

var (
	errPairedInstallPending     = errors.New("RESTORE_INSTALL_PENDING")
	errPairedInstallUnavailable = errors.New("RESTORE_INSTALL_UNAVAILABLE")
)

// HoldPairedStartup keeps the canonical Manager and Web services out of an
// offline pair installation. The caller releases the lease after closing its
// own store. A noncanonical database retains its ordinary per-store admission.
func HoldPairedStartup(database string) (func(), error) {
	if database != CanonicalManagerDatabase && database != CanonicalWebDatabase {
		return func() {}, nil
	}
	root, err := openCanonicalPairedStateRoot()
	if errors.Is(err, unix.ENOENT) {
		return func() {}, nil
	}
	if err != nil {
		return nil, errPairedInstallUnavailable
	}
	defer unix.Close(root)
	return holdPairedStartup(root, 0)
}

func openCanonicalPairedStateRoot() (int, error) {
	return openPairedStateRoot(0, "/", "var", "lib", "ovs-webui")
}

// Pin the existing directory without following any symlink. The intermediate
// directory handles require search, without requiring directory listing rights.
func openPairedStateRoot(owner uint32, start string, components ...string) (int, error) {
	const flags = unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open(start, flags, 0)
	if err != nil {
		return -1, err
	}
	for _, component := range components {
		if _, err := pairedStateDirectory(fd, owner); err != nil {
			_ = unix.Close(fd)
			return -1, err
		}
		next, err := unix.Openat(fd, component, flags, 0)
		_ = unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

func pairedStateDirectory(fd int, owner uint32) (uint32, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Uid != owner || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0022 != 0 {
		return 0, errPairedInstallUnavailable
	}
	return st.Mode, nil
}

func holdPairedStartup(root int, owner uint32) (func(), error) {
	mode, err := pairedStateDirectory(root, owner)
	if err != nil {
		return nil, err
	}
	// Ordinary search-only layouts remain usable. The future installer must
	// reject such layouts before publishing a pending journal because both
	// service owners must be able to hold the same directory lock.
	if !pairedStateLockable(mode) {
		if err := checkPairedInstallPending(root, owner); err != nil {
			return nil, err
		}
		return func() {}, nil
	}
	fd, err := lockPairedStateRoot(root, owner, unix.LOCK_SH)
	if err != nil {
		return nil, err
	}
	if err := checkPairedInstallPending(root, owner); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return func() { _ = unix.Close(fd) }, nil
}

func pairedStateLockable(mode uint32) bool {
	// Require read and search for both owners independently of supplementary groups.
	return mode&0005 == 0005
}

func lockPairedStateRoot(root int, owner uint32, lock int) (int, error) {
	mode, err := pairedStateDirectory(root, owner)
	if err != nil || !pairedStateLockable(mode) {
		return -1, errPairedInstallUnavailable
	}
	fd, err := unix.Openat(root, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, errPairedInstallUnavailable
	}
	if err := unix.Flock(fd, lock|unix.LOCK_NB); err != nil {
		_ = unix.Close(fd)
		if errors.Is(err, unix.EWOULDBLOCK) {
			return -1, errPairedInstallPending
		}
		return -1, errPairedInstallUnavailable
	}
	return fd, nil
}

func checkPairedInstallPending(root int, owner uint32) error {
	var st unix.Stat_t
	err := unix.Fstatat(root, pairedInstallPending, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil || st.Uid != owner || st.Mode != unix.S_IFREG|0600 || st.Nlink != 1 {
		return errPairedInstallUnavailable
	}
	// Even a truncated or recovered journal blocks both services. Neither
	// service needs to open, interpret, or disclose its contents.
	return errPairedInstallPending
}
