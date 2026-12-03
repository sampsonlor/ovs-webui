//go:build linux

package runtimehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const ovsDaemonExecutableLimit = 128 << 20

var errOVSPathUntrusted = errors.New("untrusted native OVS path")

type ovsNativePeer struct {
	pid, pidfd int
	boundFD    bool
}

type ovsNativeResult struct {
	role                  string
	daemon                OVSDaemonEvidence
	build                 OVSPackageEvidence
	distribution, release string
}

func (o *OVSLifecycleObserver) observeNative(ctx context.Context) OVSLifecycleEvidence {
	deadline, cancel := context.WithTimeout(ctx, ovsLifecycleBudget)
	defer cancel()

	results := make(chan ovsNativeResult, 3)
	var workers sync.WaitGroup
	for _, target := range []struct {
		role     string
		endpoint OVSDaemonEndpoint
	}{{"database", o.options.Database}, {"switch", o.options.Switch}} {
		workers.Go(func() {
			results <- ovsNativeResult{role: target.role, daemon: observeOVSDaemon(deadline, target.endpoint, 0)}
		})
	}
	if o.options.Manifest != "" {
		workers.Go(func() { results <- readOVSDeclaration(deadline, o.options) })
	}
	go func() {
		workers.Wait()
		<-o.active
		close(results)
	}()

	out := unknownOVSLifecycle("observation-interrupted")
	out.Package.Reason = "reviewed-build-unavailable"
	var declared ovsNativeResult
	accept := func(result ovsNativeResult) {
		switch result.role {
		case "database":
			out.Database = result.daemon
		case "switch":
			out.Switch = result.daemon
		case "manifest":
			declared = result
		}
	}
collect:
	for {
		select {
		case result, ok := <-results:
			if !ok {
				break collect
			}
			accept(result)
		case <-deadline.Done():
			// Include independent checks already completed before the deadline.
			for len(results) > 0 {
				accept(<-results)
			}
			break collect
		}
	}
	if ctx.Err() != nil {
		return unknownOVSLifecycle("observation-interrupted")
	}
	switch declared.build.State {
	case OVSProofVerified:
		at := declared.build.ObservedAt
		for _, daemon := range []OVSDaemonEvidence{out.Database, out.Switch} {
			if !daemon.ObservedAt.IsZero() && daemon.ObservedAt.Before(at) {
				at = daemon.ObservedAt
			}
		}
		out = bindOVSDeclaration(out, declared.build, declared.distribution, declared.release, at)
	case OVSProofUnknown, OVSProofMissing, OVSProofContradicted:
		out.Package = declared.build
	}
	return out
}

func readOVSDeclaration(ctx context.Context, options OVSLifecycleOptions) ovsNativeResult {
	result := ovsNativeResult{role: "manifest", build: OVSPackageEvidence{State: OVSProofUnknown, Reason: "reviewed-build-unavailable"}}
	raw, pin, ok := readTrustedOVSFile(ctx, options.Manifest)
	if !ok {
		return result
	}
	if pin != options.ManifestSHA256 {
		result.build = OVSPackageEvidence{State: OVSProofContradicted, Reason: "reviewed-build-digest-mismatch", ObservedAt: time.Now().UTC()}
		return result
	}
	row, valid := decodeOVSDeclaration(raw)
	if !valid {
		result.build.Reason = "reviewed-build-invalid"
		return result
	}
	// os-release has defined precedence. A present but untrusted /etc entry
	// cannot be replaced with a permissive fallback.
	path := "/etc/os-release"
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		path = "/usr/lib/os-release"
	}
	if raw, _, ok := readTrustedOVSFile(ctx, path); ok {
		result.distribution, result.release = parseOVSOSRelease(raw)
	}
	if ctx.Err() == nil {
		row.State, row.ManifestSHA256, row.ObservedAt = OVSProofVerified, pin, time.Now().UTC()
		result.build = row
	}
	return result
}

func observeOVSDaemon(ctx context.Context, target OVSDaemonEndpoint, executableOwner uint32) OVSDaemonEvidence {
	if ctx.Err() != nil {
		return unknownOVSDaemon("observation-interrupted")
	}
	// Socket UID describes who can replace the endpoint. SO_PEERCRED
	// independently verifies who is actually listening.
	socket, before, err := ovsPathIdentity(target.Socket, target.PeerUID)
	if errors.Is(err, os.ErrNotExist) {
		out := unknownOVSDaemon("daemon-socket-missing")
		out.State, out.ObservedAt = OVSProofMissing, time.Now().UTC()
		return out
	}
	if err != nil || before.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return unknownOVSDaemon("daemon-socket-unproven")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return unknownOVSDaemon("daemon-peer-unavailable")
	}
	defer conn.Close()
	peer, ok := socketOVSPeer(conn, target.PeerUID)
	if !ok {
		return unknownOVSDaemon("daemon-peer-unproven")
	}
	if peer.pidfd >= 0 {
		defer unix.Close(peer.pidfd)
	}
	identity, ok := ovsProcessIdentity(peer)
	if !ok {
		return unknownOVSDaemon("daemon-process-unproven")
	}
	declaredPath, declared, err := ovsPathIdentity(target.Executable, executableOwner)
	if err != nil || !ovsTrustedRegular(declared, executableOwner, ovsDaemonExecutableLimit) || declared.Mode&0111 == 0 {
		return unknownOVSDaemon("daemon-executable-unproven")
	}

	running := "/proc/" + strconv.Itoa(peer.pid) + "/exe"
	// This one kernel-created magic link is intentionally opened. Only a PID
	// established by the trusted socket can select it.
	fd, err := unix.Open(running, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return unknownOVSDaemon("daemon-executable-unproven")
	}
	file := os.NewFile(uintptr(fd), "running-ovs-executable")
	defer file.Close()
	var held unix.Stat_t
	if unix.Fstat(fd, &held) != nil {
		return unknownOVSDaemon("daemon-executable-unproven")
	}
	if !ovsSameFile(declared, held) {
		out := unknownOVSDaemon("daemon-executable-mismatch")
		out.State, out.ObservedAt = OVSProofContradicted, time.Now().UTC()
		return out
	}
	sha, ok := ovsFileDigest(ctx, file, held, ovsDaemonExecutableLimit, nil)
	if !ok {
		return unknownOVSDaemon("daemon-executable-unproven")
	}
	// Kernels without SO_PEERPIDFD still need a fresh socket binding to the
	// observed PID, in addition to the unchanged endpoint and process stat.
	if !peer.boundFD && !sameOVSPeer(ctx, socket, target.PeerUID, peer.pid, identity) {
		return unknownOVSDaemon("daemon-peer-changed")
	}
	var afterRunning unix.Stat_t
	afterDeclaredPath, afterDeclared, declErr := ovsPathIdentity(target.Executable, executableOwner)
	afterSocket, afterSocketStat, socketErr := ovsPathIdentity(target.Socket, target.PeerUID)
	afterIdentity, identityOK := ovsProcessIdentity(peer)
	if declErr != nil || afterDeclaredPath != declaredPath || !ovsSameFile(held, afterDeclared) ||
		unix.Stat(running, &afterRunning) != nil || !ovsSameFile(held, afterRunning) ||
		socketErr != nil || afterSocket != socket || !ovsSameFile(before, afterSocketStat) ||
		!identityOK || identity != afterIdentity || ctx.Err() != nil {
		return unknownOVSDaemon("daemon-observation-changed")
	}
	return OVSDaemonEvidence{
		State: OVSProofVerified, VersionState: OVSProofUnknown, Reason: "running-executable-verified",
		ObservedAt: time.Now().UTC(), ProcessIdentity: identity, ExecutableSHA256: sha,
	}
}

func socketOVSPeer(conn net.Conn, uid uint32) (ovsNativePeer, bool) {
	peer := ovsNativePeer{pidfd: -1}
	native, ok := conn.(*net.UnixConn)
	if !ok {
		return peer, false
	}
	raw, err := native.SyscallConn()
	if err != nil {
		return peer, false
	}
	if err := raw.Control(func(fd uintptr) {
		cred, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err != nil || cred == nil || cred.Pid <= 0 || cred.Uid != uid {
			return
		}
		peer.pid = int(cred.Pid)
		pidfd, err := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_PEERPIDFD)
		if err == nil {
			peer.pidfd, peer.boundFD = pidfd, true
		} else if !errors.Is(err, unix.ENOPROTOOPT) && !errors.Is(err, unix.EINVAL) {
			peer.pid = 0
		}
	}); err != nil || peer.pid <= 0 || peer.boundFD && peer.pidfd < 0 {
		if peer.pidfd >= 0 {
			_ = unix.Close(peer.pidfd)
		}
		return ovsNativePeer{pidfd: -1}, false
	}
	return peer, true
}

func sameOVSPeer(ctx context.Context, socket string, uid uint32, pid int, identity string) bool {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return false
	}
	defer conn.Close()
	peer, ok := socketOVSPeer(conn, uid)
	if !ok {
		return false
	}
	if peer.pidfd >= 0 {
		defer unix.Close(peer.pidfd)
	}
	current, valid := ovsProcessIdentity(peer)
	return valid && peer.pid == pid && current == identity && ctx.Err() == nil
}

func ovsProcessIdentity(peer ovsNativePeer) (string, bool) {
	if peer.pidfd >= 0 {
		poll := []unix.PollFd{{Fd: int32(peer.pidfd), Events: unix.POLLIN}}
		if count, err := unix.Poll(poll, 0); err != nil || count != 0 {
			return "", false
		}
	}
	var filesystem unix.Statfs_t
	if unix.Statfs("/proc", &filesystem) != nil || filesystem.Type != unix.PROC_SUPER_MAGIC {
		return "", false
	}
	// SO_PEERCRED expresses its PID in this process's namespace. Check that
	// the procfs view resolves our own PID in the same numbering domain.
	self, err := os.Readlink("/proc/self")
	if err != nil || self != strconv.Itoa(os.Getpid()) {
		return "", false
	}
	pid := strconv.Itoa(peer.pid)
	path := "/proc/" + pid + "/stat"
	stat, ok := readOVSProc(path, 4096)
	start, valid := parseOVSStartTime(string(stat), peer.pid)
	boot, bootOK := readOVSProc("/proc/sys/kernel/random/boot_id", 128)
	if !ok || !valid || !bootOK {
		return "", false
	}
	identity := ovsBootProcessIdentity(strings.TrimSpace(string(boot)), pid, strconv.FormatUint(start, 10))
	return identity, identity != ""
}

func parseOVSStartTime(stat string, pid int) (uint64, bool) {
	prefix := strconv.Itoa(pid) + " ("
	end := strings.LastIndexByte(stat, ')')
	if !strings.HasPrefix(stat, prefix) || end < len(prefix) || end+2 >= len(stat) || stat[end+1] != ' ' {
		return 0, false
	}
	fields := strings.Fields(stat[end+2:])
	if len(fields) <= 19 || len(fields[0]) != 1 || !strings.Contains("RSDTtWPKI", fields[0]) {
		return 0, false
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	return ticks, err == nil && ticks > 0
}

func readOVSProc(path string, limit int64) ([]byte, bool) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	return raw, err == nil && int64(len(raw)) <= limit
}

// Walk symlinks component-by-component so even a path alias whose final
// target is trusted cannot transit an untrusted writable directory.
func ovsPathIdentity(path string, owner uint32) (string, unix.Stat_t, error) {
	var stat unix.Stat_t
	resolved := "/"
	pending := strings.TrimPrefix(path, "/")
	links := 0
	for pending != "" {
		part, rest, _ := strings.Cut(pending, "/")
		pending = rest
		switch part {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, part)
		if err := unix.Lstat(next, &stat); err != nil {
			return "", stat, err
		}
		if stat.Uid != 0 && stat.Uid != owner {
			return "", stat, errOVSPathUntrusted
		}
		kind := stat.Mode & unix.S_IFMT
		if kind == unix.S_IFLNK {
			target, err := os.Readlink(next)
			links++
			if err != nil || links > 40 || len(resolved)+len(target)+len(pending) > 4095 {
				return "", stat, errOVSPathUntrusted
			}
			if strings.HasPrefix(target, "/") {
				resolved = "/"
			}
			pending = target + "/" + pending
			continue
		}
		if pending != "" && (kind != unix.S_IFDIR || stat.Mode&0022 != 0 && (stat.Uid != 0 || stat.Mode&unix.S_ISVTX == 0)) {
			return "", stat, errOVSPathUntrusted
		}
		resolved = next
	}
	return resolved, stat, nil
}

func ovsTrustedRegular(file unix.Stat_t, owner uint32, max int64) bool {
	return file.Uid == owner && file.Mode&unix.S_IFMT == unix.S_IFREG && file.Mode&0022 == 0 &&
		file.Size > 0 && file.Size <= max
}

func ovsSameFile(a, b unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Size == b.Size && a.Mode == b.Mode &&
		a.Uid == b.Uid && a.Gid == b.Gid && a.Mtim == b.Mtim && a.Ctim == b.Ctim
}

// ReadApprovedOVSLifecycleReview reads only a bounded root-owned regular file
// from a trusted local path and requires the deployment's independent SHA-256.
func ReadApprovedOVSLifecycleReview(ctx context.Context, path, pin string) ([]byte, bool) {
	if !validOVSLinuxPath(path, 4095) || !ovsDigest(pin) {
		return nil, false
	}
	raw, observed, ok := readTrustedOVSFile(ctx, path)
	if !ok || observed != pin {
		return nil, false
	}
	return raw, true
}

// ReadApprovedHostFile reads an independently pinned, bounded root-owned file
// from its exact local path. It rejects symbolic and hard linked input.
func ReadApprovedHostFile(ctx context.Context, path, pin string, limit int64) ([]byte, bool) {
	if !validOVSLinuxPath(path, 4095) || !ovsDigest(pin) || limit <= 0 || limit > 1<<20 {
		return nil, false
	}
	raw, observed, ok := readBoundedOVSFile(ctx, path, limit, true)
	if !ok || observed != pin {
		return nil, false
	}
	return raw, true
}

// ReadNobleDpkgStatus samples a settled package status without invoking dpkg.
// A pending update can override the base status file after interruption, so
// withhold the snapshot unless the update directory stays empty and stable.
func ReadNobleDpkgStatus(ctx context.Context) ([]byte, string, bool) {
	return readNobleDpkgStatus(ctx, "/var/lib/dpkg", 0)
}

func readNobleDpkgStatus(ctx context.Context, directory string, owner uint32) ([]byte, string, bool) {
	if ctx.Err() != nil {
		return nil, "", false
	}
	updates := filepath.Join(directory, "updates")
	before, ok := emptyDpkgUpdates(updates, owner)
	if !ok {
		return nil, "", false
	}
	raw, digest, ok := readBoundedOVSFileOwned(ctx, filepath.Join(directory, "status"), 8<<20, true, owner)
	if !ok {
		return nil, "", false
	}
	after, ok := emptyDpkgUpdates(updates, owner)
	if !ok || !ovsSameFile(before, after) || ctx.Err() != nil {
		return nil, "", false
	}
	return raw, digest, true
}

func emptyDpkgUpdates(path string, owner uint32) (unix.Stat_t, bool) {
	resolved, before, err := ovsPathIdentity(path, owner)
	if err != nil || resolved != path || before.Uid != owner || before.Mode&unix.S_IFMT != unix.S_IFDIR || before.Mode&0022 != 0 {
		return unix.Stat_t{}, false
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return unix.Stat_t{}, false
	}
	file := os.NewFile(uintptr(fd), "dpkg-updates")
	defer file.Close()

	var held unix.Stat_t
	if unix.Fstat(fd, &held) != nil || !ovsSameFile(before, held) {
		return unix.Stat_t{}, false
	}
	entries, err := file.ReadDir(1)
	if len(entries) != 0 || err != io.EOF {
		return unix.Stat_t{}, false
	}
	afterPath, after, err := ovsPathIdentity(path, owner)
	return after, err == nil && afterPath == path && ovsSameFile(held, after)
}

func readTrustedOVSFile(ctx context.Context, path string) ([]byte, string, bool) {
	return readBoundedOVSFile(ctx, path, ovsDeclarationLimit, false)
}

func readBoundedOVSFile(ctx context.Context, path string, limit int64, exactPath bool) ([]byte, string, bool) {
	return readBoundedOVSFileOwned(ctx, path, limit, exactPath, 0)
}

func readBoundedOVSFileOwned(ctx context.Context, path string, limit int64, exactPath bool, owner uint32) ([]byte, string, bool) {
	if ctx.Err() != nil {
		return nil, "", false
	}
	resolved, before, err := ovsPathIdentity(path, owner)
	if err != nil || !ovsTrustedRegular(before, owner, limit) || exactPath && (resolved != path || before.Nlink != 1) {
		return nil, "", false
	}
	fd, err := unix.Open(resolved, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", false
	}
	file := os.NewFile(uintptr(fd), "ovs-build-source")
	defer file.Close()
	var held unix.Stat_t
	if unix.Fstat(fd, &held) != nil || !ovsSameFile(before, held) || exactPath && held.Nlink != 1 {
		return nil, "", false
	}
	raw := make([]byte, 0, before.Size)
	sha, ok := ovsFileDigest(ctx, file, before, limit, &raw)
	afterResolved, after, err := ovsPathIdentity(path, owner)
	if !ok || err != nil || afterResolved != resolved || !ovsSameFile(before, after) || exactPath && after.Nlink != 1 {
		return nil, "", false
	}
	return raw, sha, true
}

func ovsFileDigest(ctx context.Context, file *os.File, before unix.Stat_t, max int64, raw *[]byte) (string, bool) {
	hash := sha256.New()
	var buf [64 << 10]byte
	var size int64
	for {
		if ctx.Err() != nil {
			return "", false
		}
		n, err := file.Read(buf[:])
		size += int64(n)
		if size > max {
			return "", false
		}
		_, _ = hash.Write(buf[:n])
		if raw != nil {
			*raw = append(*raw, buf[:n]...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", false
		}
	}
	var after unix.Stat_t
	if size != before.Size || unix.Fstat(int(file.Fd()), &after) != nil || !ovsSameFile(before, after) || ctx.Err() != nil {
		return "", false
	}
	return hex.EncodeToString(hash.Sum(nil)), true
}
