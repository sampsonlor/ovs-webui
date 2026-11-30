//go:build linux

package backupop

import (
	"context"
	"os"

	"github.com/sampsonlor/ovs-webui/internal/repository"
)

// WithOfflineRestoreReconciliation serializes work on the reconciled Manager
// slot with offline pair changes and both packaged services.
func WithOfflineRestoreReconciliation(ctx context.Context, run func(recheck func() error) error) error {
	if os.Geteuid() != 0 {
		return repository.ErrInvalid
	}
	fence, err := openOfflineRestoreFence(ctx)
	if err != nil {
		return err
	}
	defer fence.root.Close()
	recheck := func() error {
		if err := fence.recheck(ctx); err != nil {
			return err
		}
		return checkPairedInstallPending(int(fence.root.Fd()), 0)
	}
	if err := recheck(); err != nil {
		return err
	}
	return run(recheck)
}
