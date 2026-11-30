//go:build linux

package backupop

import (
	"context"
	"errors"
	"os"

	"github.com/sampsonlor/ovs-webui/internal/runtimecontrol"
	"golang.org/x/sys/unix"
)

var errPairedInstallBusy = errors.New("RESTORE_INSTALL_BUSY")

type RestoreIsolationReport struct {
	Status         string `json:"status"`
	PendingInstall bool   `json:"pending_install"`
}

// CheckOfflineRestoreIsolation rechecks the two installed services with the
// canonical state root locked. The lock and witness expire with this check.
func CheckOfflineRestoreIsolation(ctx context.Context) (RestoreIsolationReport, error) {
	fence, err := openOfflineRestoreFence(ctx)
	if err != nil {
		return RestoreIsolationReport{}, err
	}
	defer fence.root.Close()
	pending := checkPairedInstallPending(int(fence.root.Fd()), 0)
	if pending != nil && !errors.Is(pending, errPairedInstallPending) {
		return RestoreIsolationReport{}, pending
	}
	return RestoreIsolationReport{Status: "isolated", PendingInstall: pending != nil}, nil
}

type offlineRestoreFence struct {
	root    *os.File
	witness runtimecontrol.RestoreIsolationWitness
}

func openOfflineRestoreFence(ctx context.Context) (*offlineRestoreFence, error) {
	witness, err := runtimecontrol.ObserveOfflineRestoreIsolation(ctx)
	if err != nil {
		return nil, err
	}
	root, err := openCanonicalPairedStateRoot()
	if err != nil {
		return nil, errPairedInstallUnavailable
	}
	defer unix.Close(root)
	lock, err := lockPairedStateRoot(root, 0, unix.LOCK_EX)
	if errors.Is(err, errPairedInstallPending) {
		return nil, errPairedInstallBusy
	}
	if err != nil {
		return nil, err
	}
	fence := &offlineRestoreFence{root: os.NewFile(uintptr(lock), "offline-restore-root"), witness: witness}
	if err := fence.recheck(ctx); err != nil {
		_ = fence.root.Close()
		return nil, err
	}
	return fence, nil
}

func (f *offlineRestoreFence) recheck(ctx context.Context) error {
	if err := runtimecontrol.RecheckOfflineRestoreIsolation(ctx, f.witness); err != nil {
		return err
	}
	// Compare the lock to a fresh path lookup, so moving or replacing the
	// common directory can't turn a lease on the old inode into admission.
	current, err := openCanonicalPairedStateRoot()
	if err != nil {
		return errPairedInstallUnavailable
	}
	defer unix.Close(current)
	var held, linked unix.Stat_t
	if _, err := pairedStateDirectory(current, 0); err != nil ||
		unix.Fstat(int(f.root.Fd()), &held) != nil || unix.Fstat(current, &linked) != nil ||
		held.Dev != linked.Dev || held.Ino != linked.Ino || !pairedStateLockable(linked.Mode) {
		return errPairedInstallUnavailable
	}
	return nil
}
