package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	plan "github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
	"github.com/sampsonlor/ovs-webui/internal/repository/executions"
)

const (
	profileRecoveryOrigin       = "linux-root-console"
	profileRecoveryOperation    = "release-orphaned-access-vlan-profile-binding"
	profileRecoveryReceiptLimit = 4096
	profileRecoveryReviewAge    = 30 * time.Minute
)

type ProfileBindingOrphanReview struct {
	Origin          string       `json:"origin"`
	State           string       `json:"state"`
	Object          plan.Binding `json:"object"`
	BindingRevision string       `json:"binding_revision"`
	FormerOwner     string       `json:"former_owner_id"`
	Reason          string       `json:"reason_code"`
	RequestID       string       `json:"request_id"`
	ReviewDigest    string       `json:"review_sha256"`
}

type ProfileBindingRecoveryReceipt struct {
	Origin          string    `json:"origin"`
	State           string    `json:"state"`
	PortID          string    `json:"port_id"`
	BindingRevision string    `json:"binding_revision"`
	Reason          string    `json:"reason_code"`
	RequestID       string    `json:"request_id"`
	AuditID         string    `json:"audit_id"`
	CorrelationID   string    `json:"correlation_id"`
	CompletedAt     time.Time `json:"completed_at"`
}

func ValidProfileBindingOrphanRelease(portID, requestID, digest string) bool {
	_, validTime := apitypes.RequestTime(requestID)
	if !apitypes.ManagementID(portID) || !validTime || len(digest) != sha256.Size*2 || digest != strings.ToLower(digest) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func profileBindingOrphanReason(ctx context.Context, q querier, owner string) (string, string, error) {
	var disabled bool
	var revision string
	err := q.QueryRowContext(ctx, `
		SELECT p.disabled,a.revision FROM principals p
		JOIN auth_principals a ON a.principal_id=p.id WHERE p.id=?
	`, owner).Scan(&disabled, &revision)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !apitypes.ManagementID(revision) {
		return "", "", apitypes.Fail(503, "PROFILE_BINDING_OWNER_STATE_INVALID")
	}
	if err != nil {
		return "", "", err
	}
	if disabled {
		return "owner-disabled", revision, nil
	}
	caps, err := capabilities(ctx, q, owner)
	if err != nil {
		return "", "", err
	}
	if authorizeAccessVLANProfileBinding(authn.Claims{Capabilities: caps}, true) == nil {
		return "", "", apitypes.Fail(409, "PROFILE_BINDING_OWNER_AUTHORIZED")
	}
	return "owner-scope-lost", revision, nil
}

func readProfileBindingOrphanReview(ctx context.Context, q querier, key []byte, portID, requestID string) (ProfileBindingOrphanReview, error) {
	var owner string
	err := q.QueryRowContext(ctx, "SELECT owner_id FROM access_vlan_profile_bindings WHERE port_id=?", portID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return ProfileBindingOrphanReview{}, apitypes.Fail(404, "PROFILE_BINDING_NOT_FOUND")
	}
	if err != nil {
		return ProfileBindingOrphanReview{}, err
	}
	binding, err := executions.ReadAccessVLANProfileBinding(ctx, q, owner, portID, key)
	if err != nil {
		return ProfileBindingOrphanReview{}, err
	}
	reason, ownerRevision, err := profileBindingOrphanReason(ctx, q, owner)
	if err != nil {
		return ProfileBindingOrphanReview{}, err
	}
	var epoch string
	if err = q.QueryRowContext(ctx, "SELECT epoch FROM api_authority WHERE singleton=1").Scan(&epoch); err != nil {
		return ProfileBindingOrphanReview{}, err
	}
	if !apitypes.ManagementID(epoch) {
		return ProfileBindingOrphanReview{}, apitypes.Fail(503, "PROFILE_BINDING_OWNER_STATE_INVALID")
	}
	review := ProfileBindingOrphanReview{
		Origin: profileRecoveryOrigin, State: "reviewed", Object: binding.Port, BindingRevision: binding.Revision,
		FormerOwner: owner, Reason: reason, RequestID: requestID,
	}
	// Scope the opaque approval to the exact proof, authority revision and
	// Manager request epoch without exposing a private recipe or native tag.
	data, err := json.Marshal(struct {
		Operation, Epoch, OwnerRevision string
		Binding                         executions.AccessVLANProfileBinding
		Review                          ProfileBindingOrphanReview
	}{profileRecoveryOperation, epoch, ownerRevision, binding, review})
	if err != nil {
		return ProfileBindingOrphanReview{}, err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	review.ReviewDigest = hex.EncodeToString(mac.Sum(nil))
	return review, nil
}

func priorProfileBindingRecovery(ctx context.Context, q querier, portID, requestID, digest string) (ProfileBindingRecoveryReceipt, bool, error) {
	receipt := ProfileBindingRecoveryReceipt{RequestID: requestID, State: "released"}
	var priorDigest string
	var completed int64
	err := q.QueryRowContext(ctx, `
		SELECT review_digest,port_id,binding_revision,origin,reason,audit_id,correlation_id,completed_at_ms
		FROM access_vlan_profile_recovery_receipts WHERE request_id=?
	`, requestID).Scan(&priorDigest, &receipt.PortID, &receipt.BindingRevision, &receipt.Origin, &receipt.Reason,
		&receipt.AuditID, &receipt.CorrelationID, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return ProfileBindingRecoveryReceipt{}, false, nil
	}
	if err != nil {
		return ProfileBindingRecoveryReceipt{}, false, err
	}
	if receipt.PortID != portID || !hmac.Equal([]byte(priorDigest), []byte(digest)) {
		return ProfileBindingRecoveryReceipt{}, false, apitypes.Fail(409, "PROFILE_BINDING_RECOVERY_REPLAY_MISMATCH")
	}
	if !apitypes.ManagementID(receipt.BindingRevision) || !apitypes.ManagementID(receipt.AuditID) ||
		!apitypes.ManagementID(receipt.CorrelationID) || receipt.Origin != profileRecoveryOrigin ||
		(receipt.Reason != "owner-disabled" && receipt.Reason != "owner-scope-lost") || completed <= 0 {
		return ProfileBindingRecoveryReceipt{}, false, apitypes.Fail(503, "PROFILE_BINDING_RECOVERY_RECEIPT_INVALID")
	}
	receipt.CompletedAt = time.UnixMilli(completed).UTC()
	return receipt, true, nil
}

func releaseProfileBindingOrphan(ctx context.Context, tx *sql.Tx, key []byte, now time.Time, portID, requestID, digest string) (ProfileBindingRecoveryReceipt, error) {
	if !ValidProfileBindingOrphanRelease(portID, requestID, digest) {
		return ProfileBindingRecoveryReceipt{}, apitypes.Fail(422, "INVALID_PROFILE_BINDING_RECOVERY")
	}
	if prior, found, err := priorProfileBindingRecovery(ctx, tx, portID, requestID, digest); found || err != nil {
		return prior, err
	}
	issued, _ := apitypes.RequestTime(requestID)
	if now.Sub(issued) > profileRecoveryReviewAge || issued.Sub(now) > 2*time.Minute {
		return ProfileBindingRecoveryReceipt{}, apitypes.Fail(410, "PROFILE_BINDING_RECOVERY_REVIEW_EXPIRED")
	}
	review, err := readProfileBindingOrphanReview(ctx, tx, key, portID, requestID)
	if err != nil {
		return ProfileBindingRecoveryReceipt{}, err
	}
	if !hmac.Equal([]byte(review.ReviewDigest), []byte(digest)) {
		return ProfileBindingRecoveryReceipt{}, apitypes.Fail(412, "PROFILE_BINDING_RECOVERY_REVIEW_CHANGED")
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM access_vlan_profile_recovery_receipts").Scan(&count); err != nil {
		return ProfileBindingRecoveryReceipt{}, err
	}
	if count >= profileRecoveryReceiptLimit {
		return ProfileBindingRecoveryReceipt{}, apitypes.Fail(429, "PROFILE_BINDING_RECOVERY_CAPACITY_REACHED")
	}
	binding, err := executions.DetachAccessVLANProfileBinding(ctx, tx, review.FormerOwner, portID, review.BindingRevision, key)
	if err != nil {
		return ProfileBindingRecoveryReceipt{}, err
	}
	receipt := ProfileBindingRecoveryReceipt{
		Origin: profileRecoveryOrigin, State: "released", PortID: portID, BindingRevision: binding.Revision,
		Reason: review.Reason, RequestID: requestID, CorrelationID: repository.NewID(),
		CompletedAt: time.UnixMilli(now.UnixMilli()).UTC(),
	}
	// This is an attributable local action. It has no web actor, credential,
	// or public request link. The Console receipt records the Audit correlation.
	receipt.AuditID, err = evidence.Append(evidence.WithRequest(ctx, evidence.Request{}), tx, evidence.Record{
		Collection: "audit", Origin: "Manager", Capability: profileRecoveryOrigin, Operation: profileRecoveryOperation,
		Object: &apitypes.Ref{Kind: "port", ID: portID}, RelatedObjects: []apitypes.Ref{
			{Kind: accessVLANProfileBindingKind, ID: binding.Revision}, {Kind: "user", ID: binding.Profile.Owner},
		},
		Transaction: binding.TransactionID, Correlation: receipt.CorrelationID, Result: receipt.State,
		Reason: receipt.Reason, Created: receipt.CompletedAt,
	})
	if err != nil {
		return ProfileBindingRecoveryReceipt{}, err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO access_vlan_profile_recovery_receipts
		(request_id,review_digest,port_id,binding_revision,origin,reason,audit_id,correlation_id,completed_at_ms)
		VALUES(?,?,?,?,?,?,?,?,?)
	`, requestID, digest, portID, binding.Revision, receipt.Origin, receipt.Reason,
		receipt.AuditID, receipt.CorrelationID, receipt.CompletedAt.UnixMilli())
	return receipt, err
}
