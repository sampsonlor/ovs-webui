//go:build linux

package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/buildinfo"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/secret"
)

func TestOfflineTACACSClientCSRRespectsManagerGuard(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	database, keyDir := filepath.Join(root, "manager.db"), filepath.Join(root, "secret-keys")
	opts := sqlite.Options{Path: database, Kind: repository.Manager, SoftwareVersion: buildinfo.SoftwareVersion()}
	if err := sqlite.Initialize(ctx, opts); err != nil {
		t.Fatal(err)
	}
	if _, err := secret.InitializeKeys(keyDir, nil); err != nil {
		t.Fatal(err)
	}
	const identity = "switch.example.test"
	active, err := sqlite.OpenCurrentSchema(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = active.Close() })
	if csr, err := prepareTACACSClientCSR(ctx, database, keyDir, identity); csr != nil || err == nil {
		t.Fatal("offline request bypassed the running Manager guard", err)
	}
	if err := active.Close(); err != nil {
		t.Fatal(err)
	}
	first, err := prepareTACACSClientCSR(ctx, database, keyDir, identity)
	if err != nil || len(first) == 0 {
		t.Fatal("offline request did not create a public CSR", err)
	}
	again, err := prepareTACACSClientCSR(ctx, database, keyDir, identity)
	if err != nil || !bytes.Equal(again, first) {
		t.Fatal("retry opened a different request", err)
	}
}

func TestOfflineTACACSClientCSRRejectsConflictingFlags(t *testing.T) {
	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	identity := flags.String(prepareTACACSClientCSRFlag, "", "")
	flags.Bool("bootstrap-admin", false, "")
	if err := flags.Parse([]string{"--" + prepareTACACSClientCSRFlag, "switch.example.test", "--bootstrap-admin"}); err != nil {
		t.Fatal(err)
	}
	var output, failure bytes.Buffer
	if code := runTACACSClientCSR(flags, *identity, "/unopened", "", &output, &failure); code != 2 ||
		output.Len() != 0 || failure.String() != "TACACS_CLIENT_CSR_CONFIGURATION_INVALID\n" {
		t.Fatalf("unexpected command result %d, %q, %q", code, &output, &failure)
	}
}
