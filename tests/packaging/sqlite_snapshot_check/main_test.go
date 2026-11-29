package main

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSchemaVersionReadsStrictSnapshotWithoutWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manager.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, createErr := db.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY) STRICT;
		INSERT INTO schema_migrations VALUES (1), (3)`)
	if err := db.Close(); err != nil || createErr != nil {
		t.Fatalf("create STRICT fixture: %v, close: %v", createErr, err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	version, err := schemaVersion(t.Context(), path)
	if err != nil || version != 3 {
		t.Fatalf("migration version = %d, err = %v", version, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("closed snapshot changed, err = %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			t.Fatalf("unexpected %s sidecar, err = %v", suffix, err)
		}
		if err := os.WriteFile(path+suffix, []byte("evidence"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := schemaVersion(t.Context(), path); err == nil {
			t.Fatalf("accepted a snapshot with %s sidecar", suffix)
		}
		if err := os.Remove(path + suffix); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSchemaVersionRejectsDamagedSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.db")
	if err := os.WriteFile(path, []byte("not a SQLite file"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := schemaVersion(t.Context(), path); err == nil {
		t.Fatal("accepted an invalid snapshot")
	}
}
