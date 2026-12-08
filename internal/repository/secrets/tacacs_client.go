package secrets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/secret"
	"github.com/sampsonlor/ovs-webui/internal/tacacstrustpreview"
)

const tacacsClientID = "tacacs-client-csr-v1"
const tacacsClientPurpose = "tacacs-client-certificate-request"

type tacacsClientIdentityConflict struct{}

func (tacacsClientIdentityConflict) Error() string        { return "TACACS_CLIENT_CSR_IDENTITY_CONFLICT" }
func (tacacsClientIdentityConflict) RepositoryRejection() {}

var ErrTACACSClientIdentityConflict error = tacacsClientIdentityConflict{}

type tacacsClientRequestMissing struct{}

func (tacacsClientRequestMissing) Error() string        { return "TACACS_CLIENT_CSR_NOT_PREPARED" }
func (tacacsClientRequestMissing) RepositoryRejection() {}

var ErrTACACSClientRequestMissing error = tacacsClientRequestMissing{}

func (s *Store) tacacsClientStore(identity string) bool {
	return s != nil && s.DB != nil && s.DB.Kind() == repository.Manager &&
		s.Partition == secret.Privileged && tacacstrustpreview.ValidClientIdentity(identity)
}

// PrepareTACACSClientCSR returns a public CSR after encrypting its private key
// in the Manager store. An already prepared identity cannot be replaced by
// this operation. A corrupt slot is withheld and cannot be overwritten.
func (s *Store) PrepareTACACSClientCSR(ctx context.Context, identity string) ([]byte, error) {
	if !s.tacacsClientStore(identity) {
		return nil, secret.ErrUnavailable
	}
	var request []byte
	err := s.DB.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		value, err := s.readTACACSClientRequest(ctx, tx)
		if errors.Is(err, sql.ErrNoRows) {
			request, err = s.createTACACSClientCSR(ctx, tx, identity)
			return err
		}
		if err != nil {
			return err
		}
		request, err = tacacstrustpreview.StoredClientRequest(identity, value)
		if errors.Is(err, tacacstrustpreview.ErrClientRequestIdentity) {
			return ErrTACACSClientIdentityConflict
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return request, nil
}

// AdmitTACACSClientCertificate seals first admission in the existing CSR slot.
// SQLite serializes it with CSR creation and any retries.
func (s *Store) AdmitTACACSClientCertificate(ctx context.Context, approved tacacstrustpreview.ClientTrust) error {
	return s.updateTACACSClientCertificate(ctx, approved.Identity, func(value secret.Value) (secret.Value, bool, error) {
		return tacacstrustpreview.AdmitClientCertificate(value, approved, time.Now())
	})
}

// RefreshTACACSClientRevocation atomically advances the existing issuer CRLs
// or retires the credential. It returns true after a revocation is committed.
func (s *Store) RefreshTACACSClientRevocation(ctx context.Context, previous, replacement tacacstrustpreview.ClientTrust) (bool, error) {
	var revoked bool
	err := s.updateTACACSClientCertificate(ctx, replacement.Identity, func(value secret.Value) (secret.Value, bool, error) {
		updated, changed, retired, err := tacacstrustpreview.RefreshClientRevocation(value, previous, replacement, time.Now())
		revoked = retired
		return updated, changed, err
	})
	return revoked && err == nil, err
}

func (s *Store) updateTACACSClientCertificate(ctx context.Context, identity string, update func(secret.Value) (secret.Value, bool, error)) error {
	if !s.tacacsClientStore(identity) {
		return secret.ErrUnavailable
	}
	return s.DB.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		value, err := s.readTACACSClientRequest(ctx, tx)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTACACSClientRequestMissing
		}
		if err != nil {
			return err
		}
		admitted, changed, err := update(value)
		if err != nil || !changed {
			return err
		}
		blob, err := s.Ring.Seal(s.DatabaseID, s.Partition, tacacsClientID, tacacsClientPurpose, admitted)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "UPDATE secret_records SET key_version=?, envelope=? WHERE partition=? AND id=? AND purpose=?",
			s.Ring.Active, blob, s.Partition, tacacsClientID, tacacsClientPurpose)
		if err != nil {
			return err
		}
		if rows, err := result.RowsAffected(); err != nil || rows != 1 {
			return secret.ErrUnavailable
		}
		return nil
	})
}

// ProbeTACACSClientTLS reads the sealed credential, then releases the SQLite
// read connection before performing the bounded transport observations.
func (s *Store) ProbeTACACSClientTLS(ctx context.Context, address netip.AddrPort, server tacacstrustpreview.LiveServerTrust, client tacacstrustpreview.ClientTrust) error {
	value, err := s.stagedTACACSClient(ctx, client.Identity)
	if err != nil {
		return err
	}
	return tacacstrustpreview.ProbeMutualTLS(ctx, address, server, client, value)
}

func (s *Store) TestTACACSClientLogin(ctx context.Context, address netip.AddrPort, server tacacstrustpreview.LiveServerTrust, client tacacstrustpreview.ClientTrust, principal string, password []byte) (tacacstrustpreview.PAPTrialOutcome, error) {
	value, err := s.stagedTACACSClient(ctx, client.Identity)
	if err != nil {
		return "", err
	}
	return tacacstrustpreview.TrialPAP(ctx, address, server, client, value, principal, password)
}

// ReviewTACACSClientTrust rechecks the admitted credential for an offline
// preflight. A deadline also checks coverage of the proposed window. The
// SecretStore retains custody and emits no credential.
func (s *Store) ReviewTACACSClientTrust(ctx context.Context, server tacacstrustpreview.LiveServerTrust, client tacacstrustpreview.ClientTrust, through time.Time) error {
	value, err := s.stagedTACACSClient(ctx, client.Identity)
	if err != nil {
		return err
	}
	now := time.Now()
	if through.IsZero() {
		return tacacstrustpreview.VerifyStagedTransportTrust(server, client, value, now)
	}
	return tacacstrustpreview.VerifyStagedTransportTrustThrough(server, client, value, now, through)
}

func (s *Store) stagedTACACSClient(ctx context.Context, identity string) (secret.Value, error) {
	if !s.tacacsClientStore(identity) {
		return secret.Value{}, secret.ErrUnavailable
	}
	var value secret.Value
	if err := s.DB.Read(ctx, func(ctx context.Context, conn *sql.Conn) error {
		var err error
		value, err = s.readTACACSClientRequest(ctx, conn)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTACACSClientRequestMissing
		}
		return err
	}); err != nil {
		return secret.Value{}, err
	}
	return value, nil
}

func (s *Store) readTACACSClientRequest(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (secret.Value, error) {
	var purpose, provider string
	var version int
	var envelope []byte
	err := q.QueryRowContext(ctx, `
		SELECT purpose,provider,key_version,envelope FROM secret_records WHERE partition=? AND id=?
	`, s.Partition, tacacsClientID).Scan(&purpose, &provider, &version, &envelope)
	if err != nil {
		return secret.Value{}, err
	}
	var meta secret.Envelope
	if purpose != tacacsClientPurpose || provider != secret.Provider ||
		len(envelope) > 2*secret.MaximumBytes || json.Unmarshal(envelope, &meta) != nil || meta.KeyVersion != version {
		return secret.Value{}, secret.ErrUnavailable
	}
	return s.Ring.Open(s.DatabaseID, s.Partition, tacacsClientID, tacacsClientPurpose, envelope)
}

func (s *Store) createTACACSClientCSR(ctx context.Context, tx *sql.Tx, identity string) ([]byte, error) {
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM secret_records WHERE partition=?", s.Partition).Scan(&count); err != nil {
		return nil, err
	}
	if count >= maxRecords {
		return nil, secret.ErrUnavailable
	}
	request, value, err := tacacstrustpreview.NewClientRequest(identity)
	if err != nil {
		return nil, err
	}
	blob, err := s.Ring.Seal(s.DatabaseID, s.Partition, tacacsClientID, tacacsClientPurpose, value)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO secret_records VALUES(?,?,?,?,?,?)",
		s.Partition, tacacsClientID, tacacsClientPurpose, secret.Provider, s.Ring.Active, blob)
	return request, err
}
