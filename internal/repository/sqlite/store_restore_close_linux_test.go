//go:build linux

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestOpenCurrentSchemaClosesWALFromBackupWithoutWrite(t *testing.T) {
	for _, kind := range []repository.Kind{repository.Manager, repository.Web} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			sourceDir, workingDir := filepath.Join(root, "source"), filepath.Join(root, "working")
			for _, dir := range []string{sourceDir, workingDir} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			opts := Options{Path: filepath.Join(sourceDir, "source.db"), Kind: kind, SoftwareVersion: "test-restore-close"}
			if err := Initialize(ctx, opts); err != nil {
				t.Fatal(err)
			}
			source, err := Open(ctx, opts)
			if err != nil {
				_ = source.Close()
				t.Fatal(err)
			}
			defer source.Close()
			wantEpoch := repository.NewID()
			if err = source.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, "UPDATE api_authority SET epoch=? WHERE singleton=1", wantEpoch)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			backup, err := source.Backup(ctx)
			if err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(filepath.Join(backup, "database.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			opts.Path = filepath.Join(workingDir, string(kind)+".db")
			if err = os.WriteFile(opts.Path, body, 0600); err != nil {
				t.Fatal(err)
			}

			// A restore command can reject a key after opening the current
			// schema and before the writer executes a security transaction.
			working, err := OpenCurrentSchema(ctx, opts)
			if err != nil {
				_ = working.Close()
				t.Fatal(err)
			}
			if err = working.Close(); err != nil {
				t.Fatal(err)
			}
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				if _, err := os.Lstat(opts.Path + suffix); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("clean close left database sidecar %s: %v", suffix, err)
				}
			}
			image, err := os.Open(opts.Path)
			if err != nil {
				t.Fatal(err)
			}
			defer image.Close()
			info, err := image.Stat()
			if err != nil {
				t.Fatal(err)
			}
			proof, closeImage, err := openPinnedRestoreImage(image, info)
			if err != nil {
				t.Fatal(err)
			}
			defer closeImage()
			var epoch string
			if err = proof.QueryRowContext(ctx, "SELECT epoch FROM api_authority WHERE singleton=1").Scan(&epoch); err != nil || epoch != wantEpoch {
				t.Fatalf("closed image changed the restored epoch: %q, %v", epoch, err)
			}
		})
	}
}
