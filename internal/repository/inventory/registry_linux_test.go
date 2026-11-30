//go:build linux

package inventory

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	domain "github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
)

func TestPersistentIdentitiesTombstonesAndReviewedReconciliation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	_ = os.Chmod(dir, 0700)
	options := sqlite.Options{Path: filepath.Join(dir, "manager.db"), Kind: repository.Manager, SoftwareVersion: "test"}
	if err := sqlite.Initialize(ctx, options); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	reg, _ := New(store)
	o := domain.Observation{Evidence: evidence(), Rows: domain.Rows{"Port": {"original": {UUID: "original", Values: map[string]any{"name": "same-name"}}}}}
	d, err := reg.Reconcile(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	id := d.Bindings["Port/original"].ManagementID
	generation := d.Generation
	_ = store.Close()
	store, err = sqlite.Open(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	reg, _ = New(store)
	o.Evidence.ObservedAt = o.Evidence.ObservedAt.Add(time.Second)
	o.Evidence.Continuous = false
	d, err = reg.Reconcile(ctx, o)
	if err != nil || d.Generation != generation || d.Bindings["Port/original"].ManagementID != id {
		t.Fatal("ordinary restart changed identity", err)
	}
	delete(o.Rows["Port"], "original")
	d, err = reg.Reconcile(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	o.Rows["Port"]["new"] = domain.Row{UUID: "new", Values: map[string]any{"name": "same-name"}}
	d, err = reg.Reconcile(ctx, o)
	if err != nil || d.Bindings["Port/new"].ManagementID == id {
		t.Fatal("name inherited old identity", err)
	}
	var tombstone string
	err = store.Read(ctx, func(ctx context.Context, c *sql.Conn) error {
		return c.QueryRowContext(ctx, "SELECT state FROM identities WHERE management_id=?", id).Scan(&tombstone)
	})
	if err != nil || tombstone != "tombstone" {
		t.Fatal("tombstone missing", err)
	}
	o.Evidence.File.Inode++
	d, err = reg.Reconcile(ctx, o)
	if err != nil || d.State != "reconciliation-required" || len(d.Bindings) != 0 {
		t.Fatal("replacement auto-associated", err)
	}
	if _, err = reg.Accept(ctx, o, "bad-digest", "reviewed synthetic restore"); err == nil {
		t.Fatal("unreviewed evidence accepted")
	}
	d, err = reg.Accept(ctx, o, d.PendingDigest, "reviewed synthetic restore")
	if err != nil || d.Generation == generation || d.State != "confirmed" {
		t.Fatal("explicit reconciliation failed", err)
	}
	var audits int
	err = store.Read(ctx, func(ctx context.Context, c *sql.Conn) error {
		return c.QueryRowContext(ctx, "SELECT count(*) FROM auth_audit WHERE operation='inventory-explicit-reconciliation'").Scan(&audits)
	})
	if err != nil || audits != 1 {
		t.Fatal("review audit missing", err)
	}
}

func TestRestoredReviewRequiresTheCurrentEpochAndNativeEvidence(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	options := sqlite.Options{Path: filepath.Join(dir, "manager.db"), Kind: repository.Manager, SoftwareVersion: "test"}
	if err := sqlite.Initialize(ctx, options); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.OpenCurrentSchema(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, _ := New(store)
	target := domain.Observation{Evidence: evidence(), Rows: domain.Rows{"Port": {"same-native-id": {UUID: "same-native-id"}}}}
	before, err := reg.Reconcile(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ReviewRestored(ctx); err == nil {
		t.Fatal("an ordinary generation was admitted to the offline restore workflow")
	}
	markRestored := func() {
		t.Helper()
		err := store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "UPDATE auth_state SET epoch=? WHERE singleton=1", repository.NewID()); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE inventory_state SET state='reconciliation-required',reason='management-restore',pending_digest='',restore_required=1 WHERE singleton=1")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	markRestored()
	first, err := reg.ReviewRestored(ctx)
	if err != nil {
		t.Fatal(err)
	}
	markRestored()
	review, err := reg.ReviewRestored(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const reason = "Reviewed restore of exact native database"
	if _, err := reg.AcceptRestored(ctx, target, first.Digest(target), reason); err == nil {
		t.Fatal("digest was reusable across two security epochs")
	}
	changed := target
	changed.Evidence.File.Inode++
	if _, err := reg.AcceptRestored(ctx, changed, review.Digest(target), reason); err == nil {
		t.Fatal("review allowed a different native database file")
	}
	next, err := reg.AcceptRestored(ctx, target, review.Digest(target), reason)
	if err != nil || next.Generation == before.Generation || next.State != "confirmed" ||
		next.Bindings["Port/same-native-id"].ManagementID == before.Bindings["Port/same-native-id"].ManagementID {
		t.Fatalf("restore did not allocate fresh identities: %v", err)
	}
}
