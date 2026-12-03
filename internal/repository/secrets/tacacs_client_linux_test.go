//go:build linux

package secrets

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/secret"
)

func TestTACACSClientCSRWriteOnceAndFailsClosed(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	opts := sqlite.Options{Path: filepath.Join(root, "manager.db"), Kind: repository.Manager, SoftwareVersion: "csr-test"}
	if err := sqlite.Initialize(ctx, opts); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.OpenCurrentSchema(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ring, err := secret.NewRing(1, map[int][]byte{1: bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	store, err := New(ctx, db, secret.Privileged, ring)
	if err != nil {
		t.Fatal(err)
	}
	const name = "switch.example.test"
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if csr, err := store.PrepareTACACSClientCSR(canceled, name); csr != nil || err == nil {
		t.Fatal("canceled request produced a CSR", err)
	}
	var count int
	if err := db.Read(ctx, func(ctx context.Context, conn *sql.Conn) error {
		return conn.QueryRowContext(ctx, "SELECT count(*) FROM secret_records").Scan(&count)
	}); err != nil || count != 0 {
		t.Fatal("canceled request changed the store", count, err)
	}
	first, err := store.PrepareTACACSClientCSR(ctx, name)
	if err != nil || len(first) == 0 {
		t.Fatal("could not create the first public request", err)
	}
	readEnvelope := func() []byte {
		t.Helper()
		var sealed []byte
		err := db.Read(ctx, func(ctx context.Context, conn *sql.Conn) error {
			return conn.QueryRowContext(ctx, "SELECT envelope FROM secret_records WHERE partition=? AND id=?", secret.Privileged, tacacsClientID).Scan(&sealed)
		})
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	sealed := readEnvelope()
	if bytes.Contains(sealed, first) || bytes.Contains(sealed, []byte(name)) {
		t.Fatal("unencrypted request material persisted")
	}
	if again, err := store.PrepareTACACSClientCSR(ctx, name); err != nil || !bytes.Equal(again, first) || !bytes.Equal(sealed, readEnvelope()) {
		t.Fatal("retry replaced the sealed original", err)
	}
	if different, err := store.PrepareTACACSClientCSR(ctx, "192.0.2.4"); different != nil || !errors.Is(err, ErrTACACSClientIdentityConflict) {
		t.Fatal("identity replacement was accepted", err)
	}
	if _, err := store.Get(ctx, tacacsClientID, "tls-identity"); !errors.Is(err, secret.ErrUnavailable) {
		t.Fatal("request was accessible as a TLS listener identity", err)
	}
	wrongRing, err := secret.NewRing(1, map[int][]byte{1: bytes.Repeat([]byte{4}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	unreadable, err := New(ctx, db, secret.Privileged, wrongRing)
	if err != nil {
		t.Fatal(err)
	}
	if csr, err := unreadable.PrepareTACACSClientCSR(ctx, name); csr != nil || !errors.Is(err, secret.ErrUnavailable) ||
		!bytes.Equal(sealed, readEnvelope()) {
		t.Fatal("the command replaced the record when its key was unavailable", err)
	}
	corrupt := bytes.Clone(sealed)
	corrupt[len(corrupt)-1] = ' '
	if err := db.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE secret_records SET envelope=? WHERE partition=? AND id=?", corrupt, secret.Privileged, tacacsClientID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if csr, err := store.PrepareTACACSClientCSR(ctx, name); csr != nil || !errors.Is(err, secret.ErrUnavailable) || !bytes.Equal(corrupt, readEnvelope()) {
		t.Fatal("unreadable record was replaced or exposed", err)
	}
}
