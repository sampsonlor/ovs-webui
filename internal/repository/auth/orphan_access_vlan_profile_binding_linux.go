package auth

import (
	"context"
	"database/sql"
	"os"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
)

// ReviewProfileBindingOrphan is for the stopped Manager's local root Console.
// Its caller owns the exclusive Manager database guard for the whole command.
func (r *Repository) ReviewProfileBindingOrphan(ctx context.Context, portID string) (out ProfileBindingOrphanReview, err error) {
	if os.Geteuid() != 0 {
		return out, apitypes.Fail(403, "LOCAL_ROOT_REQUIRED")
	}
	if !apitypes.ManagementID(portID) {
		return out, apitypes.Fail(422, "INVALID_PROFILE_BINDING_RECOVERY")
	}
	requestID := apitypes.RequestID(r.now())
	err = r.store.Read(ctx, func(ctx context.Context, c *sql.Conn) error {
		out, err = readProfileBindingOrphanReview(ctx, c, r.key, portID, requestID)
		return err
	})
	return out, err
}

// ReleaseProfileBindingOrphan uses the private Console ledger. Transport
// operations and web principals never enter this boundary.
func (r *Repository) ReleaseProfileBindingOrphan(ctx context.Context, portID, requestID, digest string) (out ProfileBindingRecoveryReceipt, err error) {
	if os.Geteuid() != 0 {
		return out, apitypes.Fail(403, "LOCAL_ROOT_REQUIRED")
	}
	err = r.store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		out, err = releaseProfileBindingOrphan(ctx, tx, r.key, r.now(), portID, requestID, digest)
		return err
	})
	if err != nil {
		return ProfileBindingRecoveryReceipt{}, err
	}
	return out, nil
}
