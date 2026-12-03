//go:build linux

package runtimehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestExactPackageStatusSnapshotRejectsAliasesAndDrift(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root-owned file fixture")
	}
	dir := t.TempDir()
	status := filepath.Join(dir, "status")
	raw := []byte("Package: openvswitch-common\nStatus: install ok installed\n")
	if err := os.WriteFile(status, raw, 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	approved := hex.EncodeToString(digest[:])
	if got, pin, ok := readBoundedOVSFile(t.Context(), status, 256, true); !ok || string(got) != string(raw) || pin != approved {
		t.Fatalf("exact regular file did not qualify: %v", ok)
	}
	if got, ok := ReadApprovedHostFile(t.Context(), status, approved, 256); !ok || string(got) != string(raw) {
		t.Fatal("an independently approved file was withheld")
	}
	incorrect := hex.EncodeToString(make([]byte, sha256.Size))
	if got, ok := ReadApprovedHostFile(t.Context(), status, incorrect, 256); ok || got != nil {
		t.Fatal("an incorrect approval provided file contents")
	}

	hard, symlink := filepath.Join(dir, "linked"), filepath.Join(dir, "alias")
	if err := os.Link(status, hard); err != nil {
		t.Fatal(err)
	}
	requireUnavailablePackageStatus(t, t.Context(), status, 256)
	if err := os.Remove(hard); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(status, symlink); err != nil {
		t.Fatal(err)
	}
	requireUnavailablePackageStatus(t, t.Context(), symlink, 256)
	requireUnavailablePackageStatus(t, t.Context(), status, 5)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	requireUnavailablePackageStatus(t, ctx, status, 256)

	// Replace the path while reading the descriptor using an independent
	// file with identical bytes. Digest equality does not prove identity.
	replacement := filepath.Join(dir, "replacement")
	if err := os.WriteFile(replacement, raw, 0600); err != nil {
		t.Fatal(err)
	}
	swap := &replacePackageStatusContext{Context: t.Context(), swap: func() {
		if err := os.Rename(replacement, status); err != nil {
			t.Fatal(err)
		}
	}}
	requireUnavailablePackageStatus(t, swap, status, 256)
	if swap.calls < 2 {
		t.Fatal("test did not reach the file read")
	}
}

type replacePackageStatusContext struct {
	context.Context
	calls int
	swap  func()
}

func (c *replacePackageStatusContext) Err() error {
	c.calls++
	if c.calls == 2 {
		c.swap()
	}
	return c.Context.Err()
}

func requireUnavailablePackageStatus(t *testing.T, ctx context.Context, path string, limit int64) {
	t.Helper()
	if raw, pin, ok := readBoundedOVSFile(ctx, path, limit, true); ok || raw != nil || pin != "" {
		t.Fatal("untrusted file produced package status evidence")
	}
}
