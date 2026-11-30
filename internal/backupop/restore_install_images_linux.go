//go:build linux

package backupop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"golang.org/x/sys/unix"
)

// Both original and prepared images are retained during an exchange. The
// spare lives in a root-only sibling directory on the same filesystem as both
// canonical slots, including after custody has been returned.
type restoreInstallImages struct {
	slots [2]*custodySlot
	spare [2]pinnedRestoreInstallImage
}

type pinnedRestoreInstallImage struct {
	file     *os.File
	state    unix.Stat_t
	evidence restoreInstallImage
}

var restoreInstallKinds = [...]repository.Kind{repository.Manager, repository.Web}

func (images *restoreInstallImages) close() {
	for index, slot := range images.slots {
		if slot != nil {
			slot.close()
		}
		if images.spare[index].file != nil {
			_ = images.spare[index].file.Close()
		}
	}
}

func openRestoreInstallCanonicalPair(ctx context.Context, root *os.File, owner restoreOwner) (*restoreInstallImages, error) {
	images := &restoreInstallImages{}
	for index, kind := range restoreInstallKinds {
		slot, err := openCustodySlot(ctx, int(root.Fd()), kind, owner)
		if err != nil {
			images.close()
			return nil, err
		}
		images.slots[index] = slot
	}
	return images, nil
}

func (images *restoreInstallImages) openSpares(ctx context.Context, store *os.File) error {
	for index, slot := range images.slots {
		name := string(slot.kind) + ".db"
		container := slot.closedInstallSlot
		container.directory = store
		file, state, err := container.openImage(name)
		if err != nil {
			return err
		}
		images.spare[index].file = file
		images.spare[index].state = state
		identity, err := inspectCustodyObject(file, state)
		if err != nil || state.Dev != slot.imageState.Dev || state.Ino == slot.imageState.Ino {
			return repository.ErrConflict
		}
		hash := sha256.New()
		n, err := io.Copy(hash, restoreReader{ctx, io.LimitReader(file, state.Size+1)})
		if ctx.Err() != nil {
			return repository.ErrCanceled
		}
		if err != nil || n != state.Size || !container.imageMatches(name, file, state, false) {
			return repository.ErrConflict
		}
		images.spare[index].evidence = restoreInstallImage{identity, hex.EncodeToString(hash.Sum(nil))}
	}
	return nil
}

func (images *restoreInstallImages) observe(root, store *os.File, owner restoreOwner, plan *restoreInstallPlan) ([2]bool, bool, error) {
	var swapped [2]bool
	current, held, err := observeCustodyLayout(root, images.slots[0], images.slots[1], owner)
	if err != nil {
		return swapped, held, err
	}
	original := [...]custodySlotEvidence{plan.Original.Manager, plan.Original.Web}
	for index, live := range [...]custodySlotEvidence{current.Manager, current.Web} {
		base, candidate := original[index], plan.Prepared[index]
		before := restoreInstallImage{base.Image, base.ImageHash}
		active := restoreInstallImage{live.Image, live.ImageHash}
		slot, spare := images.slots[index], images.spare[index]
		container := slot.closedInstallSlot
		container.directory = store
		if current.Root != plan.Original.Root || live.Directory != base.Directory || live.Guard != base.Guard ||
			!container.imageMatches(string(slot.kind)+".db", spare.file, spare.state, false) {
			return swapped, held, repository.ErrConflict
		}
		switch {
		case active == before && spare.evidence == candidate:
		case active == candidate && spare.evidence == before:
			swapped[index] = true
		default:
			return swapped, held, repository.ErrConflict
		}
	}
	return swapped, held, nil
}

func (images *restoreInstallImages) exchange(index int, store *os.File) error {
	slot, spare := images.slots[index], images.spare[index]
	name := string(slot.kind) + ".db"
	container := slot.closedInstallSlot
	container.directory = store
	if slot.image.Sync() != nil || spare.file.Sync() != nil ||
		slot.directory.Sync() != nil || store.Sync() != nil ||
		!slot.filesUnchanged() || !container.imageMatches(name, spare.file, spare.state, false) {
		return repository.ErrUnavailable
	}
	if unix.Renameat2(int(store.Fd()), name, int(slot.directory.Fd()), name, unix.RENAME_EXCHANGE) != nil {
		return repository.ErrCommitUnknown
	}
	if slot.directory.Sync() != nil || store.Sync() != nil ||
		!slot.guardUnchanged() || !slot.imageMatches(name, spare.file, spare.state, true) ||
		!container.imageMatches(name, slot.image, slot.imageState, true) {
		return repository.ErrCommitUnknown
	}
	return nil
}

func copyPreparedInstallImage(ctx context.Context, destination *os.File, sourceRoot string, slot *custodySlot, expected PreparedRestoreSlot) error {
	name := string(slot.kind) + ".db"
	if expected.File != string(slot.kind)+"/"+name || expected.UID != slot.owner.uid {
		return repository.ErrConflict
	}
	source := filepath.Join(sourceRoot, expected.File)
	input, err := openRestoreFile(source, expected.UID, false)
	if err != nil {
		return err
	}
	defer input.Close()
	var before unix.Stat_t
	if unix.Fstat(int(input.Fd()), &before) != nil || before.Gid != expected.GID || before.Size <= 0 ||
		before.Size > sqlite.MaxBackupPairDatabaseBytes || !samePublishedImage(source, before) {
		return repository.ErrConflict
	}
	if _, err := unix.FcntlInt(input.Fd(), unix.F_SETLEASE, unix.F_WRLCK); err != nil {
		return repository.ErrUnavailable
	}
	outputFD, err := unix.Openat(int(destination.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return repository.ErrUnavailable
	}
	output := os.NewFile(uintptr(outputFD), name)
	defer output.Close()
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(output, digest), restoreReader{ctx, io.LimitReader(input, before.Size+1)})
	if ctx.Err() != nil {
		return repository.ErrCanceled
	}
	lease, leaseErr := unix.FcntlInt(input.Fd(), unix.F_GETLEASE, 0)
	if err != nil || n != before.Size || hex.EncodeToString(digest.Sum(nil)) != expected.SHA256 ||
		leaseErr != nil || lease != unix.F_WRLCK || !samePublishedImage(source, before) {
		return repository.ErrConflict
	}
	if unix.Fchown(outputFD, int(slot.owner.uid), int(slot.owner.gid)) != nil || unix.Fchmod(outputFD, 0600) != nil ||
		copyRestoreInstallAttributes(outputFD, int(slot.image.Fd())) != nil || output.Sync() != nil {
		return repository.ErrUnavailable
	}
	return nil
}

func copyRestoreInstallAttributes(destination, source int) error {
	var expected, existing [8192]byte
	for _, key := range [...]string{"security.selinux", "system.posix_acl_access", "system.posix_acl_default"} {
		want, err := readRestoreInstallAttribute(source, key, expected[:])
		if err != nil {
			return err
		}
		have, err := readRestoreInstallAttribute(destination, key, existing[:])
		if err != nil {
			return err
		}
		switch {
		case want == nil && have != nil:
			if err := unix.Fremovexattr(destination, key); err != nil {
				return err
			}
		case want != nil && (have == nil || !bytes.Equal(want, have)):
			if err := unix.Fsetxattr(destination, key, want, 0); err != nil {
				return err
			}
		}
	}
	return nil
}

func readRestoreInstallAttribute(fd int, key string, buffer []byte) ([]byte, error) {
	count, err := unix.Fgetxattr(fd, key, buffer)
	if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return buffer[:count], nil
}
