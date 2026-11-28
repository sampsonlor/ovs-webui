//go:build linux

package ovsdb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSpanningTreeSourceFDReadlinkRequiresCompleteObservation(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"10", "11"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		errno  error
		target string
		want   error
	}{
		{name: "listed-fd-disappeared", errno: unix.ENOENT, want: sourceProcessFDVanished},
		{name: "permission-denied", errno: unix.EACCES, want: sourceProcessFDsUnproven},
		{name: "interrupted-readlink", errno: unix.EINTR, want: sourceProcessFDsUnproven},
		{name: "malformed-inode", target: "socket:[0]", want: sourceUnproven},
		{name: "complete", target: "socket:[22]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := listedProcessSocketInodes(t.Context(), entries, func(name string) (string, error) {
				if name == "10" {
					return "socket:[21]", nil
				}
				if tc.errno != nil {
					return "", &os.PathError{Op: "readlink", Path: "/private/example", Err: tc.errno}
				}
				return tc.target, nil
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.want != nil && got != nil {
				t.Fatal("incomplete enumeration returned socket authority", got)
			}
			if tc.want == nil && !reflect.DeepEqual(got, map[uint32]bool{21: true, 22: true}) {
				t.Fatal("complete enumeration lost a socket", got)
			}
		})
	}
}

func TestSpanningTreeSourceFDResampleRewalksBothOwners(t *testing.T) {
	const switchPID, dbPID = 101, 102
	ctx, closeScope := treeSourceContext(t.Context())
	defer closeScope()
	var visited []int
	first, second, err := sourceSocketOwners(ctx, switchPID, dbPID, func(_ context.Context, pid int) (map[uint32]bool, error) {
		visited = append(visited, pid)
		switch len(visited) {
		case 1:
			return map[uint32]bool{11: true}, nil
		case 2:
			return nil, sourceProcessFDVanished
		case 3:
			return map[uint32]bool{21: true}, nil
		case 4:
			return map[uint32]bool{12: true}, nil
		default:
			t.Fatal("exceeded FD resample allowance")
			return nil, sourceUnproven
		}
	})
	if err != nil || !reflect.DeepEqual(visited, []int{switchPID, dbPID, switchPID, dbPID}) {
		t.Fatal("did not replace both owner enumerations", visited, err)
	}
	if _, err := sourceSocketConnection(first, second, map[uint32]uint32{11: 12, 12: 11}); err == nil {
		t.Fatal("accepted a reciprocal pair using an inode from the discarded enumeration")
	}
	if pair, err := sourceSocketConnection(first, second, map[uint32]uint32{21: 12, 12: 21}); pair != "21:12" || err != nil {
		t.Fatal("fresh reciprocal pair was not accepted", pair, err)
	}

	nested, finish := treeSourceContext(ctx)
	defer finish()
	attempts := 0
	first, second, err = sourceSocketOwners(nested, switchPID, dbPID, func(context.Context, int) (map[uint32]bool, error) {
		attempts++
		return nil, sourceProcessFDVanished
	})
	if attempts != 1 || first != nil || second != nil || !errors.Is(err, sourceProcessFDVanished) {
		t.Fatal("nested check restored the exhausted resample allowance", attempts, first, second, err)
	}
	failure := &treeEvidenceFailure{stage: "witness-source", cause: err}
	if reason := SpanningTreeExecutionEvidenceReason(failure); reason != "spanning-tree-dispatch-witness-source-process-fd-vanished" {
		t.Fatal("missing closed diagnostic for an exhausted resample", reason)
	}
}

func TestSpanningTreeSourceFDResampleRejectsOtherErrorsAndDeadline(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		scans int
	}{
		{name: "listed-entry-disappears-twice", err: sourceProcessFDVanished, scans: 2},
		{name: "directory-unproven", err: sourceProcessFDsUnproven, scans: 1},
		{name: "malformed-inode", err: sourceUnproven, scans: 1},
		{name: "already-expired", err: context.DeadlineExceeded, scans: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.Context()
			if tc.scans == 0 {
				ctx, cancel := context.WithDeadline(parent, time.Now().Add(-time.Second))
				defer cancel()
				parent = ctx
			}
			ctx, closeScope := treeSourceContext(parent)
			defer closeScope()
			scans := 0
			first, second, err := sourceSocketOwners(ctx, 101, 102, func(context.Context, int) (map[uint32]bool, error) {
				scans++
				return nil, tc.err
			})
			if scans != tc.scans || first != nil || second != nil || !errors.Is(err, tc.err) {
				t.Fatal("unexpected resample or socket authority", scans, first, second, err)
			}
		})
	}
}

func TestSpanningTreeSourceFDCancellationDiscardsCompletedScans(t *testing.T) {
	for _, tc := range []struct {
		name        string
		cancelAfter int
	}{
		{name: "switch-owner", cancelAfter: 1},
		{name: "database-owner", cancelAfter: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, closeScope := treeSourceContext(parent)
			defer closeScope()
			scans := 0
			first, second, err := sourceSocketOwners(ctx, 101, 102, func(_ context.Context, pid int) (map[uint32]bool, error) {
				scans++
				if scans == tc.cancelAfter {
					cancel()
				}
				return map[uint32]bool{uint32(pid): true}, nil
			})
			if scans != tc.cancelAfter || first != nil || second != nil || !errors.Is(err, context.Canceled) {
				t.Fatal("cancellation collected or accepted additional socket evidence", scans, first, second, err)
			}
		})
	}
}
