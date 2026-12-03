package auth

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/migrations"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	_ "modernc.org/sqlite"
)

func TestProfileBindingOrphanUsesPersistedOwnerAndPrivateReceipt(t *testing.T) {
	ctx := t.Context()
	dsn := "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "manager.db")) + "?_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, migration := range migrations.For(repository.Manager) {
		exec(migration.SQL)
	}
	owner, role, ownerRev := repository.NewID(), repository.NewID(), repository.NewID()
	exec("INSERT INTO principals VALUES(?,?,0,?)", owner, "synthetic-orphan", []byte{})
	exec("INSERT INTO auth_principals VALUES(?,?,1)", owner, ownerRev)
	networkCaps, err := json.Marshal(Templates()["NetworkAdmin"])
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO roles VALUES(?,?)", role, networkCaps)
	exec("INSERT INTO auth_roles VALUES(?,?,?)", role, "Synthetic", repository.NewID())
	exec("INSERT INTO principal_roles VALUES(?,?)", owner, role)
	if _, _, err = profileBindingOrphanReason(ctx, db, owner); ErrorCode(err) != "PROFILE_BINDING_OWNER_AUTHORIZED" {
		t.Fatalf("an authorized principal without a current session became an orphan: %v", err)
	}
	exec("DELETE FROM principal_roles WHERE principal_id=?", owner)
	if reason, rev, err := profileBindingOrphanReason(ctx, db, owner); reason != "owner-scope-lost" || rev != ownerRev || err != nil {
		t.Fatalf("lost persisted scope was not established: %s %v", reason, err)
	}
	exec("INSERT INTO principal_roles VALUES(?,?)", owner, role)
	exec("UPDATE principals SET disabled=1,password_verifier=x'' WHERE id=?", owner)
	if reason, rev, err := profileBindingOrphanReason(ctx, db, owner); reason != "owner-disabled" || rev != ownerRev || err != nil {
		t.Fatalf("disabled principal was not established: %s %v", reason, err)
	}
	if _, _, err = profileBindingOrphanReason(ctx, db, repository.NewID()); ErrorCode(err) != "PROFILE_BINDING_OWNER_STATE_INVALID" {
		t.Fatalf("missing principal was accepted as an orphan: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	portID, revision, audit, correlation := repository.NewID(), repository.NewID(), repository.NewID(), repository.NewID()
	requestID, digest := apitypes.RequestID(now), strings.Repeat("b", 64)
	exec(`INSERT INTO access_vlan_profile_recovery_receipts VALUES(?,?,?,?,?,?,?,?,?)`,
		requestID, digest, portID, revision, profileRecoveryOrigin, "owner-disabled", audit, correlation, now.UnixMilli())
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// The terminal receipt must be usable after expiration and after Audit
	// retention, even when there is no longer a live binding to resolve.
	receipt, err := releaseProfileBindingOrphan(ctx, tx, nil, now.Add(48*time.Hour), portID, requestID, digest)
	if err != nil || receipt.Origin != profileRecoveryOrigin || receipt.AuditID != audit ||
		receipt.CorrelationID != correlation || receipt.BindingRevision != revision || !receipt.CompletedAt.Equal(now) {
		t.Fatal("private terminal receipt failed exact replay", receipt, err)
	}
	_, err = releaseProfileBindingOrphan(ctx, tx, nil, now, repository.NewID(), requestID, digest)
	if ErrorCode(err) != "PROFILE_BINDING_RECOVERY_REPLAY_MISMATCH" {
		t.Fatal("changed Port reused an existing private receipt", err)
	}
	_, err = releaseProfileBindingOrphan(ctx, tx, nil, now.Add(48*time.Hour), portID, apitypes.RequestID(now), digest)
	if ErrorCode(err) != "PROFILE_BINDING_RECOVERY_REVIEW_EXPIRED" {
		t.Fatal("expired unknown recovery request remained admissible", err)
	}
}
