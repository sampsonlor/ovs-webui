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
	"path/filepath"
	"strings"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"golang.org/x/sys/unix"
)

const fixtureReviewName = "fixture-restore-review.json"

// Disposable owner custody stands in for the separately reviewed service
// exclusion and owner handoff. It exists only in this test binary.
type fixtureRestorePair struct {
	lease   *os.File
	path    string
	journal journalStore
	slots   [2]closedInstallSlot
	recheck func(context.Context) error
}

type fixtureRestoreMeta struct {
	Device, Inode, Links uint64
	UID, GID, Mode       uint32
	Label                string
}

type fixtureRestoreImage struct {
	Meta   fixtureRestoreMeta
	Size   int64
	SHA256 string
}

type fixtureRestoreSlot struct {
	Parent, Guard  fixtureRestoreMeta
	Current, Spare fixtureRestoreImage
}

type fixtureRestoreReview struct {
	ID    string
	Root  fixtureRestoreMeta
	Slots [2]fixtureRestoreSlot
}

func openFixtureRestorePair(ctx context.Context, path string, recheck func(context.Context) error) (*fixtureRestorePair, error) {
	rel, err := filepath.Rel(os.TempDir(), path)
	if err != nil || !filepath.IsAbs(path) || filepath.Clean(path) != path || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, "../") || overlapRestorePaths(path, "/var/lib/ovs-webui") ||
		overlapRestorePaths(path, "/etc/ovs-webui") || overlapRestorePaths(path, "/run/ovs-webui") || recheck == nil {
		return nil, repository.ErrInvalid
	}
	uid := uint32(os.Geteuid())
	root, err := openPairedStateRoot(uid, path)
	if err != nil {
		return nil, err
	}
	defer unix.Close(root)
	fd, err := lockPairedStateRoot(root, uid, unix.LOCK_EX)
	if err != nil {
		return nil, err
	}
	work := &fixtureRestorePair{
		lease: os.NewFile(uintptr(fd), "fixture-paired-gate"), path: path, journal: journalStore{parent: fd, owner: uid}, recheck: recheck,
	}
	keep := false
	defer func() {
		if !keep {
			work.close()
		}
	}()
	if err := recheck(ctx); err != nil {
		return nil, err
	}
	owner := restoreOwner{uid, uint32(os.Getegid())}
	for i, kind := range [2]repository.Kind{repository.Manager, repository.Web} {
		dir, err := unix.Openat(fd, string(kind), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		slot := &work.slots[i]
		*slot = closedInstallSlot{directory: os.NewFile(uintptr(dir), string(kind)), kind: kind, owner: owner}
		name := string(kind) + ".db"
		guard, err := unix.Openat(dir, name+".lock", unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		slot.guard = os.NewFile(uintptr(guard), "fixture-owner-guard")
		if !slot.guarded(name) {
			return nil, repository.ErrUnavailable
		}
	}
	keep = true
	return work, nil
}

func (f *fixtureRestorePair) close() {
	for _, slot := range f.slots {
		if slot.guard != nil {
			_ = slot.guard.Close()
		}
		if slot.directory != nil {
			_ = slot.directory.Close()
		}
	}
	_ = f.lease.Close()
}

func (f *fixtureRestorePair) publish(ctx context.Context, id string) (Journal, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	observed, err := f.inspect(ctx, id)
	if err != nil {
		return Journal{}, err
	}
	wire, err := json.Marshal(observed)
	if err != nil || len(wire) > 8192 {
		return Journal{}, repository.ErrUnavailable
	}
	fd, err := unix.Openat(int(f.lease.Fd()), fixtureReviewName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return Journal{}, err
	}
	if err := writePrivateRestoreRecord(os.NewFile(uintptr(fd), fixtureReviewName), wire); err != nil {
		return Journal{}, err
	}
	if err := f.lease.Sync(); err != nil {
		return Journal{}, err
	}
	journal := Journal{Version: 1, ID: id, ReviewSHA256: fixtureRestoreDigest(wire), Decision: Install, Images: observed.originalImages()}
	if err := f.recheck(ctx); err != nil {
		return Journal{}, err
	}
	if ctx.Err() != nil {
		return Journal{}, repository.ErrCanceled
	}
	if !f.boundToFixture() {
		return Journal{}, repository.ErrConflict
	}
	return journal, f.journal.publishPending(journal)
}

// advance performs exactly one journal-selected effect or the terminal
// receipt. It never invokes an operation from a remembered slot index.
func (f *fixtureRestorePair) advance(ctx context.Context, expectedReview string) (Step, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var none Step
	journal, err := f.journal.resumePending(expectedReview)
	if err != nil {
		return none, err
	}
	review, err := f.readReview(journal)
	if err != nil {
		return none, err
	}
	observed, err := f.inspect(ctx, journal.ID)
	if err != nil {
		return none, err
	}
	if !review.allows(observed) {
		return none, repository.ErrConflict
	}
	current := Pair{Manager: observed.Slots[0].Current.SHA256, Web: observed.Slots[1].Current.SHA256}
	step, err := Next(journal.Decision, journal.Images, current)
	if err != nil {
		return none, err
	}
	if err := f.recheck(ctx); err != nil {
		return none, err
	}
	if ctx.Err() != nil {
		return none, repository.ErrCanceled
	}
	if !f.boundToFixture() {
		return none, repository.ErrConflict
	}
	if step.Complete {
		return step, f.journal.finish(journal, current)
	}
	switch step.Slot {
	case string(repository.Manager):
		return step, f.slots[0].exchange(ctx, journal.ID, step.ExpectedSHA256, step.DesiredSHA256)
	case string(repository.Web):
		return step, f.slots[1].exchange(ctx, journal.ID, step.ExpectedSHA256, step.DesiredSHA256)
	default:
		return none, repository.ErrInvalid
	}
}

func (f *fixtureRestorePair) boundToFixture() bool {
	fd := int(f.lease.Fd())
	var pinned, current unix.Stat_t
	sameDirectory := func() bool {
		return pinned.Dev == current.Dev && pinned.Ino == current.Ino && pinned.Mode == current.Mode &&
			pinned.Uid == current.Uid && pinned.Gid == current.Gid && current.Mode&unix.S_IFMT == unix.S_IFDIR
	}
	if unix.Fstat(fd, &pinned) != nil || unix.Lstat(f.path, &current) != nil || !sameDirectory() {
		return false
	}
	for _, slot := range f.slots {
		name := string(slot.kind)
		if unix.Fstat(int(slot.directory.Fd()), &pinned) != nil || unix.Fstatat(fd, name, &current, unix.AT_SYMLINK_NOFOLLOW) != nil ||
			!sameDirectory() || !slot.guarded(name+".db") {
			return false
		}
	}
	return true
}

func (f *fixtureRestorePair) readReview(journal Journal) (fixtureRestoreReview, error) {
	var review fixtureRestoreReview
	fd, err := unix.Openat(int(f.lease.Fd()), fixtureReviewName, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return review, err
	}
	file := os.NewFile(uintptr(fd), fixtureReviewName)
	defer file.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode != unix.S_IFREG|0600 || st.Nlink != 1 || st.Uid != f.journal.owner || st.Size <= 0 || st.Size > 8192 {
		return review, repository.ErrUnavailable
	}
	wire, err := io.ReadAll(io.LimitReader(file, 8193))
	if err != nil || int64(len(wire)) != st.Size || fixtureRestoreDigest(wire) != journal.ReviewSHA256 ||
		json.Unmarshal(wire, &review) != nil || review.ID != journal.ID || review.originalImages() != journal.Images {
		return fixtureRestoreReview{}, repository.ErrConflict
	}
	return review, nil
}

func (f *fixtureRestorePair) inspect(ctx context.Context, id string) (fixtureRestoreReview, error) {
	result := fixtureRestoreReview{ID: id}
	spare := restoreInstallSpareName(id)
	if spare == "" {
		return result, repository.ErrInvalid
	}
	if !f.boundToFixture() {
		return result, repository.ErrConflict
	}
	root, err := fixtureRestoreMetadata(f.lease)
	if err != nil {
		return result, err
	}
	result.Root = root
	for i, slot := range f.slots {
		name := string(slot.kind) + ".db"
		parent, err := fixtureRestoreMetadata(slot.directory)
		if err != nil {
			return result, err
		}
		guard, err := fixtureRestoreMetadata(slot.guard)
		if err != nil {
			return result, err
		}
		current, err := inspectFixtureRestoreImage(ctx, slot, name)
		if err != nil {
			return result, err
		}
		next, err := inspectFixtureRestoreImage(ctx, slot, spare)
		if err != nil {
			return result, err
		}
		if err := slot.directory.Sync(); err != nil {
			return result, err
		}
		result.Slots[i] = fixtureRestoreSlot{parent, guard, current, next}
	}
	return result, nil
}

func inspectFixtureRestoreImage(ctx context.Context, slot closedInstallSlot, name string) (fixtureRestoreImage, error) {
	var result fixtureRestoreImage
	file, info, err := slot.openImage(name)
	if err != nil {
		return result, err
	}
	defer file.Close()
	meta, err := fixtureRestoreMetadata(file)
	if err != nil {
		return result, err
	}
	hash := sha256.New()
	n, err := io.Copy(hash, restoreReader{ctx, io.LimitReader(file, info.Size+1)})
	if err != nil || n != info.Size || file.Sync() != nil || !slot.imageMatches(name, file, info, false) {
		return result, repository.ErrUnavailable
	}
	return fixtureRestoreImage{meta, info.Size, hex.EncodeToString(hash.Sum(nil))}, nil
}

func fixtureRestoreMetadata(file *os.File) (fixtureRestoreMeta, error) {
	fd := int(file.Fd())
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fixtureRestoreMeta{}, err
	}
	var label [256]byte
	n, err := unix.Fgetxattr(fd, "security.selinux", label[:])
	if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP) {
		n = 0 // A disposable filesystem may have no labels.
	} else if err != nil {
		return fixtureRestoreMeta{}, err
	}
	return fixtureRestoreMeta{uint64(st.Dev), uint64(st.Ino), uint64(st.Nlink), st.Uid, st.Gid, st.Mode, string(label[:n])}, nil
}

func (r fixtureRestoreReview) originalImages() Images {
	return Images{
		Before:   Pair{Manager: r.Slots[0].Current.SHA256, Web: r.Slots[1].Current.SHA256},
		Prepared: Pair{Manager: r.Slots[0].Spare.SHA256, Web: r.Slots[1].Spare.SHA256},
	}
}

func (r fixtureRestoreReview) allows(observed fixtureRestoreReview) bool {
	if r.ID != observed.ID || r.Root != observed.Root {
		return false
	}
	for i, reviewed := range r.Slots {
		actual := observed.Slots[i]
		if reviewed.Parent != actual.Parent || reviewed.Guard != actual.Guard ||
			(actual.Current != reviewed.Current || actual.Spare != reviewed.Spare) &&
				(actual.Current != reviewed.Spare || actual.Spare != reviewed.Current) {
			return false
		}
	}
	return true
}

func fixtureRestoreDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
