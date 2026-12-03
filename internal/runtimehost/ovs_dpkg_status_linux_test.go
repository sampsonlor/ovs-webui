//go:build linux

package runtimehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDpkgStatusWithholdsEvidenceWhileDpkgReplaysUpdates(t *testing.T) {
	query, err := exec.LookPath("dpkg-query")
	if err != nil {
		t.Skip("dpkg-query is required to compare the isolated database view")
	}
	dir := t.TempDir()
	updates := filepath.Join(dir, "updates")
	if err = os.Mkdir(updates, 0700); err != nil {
		t.Fatal(err)
	}
	writeStatus := func(path, state string) []byte {
		t.Helper()
		raw := []byte("Package: openvswitch-common\n" +
			"Status: install ok " + state + "\n" +
			"Architecture: " + runtime.GOARCH + "\n" +
			"Version: 3.3.9-0ubuntu0.24.04.1\n" +
			"Maintainer: Test fixture <fixture@example.invalid>\n" +
			"Description: Isolated package status fixture\n\n")
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	requireDpkgStatus := func(expected string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, query, "--admindir="+dir, "--showformat=${Status}", "--show", "openvswitch-common")
		command.Env = []string{"LC_ALL=C"}
		text, err := command.CombinedOutput()
		if err != nil || strings.TrimSpace(string(text)) != expected {
			t.Fatalf("isolated dpkg status = %q, %v; want %q", text, err, expected)
		}
	}
	owner := uint32(os.Geteuid())
	status := filepath.Join(dir, "status")
	original := writeStatus(status, "installed")
	requireDpkgStatus("install ok installed")
	if raw, _, ok := readNobleDpkgStatus(t.Context(), dir, owner); !ok || string(raw) != string(original) {
		t.Fatal("settled status was withheld")
	}

	// Write in the opposite order from dpkg's numeric journal replay.
	latest := filepath.Join(updates, "0001")
	first := filepath.Join(updates, "0000")
	writeStatus(latest, "half-configured")
	writeStatus(first, "unpacked")
	requireDpkgStatus("install ok half-configured")
	if raw, err := os.ReadFile(status); err != nil || string(raw) != string(original) {
		t.Fatal("the query must leave the old status file unchanged")
	}
	if raw, digest, ok := readNobleDpkgStatus(t.Context(), dir, owner); ok || raw != nil || digest != "" {
		t.Fatal("an interrupted update returned a base status snapshot")
	}

	// Model the checkpoint publication order: commit status, then clear updates.
	current := writeStatus(status, "half-configured")
	if raw, digest, ok := readNobleDpkgStatus(t.Context(), dir, owner); ok || raw != nil || digest != "" {
		t.Fatal("the snapshot qualified before journal cleanup")
	}
	for _, journal := range []string{first, latest} {
		if err := os.Remove(journal); err != nil {
			t.Fatal(err)
		}
	}
	requireDpkgStatus("install ok half-configured")
	if raw, _, ok := readNobleDpkgStatus(t.Context(), dir, owner); !ok || string(raw) != string(current) {
		t.Fatal("the committed status did not qualify after updates were incorporated")
	}
}

func TestDpkgStatusRequiresAnEmptyStableUpdatesDirectory(t *testing.T) {
	owner := uint32(os.Geteuid())
	raw := []byte("Package: openvswitch-common\nStatus: install ok installed\n")
	sum := sha256.Sum256(raw)
	newFixture := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		updates := filepath.Join(dir, "updates")
		if err := os.Mkdir(updates, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "status"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		return dir, updates
	}
	t.Run("idle package database", func(t *testing.T) {
		dir, _ := newFixture(t)
		got, digest, ok := readNobleDpkgStatus(t.Context(), dir, owner)
		if !ok || string(got) != string(raw) || digest != hex.EncodeToString(sum[:]) {
			t.Fatal("settled base status did not qualify")
		}
	})
	interrupted := []byte("Package: openvswitch-common\nStatus: install ok unpacked\n")
	for _, scenario := range []struct {
		name   string
		change func(string) error
		during bool
	}{
		{"pending update", func(updates string) error {
			return os.WriteFile(filepath.Join(updates, "0000"), interrupted, 0600)
		}, false},
		{"missing update directory", os.Remove, false},
		{"writable by other users", func(updates string) error {
			return os.Chmod(updates, 0777)
		}, false},
		{"aliased update directory", func(updates string) error {
			moved := updates + "-moved"
			if err := os.Rename(updates, moved); err != nil {
				return err
			}
			return os.Symlink(moved, updates)
		}, false},
		{"journal appears during read", func(updates string) error {
			return os.WriteFile(filepath.Join(updates, "0000"), interrupted, 0600)
		}, true},
		{"empty directory replaced during read", func(updates string) error {
			if err := os.Rename(updates, updates+"-moved"); err != nil {
				return err
			}
			return os.Mkdir(updates, 0700)
		}, true},
		{"empty directory changes during read", func(updates string) error {
			earlier := time.Now().Add(-time.Hour)
			return os.Chtimes(updates, earlier, earlier)
		}, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir, updates := newFixture(t)
			change := func() {
				if err := scenario.change(updates); err != nil {
					t.Fatal(err)
				}
			}
			ctx := t.Context()
			swap := &replacePackageStatusContext{Context: ctx, swap: change}
			if scenario.during {
				ctx = swap
			} else {
				change()
			}
			if got, digest, ok := readNobleDpkgStatus(ctx, dir, owner); ok || got != nil || digest != "" {
				t.Fatal("unstable update directory produced package status evidence")
			}
			if scenario.during && swap.calls < 2 {
				t.Fatal("test did not reach the status read")
			}
		})
	}
	t.Run("canceled", func(t *testing.T) {
		dir, _ := newFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if got, digest, ok := readNobleDpkgStatus(ctx, dir, owner); ok || got != nil || digest != "" {
			t.Fatal("canceled read produced package status evidence")
		}
	})
}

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
