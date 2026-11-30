package runtimecontrol

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"

	"golang.org/x/sys/unix"
)

var restoreBootID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\n$`)

// ObserveOfflineRestoreIsolation reads both fixed product units and their
// persistent start exclusions. The caller arranges the exclusions separately.
func ObserveOfflineRestoreIsolation(ctx context.Context) (RestoreIsolationWitness, error) {
	return systemRestoreIsolation().observe(ctx)
}

// RecheckOfflineRestoreIsolation must succeed after acquiring the exclusive
// pair gate, before taking custody of either owner directory. Subsequent
// irreversible decisions require the caller to preserve the verified exclusion.
func RecheckOfflineRestoreIsolation(ctx context.Context, prior RestoreIsolationWitness) error {
	return systemRestoreIsolation().recheck(ctx, prior)
}

func systemRestoreIsolation() restoreIsolationObserver {
	return restoreIsolationObserver{
		bus:    &systemdSupervisor{call: callSystemBus},
		host:   restoreHostIdentity,
		mask:   persistentRestoreMask,
		cgroup: emptyRestoreCgroup,
	}
}

func restoreHostIdentity() (restoreHostProof, bool) {
	var proof restoreHostProof
	if os.Geteuid() != 0 || !trustedBusSocket() {
		return proof, false
	}
	for _, source := range []struct {
		self, manager string
		stamp         *restoreNamespaceProof
	}{
		{"/proc/self/ns/mnt", "/proc/1/ns/mnt", &proof.mount},
		{"/proc/self/ns/cgroup", "/proc/1/ns/cgroup", &proof.cgroups},
		{"/", "/proc/1/root", nil},
	} {
		var self, manager unix.Stat_t
		if unix.Stat(source.self, &self) != nil || unix.Stat(source.manager, &manager) != nil ||
			self.Dev != manager.Dev || self.Ino != manager.Ino {
			return proof, false
		}
		if source.stamp != nil {
			*source.stamp = restoreNamespaceStamp(self)
		}
	}
	var socket unix.Stat_t
	if unix.Lstat(busSocket, &socket) != nil || socket.Mode&unix.S_IFMT != unix.S_IFSOCK || socket.Uid != 0 {
		return proof, false
	}
	proof.busSocket = restoreStamp(socket)
	boot, err := os.OpenFile("/proc/sys/kernel/random/boot_id", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return proof, false
	}
	defer boot.Close()
	data, err := io.ReadAll(io.LimitReader(boot, 38))
	if err != nil || !restoreBootID.Match(data) {
		return proof, false
	}
	proof.boot = string(data)
	return proof, true
}

func persistentRestoreMask(unit productUnit) (restoreFileProof, bool) {
	// Qualify the installed package files separately from the active mask.
	if !verifyProductFiles(unit, "/usr/lib/systemd/system/"+unit.name) || !trustedParents("/dev/null") {
		return restoreFileProof{}, false
	}
	var null unix.Stat_t
	if unix.Lstat("/dev/null", &null) != nil || null.Mode&unix.S_IFMT != unix.S_IFCHR || null.Uid != 0 ||
		unix.Major(null.Rdev) != 1 || unix.Minor(null.Rdev) != 3 {
		return restoreFileProof{}, false
	}
	fd, ok := openRestoreEvidenceDir(restoreMaskDirectory)
	if !ok {
		return restoreFileProof{}, false
	}
	defer unix.Close(fd)
	var filesystem unix.Statfs_t
	if unix.Fstatfs(fd, &filesystem) != nil || !durableMaskFilesystem(int64(filesystem.Type)) {
		return restoreFileProof{}, false
	}
	return restoreMaskLink(fd, unit.name, 0)
}

func durableMaskFilesystem(kind int64) bool {
	switch kind {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC:
		return true
	default:
		return false
	}
}

func restoreMaskLink(dir int, name string, owner uint32) (restoreFileProof, bool) {
	var before, after unix.Stat_t
	if unix.Fstatat(dir, name, &before, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		before.Mode&unix.S_IFMT != unix.S_IFLNK || before.Uid != owner || before.Nlink != 1 {
		return restoreFileProof{}, false
	}
	buf := make([]byte, len("/dev/null")+1)
	n, err := unix.Readlinkat(dir, name, buf)
	if err != nil || n != len("/dev/null") || string(buf[:n]) != "/dev/null" ||
		unix.Fstatat(dir, name, &after, unix.AT_SYMLINK_NOFOLLOW) != nil || restoreStamp(before) != restoreStamp(after) {
		return restoreFileProof{}, false
	}
	return restoreStamp(before), true
}

func emptyRestoreCgroup(unit productUnit, reported string) (restoreFileProof, bool) {
	parent, ok := openRestoreEvidenceDir("/sys/fs/cgroup/system.slice")
	if !ok {
		return restoreFileProof{}, false
	}
	defer unix.Close(parent)
	var filesystem unix.Statfs_t
	if unix.Fstatfs(parent, &filesystem) != nil || filesystem.Type != unix.CGROUP2_SUPER_MAGIC {
		return restoreFileProof{}, false
	}
	fd, err := unix.Openat(parent, unit.name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) && reported == "" {
		return restoreFileProof{}, true
	}
	if err != nil {
		return restoreFileProof{}, false
	}
	defer unix.Close(fd)
	var group, current unix.Stat_t
	if !restoreEvidenceDir(fd, &group) || unix.Fstatfs(fd, &filesystem) != nil || filesystem.Type != unix.CGROUP2_SUPER_MAGIC {
		return restoreFileProof{}, false
	}
	events, err := unix.Openat(fd, "cgroup.events", unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return restoreFileProof{}, false
	}
	file := os.NewFile(uintptr(events), "cgroup.events")
	defer file.Close()
	var info unix.Stat_t
	if unix.Fstat(events, &info) != nil || info.Uid != 0 || info.Mode&unix.S_IFMT != unix.S_IFREG ||
		info.Mode&0022 != 0 || unix.Fstatfs(events, &filesystem) != nil || filesystem.Type != unix.CGROUP2_SUPER_MAGIC {
		return restoreFileProof{}, false
	}
	data, err := io.ReadAll(io.LimitReader(file, 513))
	if err != nil || len(data) > 512 || !emptyRestoreGroupEvents(string(data)) ||
		unix.Fstatat(parent, unit.name, &current, unix.AT_SYMLINK_NOFOLLOW) != nil || restoreStamp(group) != restoreStamp(current) {
		return restoreFileProof{}, false
	}
	return restoreStamp(group), true
}

func openRestoreEvidenceDir(path string) (int, bool) {
	if !trustedParents(path + "/.") {
		return -1, false
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, false
	}
	var info unix.Stat_t
	if !restoreEvidenceDir(fd, &info) {
		_ = unix.Close(fd)
		return -1, false
	}
	return fd, true
}

func restoreEvidenceDir(fd int, info *unix.Stat_t) bool {
	return unix.Fstat(fd, info) == nil && info.Uid == 0 && info.Mode&unix.S_IFMT == unix.S_IFDIR && info.Mode&0022 == 0
}

func restoreStamp(st unix.Stat_t) restoreFileProof {
	return restoreFileProof{uint64(st.Dev), uint64(st.Ino), int64(st.Ctim.Sec), int64(st.Ctim.Nsec)}
}

func restoreNamespaceStamp(st unix.Stat_t) restoreNamespaceProof {
	// nsfs can recreate the stat inode and its timestamps between lookups.
	// The namespace retains the same filesystem device and inode number.
	return restoreNamespaceProof{uint64(st.Dev), uint64(st.Ino)}
}
