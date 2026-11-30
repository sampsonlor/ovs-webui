//go:build linux

package backupop

import (
	"context"
	"errors"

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
	witness, err := runtimecontrol.ObserveOfflineRestoreIsolation(ctx)
	if err != nil {
		return RestoreIsolationReport{}, err
	}
	root, err := openCanonicalPairedStateRoot()
	if err != nil {
		return RestoreIsolationReport{}, errPairedInstallUnavailable
	}
	defer unix.Close(root)
	lock, err := lockPairedStateRoot(root, 0, unix.LOCK_EX)
	if errors.Is(err, errPairedInstallPending) {
		return RestoreIsolationReport{}, errPairedInstallBusy
	}
	if err != nil {
		return RestoreIsolationReport{}, err
	}
	defer unix.Close(lock)
	if err := runtimecontrol.RecheckOfflineRestoreIsolation(ctx, witness); err != nil {
		return RestoreIsolationReport{}, err
	}
	// Compare the lock to a fresh path lookup, so moving or replacing the
	// common directory can't turn a lease on the old inode into admission.
	current, err := openCanonicalPairedStateRoot()
	if err != nil {
		return RestoreIsolationReport{}, errPairedInstallUnavailable
	}
	defer unix.Close(current)
	var held, linked unix.Stat_t
	if _, err := pairedStateDirectory(current, 0); err != nil ||
		unix.Fstat(lock, &held) != nil || unix.Fstat(current, &linked) != nil ||
		held.Dev != linked.Dev || held.Ino != linked.Ino || !pairedStateLockable(linked.Mode) {
		return RestoreIsolationReport{}, errPairedInstallUnavailable
	}
	pending := checkPairedInstallPending(current, 0)
	if pending != nil && !errors.Is(pending, errPairedInstallPending) {
		return RestoreIsolationReport{}, pending
	}
	return RestoreIsolationReport{Status: "isolated", PendingInstall: pending != nil}, nil
}
