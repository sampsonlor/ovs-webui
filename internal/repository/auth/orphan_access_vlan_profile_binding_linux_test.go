package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
	"github.com/sampsonlor/ovs-webui/internal/repository/executions"
)

func verifyProfileBindingOrphanRecovery(t *testing.T, r *Repository, owner authn.LoginResult,
	proof executions.AccessVLANProfileApplication, attached apitypes.Result, replaceRole func(string)) {
	t.Helper()
	portID := proof.Port.ManagementID
	query := authn.Query{Method: "GET", URI: "/api/v1/ports/" + portID + "/access-vlan-profile-binding"}
	review := func(requestID string) (out ProfileBindingOrphanReview, err error) {
		err = r.store.Read(testContext, func(ctx context.Context, q *sql.Conn) error {
			out, err = readProfileBindingOrphanReview(ctx, q, r.key, portID, requestID)
			return err
		})
		return out, err
	}
	release := func(in ProfileBindingOrphanReview) (out ProfileBindingRecoveryReceipt, err error) {
		ctx := evidence.WithRequest(testContext, evidence.Request{Principal: owner.Claims.PrincipalID, Credential: owner.Claims.CredentialID})
		err = r.store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
			out, err = releaseProfileBindingOrphan(ctx, tx, r.key, r.now(), portID, in.RequestID, in.ReviewDigest)
			return err
		})
		return out, err
	}
	dbChange := func(statement string, args ...any) {
		t.Helper()
		if err := r.store.Write(testContext, func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, statement, args...)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	requestID := apitypes.RequestID(r.now())
	_, err := review(requestID)
	wantCode(t, err, "PROFILE_BINDING_OWNER_AUTHORIZED")
	replaceRole("Reader")
	stale, err := review(requestID)
	if err != nil || stale.Object != proof.Port || stale.FormerOwner != owner.Claims.PrincipalID ||
		stale.Origin != profileRecoveryOrigin || stale.Reason != "owner-scope-lost" || stale.BindingRevision != attached.Receipt.Resource.ID {
		t.Fatal("review lost the exact orphaned association", stale, err)
	}
	replaceRole("NetworkAdmin")
	_, err = release(stale)
	wantCode(t, err, "PROFILE_BINDING_OWNER_AUTHORIZED")
	replaceRole("Reader")
	_, err = release(stale)
	wantCode(t, err, "PROFILE_BINDING_RECOVERY_REVIEW_CHANGED")
	current, err := review(requestID)
	if err != nil || current.ReviewDigest == stale.ReviewDigest {
		t.Fatal("review was not pinned to current owner authority", current, err)
	}
	dbChange("UPDATE identities SET state='retired' WHERE management_id=?", portID)
	_, err = release(current)
	wantCode(t, err, "PROFILE_BINDING_TARGET_UNAVAILABLE")
	dbChange("UPDATE identities SET state='active' WHERE management_id=?", portID)

	for _, table := range []string{"evidence_records", "access_vlan_profile_recovery_receipts"} {
		switch table {
		case "evidence_records":
			dbChange(`CREATE TRIGGER reject_orphan_recovery BEFORE INSERT ON evidence_records
				WHEN new.operation='release-orphaned-access-vlan-profile-binding'
				BEGIN SELECT raise(ABORT,'fixture rejected Console Audit'); END`)
		case "access_vlan_profile_recovery_receipts":
			dbChange(`CREATE TRIGGER reject_orphan_recovery BEFORE INSERT ON access_vlan_profile_recovery_receipts
				BEGIN SELECT raise(ABORT,'fixture rejected Console receipt'); END`)
		}
		if _, err = release(current); err == nil {
			t.Fatal("release committed without required evidence", table)
		}
		dbChange("DROP TRIGGER reject_orphan_recovery")
		stillBound, err := review(requestID)
		if err != nil || stillBound != current {
			t.Fatal("failed release changed the pinned association", stillBound, err)
		}
	}
	receipt, err := release(current)
	if err != nil || receipt.State != "released" || receipt.BindingRevision != current.BindingRevision ||
		receipt.RequestID != current.RequestID || receipt.Origin != profileRecoveryOrigin {
		t.Fatal("release did not finalize its private Console receipt", receipt, err)
	}
	replayed, err := release(current)
	if err != nil || replayed != receipt {
		t.Fatal("post-release replay produced a different result", replayed, err)
	}
	mismatched := current
	mismatched.ReviewDigest = strings.Repeat("a", 64)
	_, err = release(mismatched)
	wantCode(t, err, "PROFILE_BINDING_RECOVERY_REPLAY_MISMATCH")
	replaceRole("NetworkAdmin")
	_, err = r.ReadAuth(testContext, owner.Grant, query)
	wantCode(t, err, "PROFILE_BINDING_NOT_FOUND")
	requireProfileBindingReceipt(t, r, owner, attached.Receipt, "historical-resource")
	_, err = r.ReadAuth(testContext, owner.Grant, authn.Query{Method: "GET", URI: bindingReceiptURI(apitypes.Receipt{
		Epoch: attached.Receipt.Epoch, RequestID: current.RequestID,
	})})
	wantCode(t, err, "NOT_FOUND")
	// The private Console ledger persists even if the operator's shell
	// response is lost and the former owner later regains authority.
	replayed, err = release(current)
	if err != nil || replayed != receipt {
		t.Fatal("regained owner authority changed historical Console receipt", replayed, err)
	}
	if err = r.store.Read(testContext, func(ctx context.Context, q *sql.Conn) error {
		var count int
		if err := q.QueryRowContext(ctx, "SELECT count(*) FROM evidence_records WHERE operation=?", profileRecoveryOperation).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			t.Fatalf("expected one Console Audit record after failures and replay, got %d", count)
		}
		var raw []byte
		if err := q.QueryRowContext(ctx, "SELECT document FROM evidence_records WHERE id=?", receipt.AuditID).Scan(&raw); err != nil {
			return err
		}
		var audit evidence.Record
		if err := json.Unmarshal(raw, &audit); err != nil {
			return err
		}
		if audit.Actor != "" || audit.Credential != "" || audit.RequestID != "" || audit.RequestDomain != "" ||
			audit.Capability != profileRecoveryOrigin || audit.Correlation != receipt.CorrelationID || audit.Reason != current.Reason ||
			audit.Transaction != proof.TransactionID || audit.Object == nil || audit.Object.ID != portID || len(audit.RelatedObjects) != 2 ||
			audit.RelatedObjects[0].ID != current.BindingRevision || audit.RelatedObjects[1].ID != current.FormerOwner {
			t.Fatal("invalid Console Audit attribution", audit)
		}
		stillProven, err := executions.ReadAccessVLANProfileApplication(ctx, q, owner.Claims.PrincipalID, proof.TransactionID, r.key)
		if err != nil || stillProven != proof {
			t.Fatal("orphan release changed historical confirmation", stillProven, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
