package secrets

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"strings"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/secret"
	"github.com/sampsonlor/ovs-webui/internal/tacacstrustpreview"
)

const (
	tacacsTrialID      = "tacacs-provider-trial-v1"
	tacacsTrialPurpose = "tacacs-provider-trial-evidence"
)

type tacacsTrialReceipt struct {
	AttemptID      string    `json:"attempt_id"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	AuthEpoch      string    `json:"auth_epoch"`
	StartedAt      time.Time `json:"started_at"`
	AcceptedAt     time.Time `json:"accepted_at"`
}

// TestTACACSClientLogin runs a root-reviewed trial under the offline Manager
// guard. A new attempt clears old success before a connection can be made.
func (s *Store) TestTACACSClientLogin(ctx context.Context, address netip.AddrPort, server tacacstrustpreview.LiveServerTrust, client tacacstrustpreview.ClientTrust, principal, manifestPin string, password []byte) (tacacstrustpreview.PAPTrialOutcome, error) {
	if !validTACACSTrialPin(manifestPin) {
		return "", tacacstrustpreview.PAPTrialInvalidInput
	}
	value, err := s.stagedTACACSClient(ctx, client.Identity)
	if err != nil {
		return "", err
	}
	receipt := tacacsTrialReceipt{AttemptID: repository.NewID(), ManifestSHA256: manifestPin, StartedAt: time.Now().UTC()}
	err = s.DB.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		receipt.AuthEpoch, err = tacacsTrialEpoch(ctx, tx, receipt.StartedAt)
		if err != nil {
			return err
		}
		return s.writeTACACSTrialReceipt(ctx, tx, receipt)
	})
	if err != nil {
		return "", err
	}

	outcome, err := tacacstrustpreview.TrialPAP(ctx, address, server, client, value, principal, password)
	if err != nil || outcome != tacacstrustpreview.PAPTrialAccepted {
		return outcome, err
	}
	receipt.AcceptedAt = time.Now().UTC()
	if receipt.AcceptedAt.Before(receipt.StartedAt) {
		return "", tacacstrustpreview.PAPTrialUnavailable
	}
	err = s.DB.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		epoch, err := tacacsTrialEpoch(ctx, tx, receipt.AcceptedAt)
		if err != nil || epoch != receipt.AuthEpoch {
			return tacacstrustpreview.PAPTrialUnavailable
		}
		pending, err := s.readTACACSTrialReceipt(ctx, tx)
		if err != nil || pending.AttemptID != receipt.AttemptID || !pending.AcceptedAt.IsZero() {
			return tacacstrustpreview.PAPTrialUnavailable
		}
		return s.writeTACACSTrialReceipt(ctx, tx, receipt)
	})
	return outcome, err
}

// VerifyTACACSTrialAcceptance checks only the exact sealed observation and
// current Manager epoch. It does not open a provider connection.
func (s *Store) VerifyTACACSTrialAcceptance(ctx context.Context, clientIdentity, manifestPin string, since time.Time) error {
	if !s.tacacsClientStore(clientIdentity) || !validTACACSTrialPin(manifestPin) {
		return tacacstrustpreview.PAPTrialEvidenceUnproven
	}
	return s.DB.Read(ctx, func(ctx context.Context, conn *sql.Conn) error {
		receipt, err := s.readTACACSTrialReceipt(ctx, conn)
		if err != nil {
			return tacacstrustpreview.PAPTrialEvidenceUnproven
		}
		now := time.Now().UTC()
		epoch, err := tacacsTrialEpoch(ctx, conn, now)
		if err != nil || !receipt.provesAcceptance(manifestPin, epoch, since, now) {
			return tacacstrustpreview.PAPTrialEvidenceUnproven
		}
		return nil
	})
}

func (r tacacsTrialReceipt) provesAcceptance(pin, epoch string, since, now time.Time) bool {
	return apitypes.ManagementID(r.AttemptID) && r.ManifestSHA256 == pin && r.AuthEpoch == epoch && !since.IsZero() &&
		!r.StartedAt.Before(since) && !r.AcceptedAt.IsZero() &&
		!r.AcceptedAt.Before(r.StartedAt) && !r.AcceptedAt.After(now)
}

type tacacsTrialQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) readTACACSTrialReceipt(ctx context.Context, q tacacsTrialQuery) (tacacsTrialReceipt, error) {
	var blob []byte
	err := q.QueryRowContext(ctx, "SELECT envelope FROM secret_records WHERE partition=? AND id=? AND purpose=? AND provider=?",
		s.Partition, tacacsTrialID, tacacsTrialPurpose, secret.Provider).Scan(&blob)
	if err != nil {
		return tacacsTrialReceipt{}, err
	}
	value, err := s.Ring.Open(s.DatabaseID, s.Partition, tacacsTrialID, tacacsTrialPurpose, blob)
	var receipt tacacsTrialReceipt
	if err != nil || json.Unmarshal(value.Bytes(), &receipt) != nil {
		return tacacsTrialReceipt{}, secret.ErrUnavailable
	}
	return receipt, nil
}

func (s *Store) writeTACACSTrialReceipt(ctx context.Context, tx *sql.Tx, receipt tacacsTrialReceipt) error {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return s.Put(ctx, tx, tacacsTrialID, tacacsTrialPurpose, secret.NewValue(raw))
}

func tacacsTrialEpoch(ctx context.Context, q tacacsTrialQuery, now time.Time) (string, error) {
	var epoch string
	var high int64
	err := q.QueryRowContext(ctx, "SELECT epoch,high_watermark_ms FROM auth_state WHERE singleton=1").Scan(&epoch, &high)
	if err != nil || !apitypes.ManagementID(epoch) || now.UnixMilli() < high {
		return "", tacacstrustpreview.PAPTrialUnavailable
	}
	return epoch, nil
}

func validTACACSTrialPin(pin string) bool {
	raw, err := hex.DecodeString(pin)
	return err == nil && len(raw) == sha256.Size && pin == strings.ToLower(pin)
}
