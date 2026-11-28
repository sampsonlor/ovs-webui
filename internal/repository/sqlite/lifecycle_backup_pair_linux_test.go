//go:build linux

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVerifyLifecycleBackupOriginUsesTheClosedArchive(t *testing.T) {
	manager, web := backupPairStores(t)
	root := privateBackupPairRoot(t)
	ctx := t.Context()
	owner := LifecycleBackupOrigin{
		GenerationID: "12345678-1234-4234-9234-123456789abc",
		SchemaSHA256: strings.Repeat("a", 64), RootUUID: "12345678-1234-4234-9234-123456789abd",
	}
	envelope, err := json.Marshal(map[string]any{
		"database": "Open_vSwitch", "schema": owner.SchemaSHA256, "root": owner.RootUUID,
		"observed_at": time.Now().UTC(), "continuous": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = manager.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO generations VALUES(?,?,1)", owner.GenerationID, envelope); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO inventory_state VALUES(1,?,'confirmed','observed',?,'',0)", owner.GenerationID, envelope)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	archive, err := PublishBackupPair(ctx, root, manager, web)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := VerifyLifecycleBackupOrigin(ctx, root, archive.ID)
	if err != nil {
		t.Fatal(err)
	}
	want, err := VerifyBackupPairIdentity(ctx, root, archive.ID)
	if err != nil {
		t.Fatal(err)
	}
	identity, origin, err := verified.Current(ctx)
	if err != nil || identity.PairID != archive.ID || identity.ManifestSHA256 != want.ManifestSHA256 || origin != owner || identity.VerifiedAt.IsZero() {
		t.Fatalf("wrong closed archive evidence: %+v %+v %v", identity, origin, err)
	}
	if _, err = PublishBackupPair(ctx, root, manager, web); err != nil {
		t.Fatal(err)
	}
	if _, _, err = verified.Current(ctx); err != nil {
		t.Fatalf("an unrelated archive invalidated a verified pair: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err = verified.Current(cancelled); err == nil {
		t.Fatal("cancelled observation retained archive proof")
	}

	webImage := filepath.Join(root, backupPairPrefix+archive.ID, "web", pairDatabaseFile)
	before, err := os.Stat(webImage)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(webImage, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteAt([]byte("changed"), 0)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	if err = os.Chtimes(webImage, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, _, err = verified.Current(ctx); err == nil {
		t.Fatal("in-place change with the same size and mtime retained verified archive proof")
	}
}

func TestVerifyLifecycleBackupOriginRefusesAnArchiveWithoutManagedOrigin(t *testing.T) {
	manager, web := backupPairStores(t)
	root := privateBackupPairRoot(t)
	archive, err := PublishBackupPair(t.Context(), root, manager, web)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = VerifyBackupPairIdentity(t.Context(), root, archive.ID); err != nil {
		t.Fatal(err)
	}
	if verified, err := VerifyLifecycleBackupOrigin(t.Context(), root, archive.ID); err == nil || verified != nil {
		t.Fatal("integrity alone supplied a verified archive origin")
	}
}
