//go:build linux

package runtimehost

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOVSLifecycleNativeUnixPeerHash(t *testing.T) {
	// The listener and executable are this test process. No OVS, package
	// manager, or host interface is involved.
	dir, err := os.MkdirTemp("", "ovs-life-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "daemon.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	connections := make(chan error, 8)
	go func() {
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			var payload [1]byte
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, readErr := conn.Read(payload[:])
			_ = conn.Close()
			if n != 0 || readErr != io.EOF {
				readErr = fmt.Errorf("unexpected wire data (%d bytes): %v", n, readErr)
			} else {
				readErr = nil
			}
			connections <- readErr
		}
	}()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		t.Fatal(err)
	}
	owner := uint32(os.Geteuid())
	endpoint := OVSDaemonEndpoint{Socket: socket, Executable: exe, PeerUID: owner}
	got := observeOVSDaemon(context.Background(), endpoint, owner)
	if got.State != OVSProofVerified || got.VersionState != OVSProofUnknown ||
		got.ExecutableSHA256 != fmt.Sprintf("%x", digest.Sum(nil)) || !ovsDigest(got.ProcessIdentity) || got.ObservedAt.IsZero() {
		t.Fatalf("ordinary private Unix peer was not proven: %+v", got)
	}
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := socketOVSPeer(conn, owner+1); ok {
		_ = conn.Close()
		t.Fatal("kernel-attested wrong UID yielded evidence")
	}
	_ = conn.Close()

	endpoint.Executable = filepath.Join(dir, "different-executable")
	if err := os.WriteFile(endpoint.Executable, []byte("different"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := observeOVSDaemon(context.Background(), endpoint, owner); got.State != OVSProofContradicted || got.ExecutableSHA256 != "" {
		t.Fatalf("different executable received proof: %+v", got)
	}
	select {
	case err := <-connections:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no connection was observed by the disposable listener")
	}
}

func TestOVSLifecycleNativeWritableAliasAndStartTime(t *testing.T) {
	dir := t.TempDir()
	writable := filepath.Join(dir, "writable")
	if err := os.Mkdir(writable, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(writable, 0777); err != nil {
		t.Fatal(err)
	}
	terminal := filepath.Join(dir, "reviewed")
	if err := os.WriteFile(terminal, []byte("reviewed"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(writable, "unreviewed")
	if err := os.Symlink(terminal, link); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "looks-reviewed")
	if err := os.Symlink(link, alias); err != nil {
		t.Fatal(err)
	}
	if path, _, err := ovsPathIdentity(alias, uint32(os.Geteuid())); path != "" || err != errOVSPathUntrusted {
		t.Fatal("a writable intermediate symlink component was trusted")
	}
	if path, _, err := ovsPathIdentity(terminal, uint32(os.Geteuid())); path != terminal || err != nil {
		t.Fatal("private regular fixture path was not trusted")
	}
	tail := " S" + strings.Repeat(" 0", 18) + " 9395 0 0\n"
	if start, ok := parseOVSStartTime("72 (contains ) chars)"+tail, 72); !ok || start != 9395 {
		t.Fatalf("kernel process start ticks were not parsed: %d / %v", start, ok)
	}
	for _, malformed := range []string{"73 (wrong pid)" + tail, "72 (short) S 1", "72 (zombie)" + strings.Replace(tail, "S", "Z", 1)} {
		if _, ok := parseOVSStartTime(malformed, 72); ok {
			t.Fatal("an invalid process identity was accepted")
		}
	}
}
