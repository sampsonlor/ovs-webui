//go:build linux

package backupop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"golang.org/x/sys/unix"
)

type custodyObject struct {
	Filesystem [2]int32 `json:"filesystem"`
	Inode      uint64   `json:"inode"`
	BirthSec   int64    `json:"birth_sec"`
	BirthNano  uint32   `json:"birth_nsec"`
	Mode       uint32   `json:"mode"`
	UID        uint32   `json:"uid"`
	GID        uint32   `json:"gid"`
	Attributes string   `json:"attributes_sha256"`
}

type custodySlotEvidence struct {
	Directory custodyObject `json:"directory"`
	Guard     custodyObject `json:"guard"`
	Image     custodyObject `json:"image"`
	ImageHash string        `json:"image_sha256"`
}

type custodySlot struct {
	closedInstallSlot
	image      *os.File
	guardState unix.Stat_t
	imageState unix.Stat_t
	imageHash  string
}

func (s custodySlot) close() {
	for _, f := range []*os.File{s.image, s.guard, s.directory} {
		if f != nil {
			_ = f.Close()
		}
	}
}

func openCustodySlot(ctx context.Context, root int, kind repository.Kind, web restoreOwner) (*custodySlot, error) {
	slot := &custodySlot{closedInstallSlot: closedInstallSlot{kind: kind}}
	fd, err := unix.Openat(root, string(kind), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, repository.ErrUnavailable
	}
	slot.directory = os.NewFile(uintptr(fd), string(kind))
	keep := false
	defer func() {
		if !keep {
			slot.close()
		}
	}()
	directory, err := slot.directoryState(root, web)
	if err != nil {
		return nil, err
	}
	owner := uint32(0)
	if kind == repository.Web {
		owner = web.uid
	}
	name := string(kind) + ".db"
	slot.guard, err = openRestoreFileAt(fd, name+".lock", owner, true)
	if err != nil {
		return nil, err
	}
	var image unix.Stat_t
	if unix.Fstat(int(slot.guard.Fd()), &slot.guardState) != nil ||
		unix.Fstatat(fd, name, &image, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		slot.guardState.Mode != unix.S_IFREG|0600 || slot.guardState.Uid != owner || slot.guardState.Nlink != 1 || slot.guardState.Size != 0 ||
		!custodyFileGroup(kind, slot.guardState.Gid, web.gid) || !custodyFileGroup(kind, image.Gid, web.gid) ||
		image.Dev != directory.Dev || slot.guardState.Dev != directory.Dev {
		return nil, repository.ErrConflict
	}
	slot.owner = restoreOwner{owner, image.Gid}
	slot.image, slot.imageState, err = slot.openImage(name)
	if err != nil {
		return nil, err
	}
	if !sameInstallImage(image, slot.imageState, false) || !slot.filesUnchanged() {
		return nil, repository.ErrConflict
	}
	hash := sha256.New()
	count, err := io.Copy(hash, restoreReader{ctx, io.LimitReader(slot.image, image.Size+1)})
	if ctx.Err() != nil {
		return nil, repository.ErrCanceled
	}
	if err != nil || count != image.Size || !slot.filesUnchanged() {
		return nil, repository.ErrConflict
	}
	slot.imageHash = hex.EncodeToString(hash.Sum(nil))
	keep = true
	return slot, nil
}

func custodyFileGroup(kind repository.Kind, gid, webGID uint32) bool {
	return gid == webGID || kind == repository.Manager && gid == 0
}

func (s custodySlot) directoryState(root int, web restoreOwner) (unix.Stat_t, error) {
	var dir, linked unix.Stat_t
	if unix.Fstat(int(s.directory.Fd()), &dir) != nil || dir.Mode != unix.S_IFDIR|0700 ||
		unix.Fstatat(root, string(s.kind), &linked, unix.AT_SYMLINK_NOFOLLOW) != nil || !sameInstallImage(dir, linked, false) {
		return dir, repository.ErrConflict
	}
	owner := restoreOwner{dir.Uid, dir.Gid}
	if s.kind == repository.Manager && (owner.uid != 0 || !custodyFileGroup(s.kind, owner.gid, web.gid)) ||
		s.kind == repository.Web && owner != web && owner != (restoreOwner{}) {
		return dir, repository.ErrConflict
	}
	return dir, nil
}

func (s custodySlot) filesUnchanged() bool {
	name := string(s.kind) + ".db"
	return s.guardUnchanged() && s.imageMatches(name, s.image, s.imageState, false)
}

func (s custodySlot) guardUnchanged() bool {
	var held, linked unix.Stat_t
	name := string(s.kind) + ".db"
	return unix.Fstat(int(s.guard.Fd()), &held) == nil && sameInstallImage(held, s.guardState, false) &&
		unix.Fstatat(int(s.directory.Fd()), name+".lock", &linked, unix.AT_SYMLINK_NOFOLLOW) == nil &&
		sameInstallImage(held, linked, false) && unix.Flock(int(s.guard.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil
}

func (s custodySlot) inspect(root int, web restoreOwner) (custodySlotEvidence, bool, error) {
	var result custodySlotEvidence
	dir, err := s.directoryState(root, web)
	if err != nil || !s.filesUnchanged() || dir.Dev != s.imageState.Dev || dir.Dev != s.guardState.Dev {
		return result, false, repository.ErrConflict
	}
	for _, member := range []struct {
		file *os.File
		stat unix.Stat_t
		meta *custodyObject
	}{{s.directory, dir, &result.Directory}, {s.guard, s.guardState, &result.Guard}, {s.image, s.imageState, &result.Image}} {
		if *member.meta, err = inspectCustodyObject(member.file, member.stat); err != nil {
			return custodySlotEvidence{}, false, err
		}
	}
	if latest, err := s.directoryState(root, web); err != nil || !sameInstallImage(dir, latest, false) || !s.filesUnchanged() {
		return custodySlotEvidence{}, false, repository.ErrConflict
	}
	result.ImageHash = s.imageHash
	held := s.kind == repository.Web && dir.Uid == 0
	if held {
		// The recorded layout has the original Web directory owner. The
		// custody state is reported separately from this stable fingerprint.
		result.Directory.UID, result.Directory.GID = web.uid, web.gid
	}
	return result, held, nil
}

func inspectCustodyLayout(root *os.File, manager, web *custodySlot, owner restoreOwner) (string, bool, error) {
	layout, held, err := observeCustodyLayout(root, manager, web, owner)
	if err != nil {
		return "", false, err
	}
	digest, err := layout.digest()
	return digest, held, err
}

type custodyLayout struct {
	Root    custodyObject       `json:"root"`
	Manager custodySlotEvidence `json:"manager"`
	Web     custodySlotEvidence `json:"web"`
}

func observeCustodyLayout(root *os.File, manager, web *custodySlot, owner restoreOwner) (custodyLayout, bool, error) {
	var state unix.Stat_t
	fd := int(root.Fd())
	if unix.Fstat(fd, &state) != nil || state.Uid != 0 || state.Mode&unix.S_IFMT != unix.S_IFDIR ||
		state.Mode&0022 != 0 || !pairedStateLockable(state.Mode) {
		return custodyLayout{}, false, repository.ErrUnavailable
	}
	parent, err := inspectCustodyObject(root, state)
	if err != nil {
		return custodyLayout{}, false, err
	}
	first, _, err := manager.inspect(fd, owner)
	if err != nil {
		return custodyLayout{}, false, err
	}
	second, held, err := web.inspect(fd, owner)
	if err != nil {
		return custodyLayout{}, false, err
	}
	return custodyLayout{parent, first, second}, held, nil
}

func (layout custodyLayout) digest() (string, error) {
	wire, err := json.Marshal(layout)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(wire)
	return hex.EncodeToString(sum[:]), nil
}

func inspectCustodyObject(file *os.File, expected unix.Stat_t) (custodyObject, error) {
	fd := int(file.Fd())
	var fs unix.Statfs_t
	var stx unix.Statx_t
	// The ext4 filesystem token comes from its on-disk UUID. Unlike a
	// device or mount number, it can be compared after a new boot.
	const wanted = unix.STATX_INO | unix.STATX_BTIME
	if unix.Fstatfs(fd, &fs) != nil || fs.Type != unix.EXT4_SUPER_MAGIC || fs.Fsid.Val == ([2]int32{}) ||
		unix.Statx(fd, "", unix.AT_EMPTY_PATH, wanted, &stx) != nil || stx.Mask&wanted != wanted ||
		stx.Ino != expected.Ino || stx.Btime.Sec <= 0 {
		return custodyObject{}, repository.ErrUnavailable
	}
	attributes, err := custodyAttributes(fd)
	var after unix.Stat_t
	if err != nil || unix.Fstat(fd, &after) != nil || !sameInstallImage(expected, after, false) {
		return custodyObject{}, repository.ErrConflict
	}
	return custodyObject{fs.Fsid.Val, stx.Ino, stx.Btime.Sec, stx.Btime.Nsec, after.Mode, after.Uid, after.Gid, attributes}, nil
}

func custodyAttributes(fd int) (string, error) {
	var values [3]string
	var data [8192]byte
	for i, key := range [...]string{"security.selinux", "system.posix_acl_access", "system.posix_acl_default"} {
		n, err := unix.Fgetxattr(fd, key, data[:])
		if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP) {
			continue
		}
		if err != nil {
			return "", err
		}
		digest := sha256.Sum256(data[:n])
		values[i] = hex.EncodeToString(digest[:])
	}
	wire, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(wire)
	return hex.EncodeToString(digest[:]), nil
}
