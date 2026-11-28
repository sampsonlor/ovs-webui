//go:build linux

package ovsdb

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"golang.org/x/sys/unix"
)

var sourceUnproven = errors.New("SPANNING_TREE_SOURCE_UNPROVEN")
var sourceProcessFDsUnproven = errors.New("SPANNING_TREE_SOURCE_PROCESS_FDS_UNPROVEN")
var sourceProcessFDVanished = errors.New("SPANNING_TREE_SOURCE_PROCESS_FD_VANISHED")

type sourceDiagFailure string

func (e sourceDiagFailure) Error() string { return string(e) }
func (e sourceDiagFailure) Unwrap() error { return sourceUnproven }

var sourceDiagInterrupted = sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_INTERRUPTED")

// ReadBoundSpanningTreeRuntime is a private, read-only source prerequisite.
// It checks a pinned control incarnation, a root-owned executable and an actual
// established Unix connection to the configured DB peer, both before and after
// the one runtime request. It does NOT bind a Bridge UUID to the name-based
// runtime reply, qualify exclusive IDL ownership or produce Applied evidence.
// Graph/Bridge qualification and dispatch reservations remain separate gates.
func ReadBoundSpanningTreeRuntime(ctx context.Context, control SpanningTreeControl, database Options, expected inventory.Evidence, executable, protocol, bridge string, authorize func(context.Context) error) (SpanningTreeRuntimeSample, error) {
	ctx, release := treeSourceContext(ctx)
	defer release()
	if authorize == nil {
		return SpanningTreeRuntimeSample{}, sourceUnproven
	}
	if err := authorize(ctx); err != nil {
		return SpanningTreeRuntimeSample{}, err
	}
	if validateOptions(database) != nil || control.ExpectedDaemon == "" || !filepath.IsAbs(executable) || strings.ContainsAny(executable, "\x00\r\n") {
		return SpanningTreeRuntimeSample{}, sourceUnproven
	}
	var original string
	check := func(ctx context.Context, conn net.Conn) error {
		if err := authorize(ctx); err != nil {
			return err
		}
		identity, err := spanningTreeSource(ctx, conn, control.PeerUID, database, expected, executable)
		if err != nil {
			return err
		}
		if original != "" && identity != original {
			return sourceUnproven
		}
		original = identity
		return nil
	}
	sample, err := readSpanningTreeRuntime(ctx, control, protocol, bridge, check)
	if err != nil {
		return SpanningTreeRuntimeSample{}, err
	}
	if err = authorize(ctx); err != nil {
		return SpanningTreeRuntimeSample{}, err
	}
	return sample, nil
}

func spanningTreeSource(ctx context.Context, control net.Conn, uid uint32, database Options, expected inventory.Evidence, executable string) (string, error) {
	if expected.Endpoint != filepath.Clean(database.Socket) || expected.Database != "Open_vSwitch" || expected.Schema == "" || !apitypes.UUID(expected.Root) || !apitypes.UUID(expected.Boot) || time.Since(expected.ObservedAt) < 0 || time.Since(expected.ObservedAt) > inventory.FreshFor {
		return "", errors.New("SPANNING_TREE_SOURCE_EVIDENCE_UNPROVEN")
	}
	daemon, pid, err := peer(control, uid)
	if err != nil {
		return "", errors.New("SPANNING_TREE_SOURCE_CONTROL_UNPROVEN")
	}
	var trusted unix.Stat_t
	var actual unix.Stat_t
	if unix.Stat(executable, &trusted) != nil || trusted.Uid != 0 || trusted.Mode&unix.S_IFMT != unix.S_IFREG || trusted.Mode&0022 != 0 || trusted.Mode&0111 == 0 || unix.Stat(fmt.Sprintf("/proc/%d/exe", pid), &actual) != nil || trusted.Dev != actual.Dev || trusted.Ino != actual.Ino {
		return "", errors.New("SPANNING_TREE_SOURCE_EXECUTABLE_UNPROVEN")
	}
	db, err := (&net.Dialer{}).DialContext(ctx, "unix", database.Socket)
	if err != nil {
		return "", errors.New("SPANNING_TREE_SOURCE_DATABASE_UNAVAILABLE")
	}
	if err = retainTreeSourceConnection(ctx, db); err != nil {
		return "", err
	}
	closeOnCancel := context.AfterFunc(ctx, func() { _ = db.Close() })
	defer closeOnCancel()
	dbPeer, dbPID, err := peer(db, database.PeerUID)
	boot, bootErr := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || bootErr != nil || strings.TrimSpace(string(boot)) != expected.Boot || dbPeer != expected.Peer || dbPID == pid {
		return "", errors.New("SPANNING_TREE_SOURCE_DATABASE_PEER_UNPROVEN")
	}
	r := bufio.NewReader(db)
	schema, err := call(db, r, 1, "get_schema", []any{"Open_vSwitch"})
	if err != nil {
		return "", errors.New("SPANNING_TREE_SOURCE_SCHEMA_UNPROVEN")
	}
	d, err := discover(schema)
	if err != nil || d.public.Digest != expected.Schema {
		return "", errors.New("SPANNING_TREE_SOURCE_SCHEMA_UNPROVEN")
	}
	// Fixed read-only select verifies the single current root, independently of
	// configured paths or process arguments. No mutation/lock/reconnect RPC.
	if spanningTreeRoot(db, r, expected.Root) != nil {
		return "", errors.New("SPANNING_TREE_SOURCE_ROOT_UNPROVEN")
	}
	w := witness(database.DatabaseFile, dbPID, expected.File)
	// This gate requires a real open file handle. The broader inventory's argv
	// fallback is intentionally insufficient for this source qualification.
	if !w.Available || !w.ServerHasFile || w.ServerBinding != "observed-file-handle" || !expected.File.Available || !w.PriorMatches || w.Device != expected.File.Device || w.Inode != expected.File.Inode {
		return "", errors.New("SPANNING_TREE_SOURCE_FILE_UNPROVEN")
	}
	a, b, err := sourceSocketOwners(ctx, pid, dbPID, processSocketInodes)
	if err != nil {
		return "", err
	}
	links, err := unixSocketPeers(ctx)
	if err != nil {
		var diagnosis sourceDiagFailure
		if errors.As(err, &diagnosis) {
			return "", err
		}
		return "", errors.New("SPANNING_TREE_SOURCE_DIAG_UNPROVEN")
	}
	connection, err := sourceSocketConnection(a, b, links)
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", errors.New("SPANNING_TREE_SOURCE_CONNECTION_UNPROVEN")
	}
	// Recheck process incarnations after proc/diag collection. Socket replacement
	// or a daemon/DB restart cannot inherit the sampled connection identity.
	current, _, err := peer(control, uid)
	dbCurrent, _, dbErr := peer(db, database.PeerUID)
	if err != nil || dbErr != nil || current != daemon || dbCurrent != dbPeer {
		return "", sourceUnproven
	}
	return fmt.Sprintf("%s/%s/%d:%d/%d:%d/%s", daemon, dbPeer, trusted.Dev, trusted.Ino, w.Device, w.Inode, connection), nil
}

// Only a reciprocal nonzero pair owned by the two sampled processes can
// establish source authority. An unresolved/closed peer never participates.
func sourceSocketConnection(a, b map[uint32]bool, links map[uint32]uint32) (string, error) {
	var connection string
	for inode := range a {
		other := links[inode]
		if other != 0 && b[other] && links[other] == inode {
			if connection != "" {
				return "", sourceUnproven
			}
			connection = fmt.Sprintf("%d:%d", inode, other)
		}
	}
	if connection == "" {
		return "", errors.New("SPANNING_TREE_SOURCE_CONNECTION_UNPROVEN")
	}
	return connection, nil
}

// A single purpose-built read transaction. The discovery request/call helper
// intentionally continues to deny transact, lock, steal and every write method.
// No caller supplies operations, predicates, columns or a method name here.
func spanningTreeRoot(conn net.Conn, r *bufio.Reader, expected string) error {
	if !apitypes.UUID(expected) {
		return sourceUnproven
	}
	params := []any{"Open_vSwitch", map[string]any{"op": "select", "table": "Open_vSwitch", "where": []any{}, "columns": []string{"_uuid"}}}
	if send(conn, map[string]any{"method": "transact", "params": params, "id": 2}) != nil {
		return sourceUnproven
	}
	if conn.SetReadDeadline(time.Now().Add(2*time.Second)) != nil {
		return sourceUnproven
	}
	for count := 0; count < 32; count++ {
		m, err := readMessage(r)
		if err != nil {
			return sourceUnproven
		}
		if m.Method == "echo" {
			if replyEcho(conn, m) != nil {
				return sourceUnproven
			}
			continue
		}
		if m.Method != "" || string(m.ID) != "2" || len(m.Error) > 0 && string(m.Error) != "null" {
			return sourceUnproven
		}
		var roots []struct {
			Rows []struct {
				UUID []string `json:"_uuid"`
			} `json:"rows"`
		}
		d := json.NewDecoder(bytes.NewReader(m.Result))
		d.DisallowUnknownFields()
		if d.Decode(&roots) != nil || len(roots) != 1 || len(roots[0].Rows) != 1 || len(roots[0].Rows[0].UUID) != 2 || roots[0].Rows[0].UUID[0] != "uuid" || roots[0].Rows[0].UUID[1] != expected {
			return sourceUnproven
		}
		return nil
	}
	return sourceUnproven
}

// An interrupted FD enumeration contributes no evidence. If a listed entry
// disappeared, a source attempt may discard both owner sets and sample them
// once more. SOCK_DIAG runs only after both new enumerations complete.
func sourceSocketOwners(ctx context.Context, switchPID, dbPID int, scan func(context.Context, int) (map[uint32]bool, error)) (map[uint32]bool, map[uint32]bool, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		switchFDs, err := scan(ctx, switchPID)
		if canceled := ctx.Err(); canceled != nil {
			return nil, nil, canceled
		}
		if err == nil {
			var dbFDs map[uint32]bool
			dbFDs, err = scan(ctx, dbPID)
			if canceled := ctx.Err(); canceled != nil {
				return nil, nil, canceled
			}
			if err == nil {
				return switchFDs, dbFDs, nil
			}
		}
		if !errors.Is(err, sourceProcessFDVanished) || !claimTreeSourceFDResample(ctx) {
			return nil, nil, err
		}
	}
}

func processSocketInodes(ctx context.Context, pid int) (map[uint32]bool, error) {
	base := fmt.Sprintf("/proc/%d/fd", pid)
	directory, err := os.Open(base)
	if err != nil {
		return nil, sourceProcessFDsUnproven
	}
	defer directory.Close()
	entries, err := directory.ReadDir(1025)
	if err != nil || len(entries) > 1024 {
		return nil, sourceProcessFDsUnproven
	}
	return listedProcessSocketInodes(ctx, entries, func(name string) (string, error) {
		return os.Readlink(filepath.Join(base, name))
	})
}

func listedProcessSocketInodes(ctx context.Context, entries []os.DirEntry, readLink func(string) (string, error)) (map[uint32]bool, error) {
	out := map[uint32]bool{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		target, err := readLink(entry.Name())
		if errors.Is(err, unix.ENOENT) {
			return nil, sourceProcessFDVanished
		}
		if err != nil {
			return nil, sourceProcessFDsUnproven
		}
		if !strings.HasPrefix(target, "socket:[") || !strings.HasSuffix(target, "]") {
			continue
		}
		id, err := strconv.ParseUint(target[8:len(target)-1], 10, 32)
		if err != nil || id == 0 {
			return nil, sourceUnproven
		}
		out[uint32(id)] = true
	}
	return out, nil
}

// Linux SOCK_DIAG supplies actual connected peer inodes. Paths, argv and equal
// process UIDs do not supply this relation. Fail closed when proc/diag access is
// restricted; no capability escalation or weaker fallback is attempted.
func unixSocketPeers(ctx context.Context) (map[uint32]uint32, error) {
	if ctx.Err() != nil {
		return nil, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_CONTEXT_EXPIRED")
	}
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_SOCK_DIAG)
	if err != nil {
		return nil, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_SOCKET")
	}
	defer unix.Close(fd)
	if unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}) != nil || unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Usec: 100000}) != nil {
		return nil, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_INITIALIZATION")
	}
	order := binary.NativeEndian
	request := make([]byte, 40) // nlmsghdr + unix_diag_req
	order.PutUint32(request, 40)
	order.PutUint16(request[4:], 20) // SOCK_DIAG_BY_FAMILY
	order.PutUint16(request[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	order.PutUint32(request[8:], 1)
	request[16] = unix.AF_UNIX
	order.PutUint32(request[20:], 1<<1) // established only
	order.PutUint32(request[28:], 4)    // UDIAG_SHOW_PEER
	order.PutUint64(request[32:], ^uint64(0))
	if unix.Sendto(fd, request, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}) != nil {
		return nil, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_SEND")
	}
	out := map[uint32]uint32{}
	buffer := make([]byte, 64<<10)
	deadline := time.Now().Add(time.Second)
	for total := 0; total < 1<<20 && len(out) <= 4096 && ctx.Err() == nil && time.Now().Before(deadline); {
		n, _, flags, from, err := unix.Recvmsg(fd, buffer, nil, 0)
		if err == unix.EAGAIN || err == unix.EINTR {
			continue
		}
		sender, ok := from.(*unix.SockaddrNetlink)
		if err != nil || !ok || sender.Pid != 0 || flags&unix.MSG_TRUNC != 0 || n == 0 {
			code := "SPANNING_TREE_SOURCE_DIAG_RECEIVE"
			if ctx.Err() != nil {
				code = "SPANNING_TREE_SOURCE_DIAG_CONTEXT_EXPIRED"
			} else if !ok || sender.Pid != 0 {
				code = "SPANNING_TREE_SOURCE_DIAG_SENDER"
			} else if flags&unix.MSG_TRUNC != 0 {
				code = "SPANNING_TREE_SOURCE_DIAG_TRUNCATED"
			} else if n == 0 {
				code = "SPANNING_TREE_SOURCE_DIAG_EMPTY"
			}
			return nil, sourceDiagFailure(code)
		}
		total += n
		done, err := parseUnixPeers(buffer[:n], out)
		if err != nil {
			return nil, err
		}
		if done {
			if ctx.Err() != nil || len(out) > 4096 {
				if ctx.Err() != nil {
					return nil, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_CONTEXT_EXPIRED")
				}
				return nil, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_BUDGET")
			}
			return out, nil
		}
	}
	if ctx.Err() != nil {
		return nil, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_CONTEXT_EXPIRED")
	}
	if !time.Now().Before(deadline) {
		return nil, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_DEADLINE")
	}
	return nil, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_BUDGET")
}

func parseUnixPeers(data []byte, out map[uint32]uint32) (bool, error) {
	order := binary.NativeEndian
	for len(data) > 0 {
		if len(data) < 16 {
			return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_HEADER")
		}
		n := int(order.Uint32(data))
		if n < 16 || n > len(data) || (n+3)&^3 > len(data) || order.Uint32(data[8:]) != 1 {
			return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_HEADER")
		}
		if order.Uint16(data[6:])&unix.NLM_F_DUMP_INTR != 0 {
			return false, sourceDiagInterrupted
		}
		kind := order.Uint16(data[4:])
		body := data[16:n]
		data = data[(n+3)&^3:]
		if kind == unix.NLMSG_ERROR {
			return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_KERNEL")
		}
		if kind == unix.NLMSG_DONE {
			if len(data) != 0 || len(body) != 4 || order.Uint32(body) != 0 {
				return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_DONE")
			}
			return true, nil
		}
		if kind != 20 || len(body) < 16 || body[0] != unix.AF_UNIX || body[1] != unix.SOCK_STREAM || body[2] != 1 {
			// Established non-stream Unix sockets cannot attest this JSON-RPC link.
			if kind == 20 && len(body) >= 16 && body[0] == unix.AF_UNIX && body[2] == 1 {
				continue
			}
			return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_SOCKET_STATE")
		}
		inode := order.Uint32(body[4:])
		if inode == 0 {
			return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_INODE")
		}
		peer := uint32(0)
		peerSeen := false
		for attrs := body[16:]; len(attrs) > 0; {
			if len(attrs) < 4 {
				return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_ATTRIBUTE")
			}
			size := int(order.Uint16(attrs))
			if size < 4 || size > len(attrs) || (size+3)&^3 > len(attrs) {
				return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_ATTRIBUTE")
			}
			if order.Uint16(attrs[2:]) == 2 { // UNIX_DIAG_PEER
				if size != 8 || peerSeen {
					return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_PEER_ATTRIBUTE")
				}
				peerSeen = true
				// Linux sk_diag_dump_peer() can report sock_i_ino(peer)==0
				// after the peer's file detaches. Preserve that valid kernel
				// state as unavailable; source matching still requires !=0.
				peer = order.Uint32(attrs[4:])
			}
			attrs = attrs[(size+3)&^3:]
		}
		if _, duplicate := out[inode]; duplicate {
			return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_DUPLICATE_INODE")
		}
		out[inode] = peer
		if len(out) > 4096 {
			return false, sourceDiagFailure("SPANNING_TREE_SOURCE_DIAG_BUDGET")
		}
	}
	return false, nil
}
