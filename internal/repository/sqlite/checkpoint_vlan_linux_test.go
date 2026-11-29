//go:build linux

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/execution"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestVLANCheckpointOfflinePublicationAndIndependentVerification(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root for the isolated owner-only offline checkpoint fixture")
	}
	manager, _ := backupPairStores(t)
	source, bindings := vlanCheckpointFixture(t)
	req := VLANCheckpointRequest{Root: privateBackupPairRoot(t), Generation: source.manifest.InstanceGeneration, TransactionID: source.manifest.TransactionID}
	ctx := t.Context()
	seedConfirmedVLANCheckpoint(t, manager, source, bindings)
	dbPath := manager.options.Path
	if _, err := PublishVLANCheckpoint(ctx, dbPath, req); err == nil || !exactPairEntries(req.Root) {
		t.Fatal("live Manager or partial checkpoint accepted")
	}
	manager.Close()
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	bad := req
	bad.Generation = repository.NewID()
	if _, err := PublishVLANCheckpoint(ctx, dbPath, bad); err == nil || !exactPairEntries(req.Root) {
		t.Fatal("unreviewed generation changed the destination")
	}
	report, err := PublishVLANCheckpoint(ctx, dbPath, req)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(req.Root, checkpointFileName)
	info, err := os.Lstat(path)
	if err != nil || !safeFile(info, 0) {
		t.Fatalf("published checkpoint must be owner-only: %v", err)
	}
	if after, err := os.ReadFile(dbPath); err != nil || !bytes.Equal(before, after) {
		t.Fatal("publication changed the original Manager database")
	}
	if err := os.Rename(dbPath, dbPath+".offline"); err != nil {
		t.Fatal(err)
	}
	result, err := VerifyVLANCheckpoint(ctx, req)
	if err != nil || result.SHA256 != report.SHA256 || result.Manifest.TransactionID != req.TransactionID {
		t.Fatal("failed independent verification with no database path", err)
	}
	if _, err := VerifyVLANCheckpoint(ctx, bad); err == nil {
		t.Fatal("unrelated generation verified")
	}
	newer := report
	newer.Manifest.ConfirmedAt = newer.Manifest.ConfirmedAt.Add(time.Millisecond)
	newer.Manifest.TransactionID = repository.NewID()
	newer.SHA256 = checkpointDigest(newer)
	if _, err := publishVLANCheckpointFile(ctx, req.Root, newer); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil || os.SameFile(info, after) {
		t.Fatal("checkpoint overwrote its previous inode in place")
	}
	if _, err := publishVLANCheckpointFile(ctx, req.Root, report); !errors.Is(err, repository.ErrConflict) {
		t.Fatalf("older file could replace newer: %v", err)
	}
	if _, err := VerifyVLANCheckpoint(ctx, req); err == nil {
		t.Fatal("superseded transaction still resolves as the active file")
	}
}

func seedConfirmedVLANCheckpoint(t *testing.T, manager *Store, source vlanCheckpointSource, bindings []candidate.Binding) string {
	t.Helper()
	owner := repository.NewID()
	id, generation, confirmed := source.manifest.TransactionID, source.manifest.InstanceGeneration, source.manifest.ConfirmedAt
	proof, _ := json.Marshal(map[string]string{"schema": source.schema, "root": source.root})
	record := execution.Record{
		ID: id, Owner: owner, Generation: generation, Sequence: "1", State: "succeeded", Updated: confirmed,
		Outcome: execution.Outcome{Commit: "committed", Applied: "applied"},
	}
	journal, _ := json.Marshal(record)
	private, _ := json.Marshal(struct {
		execution.Record
		Plan json.RawMessage `json:"plan"`
	}{record, source.document})
	if err := manager.Write(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
		for _, row := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO generations VALUES(?,?,1)`, []any{generation, proof}},
			{`INSERT INTO inventory_state VALUES(1,?,'confirmed','fixture',?,'',0)`, []any{generation, proof}},
			{`INSERT INTO principals VALUES(?,'synthetic-owner',1,X'01')`, []any{owner}},
			{`INSERT INTO request_receipts VALUES('test-receipt','test-request',?,'test-corr',?,'test-candidate','rev','digest',X'03','received',1)`, []any{id, owner}},
			{`INSERT INTO transaction_journal VALUES(?,1,'confirmed',?)`, []any{id, journal}},
			{`INSERT INTO jobs VALUES('test-job',?,'succeeded',X'05')`, []any{id}},
			{`INSERT INTO candidate_validations VALUES('test-validation',?,'test-candidate','rev','test-job','test-changeset',1,X'06',X'07')`, []any{owner}},
			{`INSERT INTO field_executions VALUES(?,'test-job',?,'test-validation','succeeded',?,?)`, []any{id, owner, confirmed.UnixMilli(), private}},
			{`INSERT INTO safe_applies VALUES(?,?,'epoch','test-request','confirmed','manager',X'09')`, []any{id, owner}},
			{`INSERT INTO last_known_good VALUES(1,?,?,?,?)`, []any{id, generation, confirmed.UnixMilli(), source.document}},
		} {
			if _, err := tx.ExecContext(ctx, row.sql, row.args...); err != nil {
				return err
			}
		}
		for _, binding := range bindings {
			if _, err := tx.ExecContext(ctx, `INSERT INTO identities VALUES(?,?,?,?,'active')`,
				binding.ManagementID, binding.Generation, binding.Table, binding.OVSUUID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return owner
}

func TestCurrentVLANCheckpointRequiresOwningConfirmedEvidence(t *testing.T) {
	options := options(t)
	options.Kind = repository.Manager
	manager := initialized(t, options)
	source, bindings := vlanCheckpointFixture(t)
	owner := seedConfirmedVLANCheckpoint(t, manager, source, bindings)
	id := source.manifest.TransactionID
	read := func(actor, id string, want error) VLANCheckpoint {
		t.Helper()
		var checkpoint VLANCheckpoint
		err := manager.Read(t.Context(), func(ctx context.Context, q *sql.Conn) error {
			var sequence string
			var readErr error
			checkpoint, sequence, readErr = ReadCurrentVLANCheckpoint(ctx, q, actor, id)
			if !errors.Is(readErr, want) {
				t.Fatalf("wanted %v, got %v", want, readErr)
			}
			if readErr == nil && sequence != "1" {
				t.Fatalf("resource did not retain the confirmed journal sequence: %s", sequence)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return checkpoint
	}
	want := read(owner, id, nil)
	if want.Manifest.TransactionID != id || want.Manifest.InstanceGeneration != source.manifest.InstanceGeneration ||
		!validVLANCheckpoint(want) || read(owner, "", nil).SHA256 != want.SHA256 {
		t.Fatal("list and detail do not share the exact confirmed checkpoint")
	}
	read(repository.NewID(), "", repository.ErrNotFound)
	read(repository.NewID(), id, repository.ErrNotFound)
	read(owner, repository.NewID(), repository.ErrNotFound)

	update := func(query string, args ...any) {
		t.Helper()
		if err := manager.Write(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, query, args...)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	// The marker does not affect the scoped VLAN projection. Changing it in
	// the rolling copy must still fail against the original execution plan.
	update(`UPDATE last_known_good SET document=CAST(json_set(CAST(document AS TEXT),'$.marker','forged') AS BLOB)`)
	read(owner, id, repository.ErrUnavailable)
	update(`UPDATE last_known_good SET document=?`, source.document)
	update(`UPDATE transaction_journal SET sequence=sequence+1 WHERE transaction_id=?`, id)
	read(owner, id, repository.ErrUnavailable)
	update(`UPDATE transaction_journal SET sequence=sequence-1 WHERE transaction_id=?`, id)
	update(`UPDATE inventory_state SET restore_required=1 WHERE singleton=1`)
	read(owner, id, repository.ErrNotFound)
}

func TestVLANCheckpointInterruptedStagingPreservesVerifiedCheckpoint(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root for the isolated owner-only offline checkpoint fixture")
	}
	source, bindings := vlanCheckpointFixture(t)
	report, err := projectVLANCheckpoint(source, checkpointFixtureBindings(bindings))
	if err != nil {
		t.Fatal(err)
	}
	req := VLANCheckpointRequest{Root: privateBackupPairRoot(t), Generation: report.Manifest.InstanceGeneration, TransactionID: report.Manifest.TransactionID}
	ctx := t.Context()
	if _, err := publishVLANCheckpointFile(ctx, req.Root, report); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(req.Root, checkpointPendingName)
	bytesBeforeFailure := []byte("{incomplete publication")
	if err := os.WriteFile(pending, bytesBeforeFailure, 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireGuard(filepath.Join(req.Root, checkpointFileName))
	if err != nil {
		t.Fatal(err)
	}
	_, busy := VerifyVLANCheckpoint(ctx, req)
	lock.close()
	if busy == nil {
		t.Fatal("verification did not honor the publisher lock")
	}
	got, err := VerifyVLANCheckpoint(ctx, req)
	held, readErr := os.ReadFile(pending)
	if err != nil || readErr != nil || got.SHA256 != report.SHA256 || !bytes.Equal(held, bytesBeforeFailure) {
		t.Fatalf("interrupted staging altered or blocked the prior verified checkpoint: %v %v", err, readErr)
	}
	if _, err := publishVLANCheckpointFile(ctx, req.Root, report); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(pending); !os.IsNotExist(err) {
		t.Fatalf("publisher did not clear the exact interrupted slot: %v", err)
	}
	if got, err := VerifyVLANCheckpoint(ctx, req); err != nil || got.SHA256 != report.SHA256 {
		t.Fatalf("idempotent publication failed to preserve the prior checkpoint: %v", err)
	}
}
