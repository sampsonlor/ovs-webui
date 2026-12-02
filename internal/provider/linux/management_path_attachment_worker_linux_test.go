//go:build linux

package linux

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"golang.org/x/sys/unix"
)

const handoffAttachmentJournal = "OVS_CI_IPV4_ATTACHMENT_JOURNAL"
const handoffAttachmentMarker = "handoff-crash-proof"

type handoffPendingAttachment struct {
	Source, Destination lifecycle.KernelInterface
	InitialSource       handoffL3
	Target, Expected    handoffOVSBinding
	BridgeLocalPort     string
	Marker              string
	DatabasePID         int
}

func handoffUUID(id string) []string { return []string{"uuid", id} }

func handoffAttachmentWire(plan handoffPendingAttachment) ([]byte, error) {
	match := func(id string) []any { return []any{[]any{"_uuid", "==", handoffUUID(id)}} }
	wait := func(table string, where []any, columns []string, rows []any) map[string]any {
		return map[string]any{"op": "wait", "table": table, "where": where, "columns": columns,
			"until": "==", "timeout": 0, "rows": rows}
	}
	insert := func(table, id string, row map[string]any) map[string]any {
		return map[string]any{"op": "insert", "table": table, "uuid": id, "row": row}
	}
	absent := func(table, key string, value any) map[string]any {
		return wait(table, []any{[]any{key, "==", value}}, []string{"_uuid"}, []any{})
	}
	ports := []any{"set", []any{handoffUUID(plan.BridgeLocalPort), handoffUUID(plan.Target.Port)}}
	marker := []any{"map", []any{[]string{handoffAttachmentMarker, plan.Marker}}}
	expect := plan.Expected
	return json.Marshal([]any{
		"Open_vSwitch",
		wait("Open_vSwitch", append(match(expect.Root), []any{"bridges", "includes", []any{"set", []any{handoffUUID(expect.Bridge)}}}),
			[]string{"_uuid"}, []any{map[string]any{"_uuid": handoffUUID(expect.Root)}}),
		wait("Bridge", match(expect.Bridge), []string{"name", "ports"}, []any{map[string]any{"name": handoffBridge, "ports": ports}}),
		wait("Port", match(plan.Target.Port), []string{"name", "interfaces"},
			[]any{map[string]any{"name": handoffTarget, "interfaces": handoffUUID(plan.Target.Interface)}}),
		wait("Interface", match(plan.Target.Interface), []string{"name", "type", "ifindex"},
			[]any{map[string]any{"name": handoffTarget, "type": "internal", "ifindex": plan.Destination.IfIndex}}),
		absent("Interface", "_uuid", handoffUUID(expect.Interface)),
		absent("Interface", "name", handoffSource),
		absent("Port", "_uuid", handoffUUID(expect.Port)),
		absent("Port", "name", handoffSource),
		insert("Interface", expect.Interface, map[string]any{"name": handoffSource, "external_ids": marker}),
		insert("Port", expect.Port, map[string]any{"name": handoffSource, "interfaces": handoffUUID(expect.Interface), "external_ids": marker}),
		map[string]any{"op": "mutate", "table": "Bridge", "where": match(expect.Bridge),
			"mutations": []any{[]any{"ports", "insert", []any{"set", []any{handoffUUID(expect.Port)}}}}},
		map[string]any{"op": "mutate", "table": "Open_vSwitch", "where": match(expect.Root),
			"mutations": []any{[]any{"next_cfg", "+=", 1}}},
		map[string]any{"op": "commit", "durable": true},
	})
}

func recordHandoffAttachment(t *testing.T, dir string, plan handoffPendingAttachment) (string, []byte) {
	t.Helper()
	raw, err := json.Marshal(plan)
	rehearsalMust(t, err)
	name := filepath.Join(dir, "pending-attachment.json")
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	rehearsalMust(t, err)
	defer file.Close()
	n, err := file.Write(raw)
	rehearsalMust(t, err)
	if n != len(raw) {
		t.Fatal("pending attachment record was truncated")
	}
	rehearsalMust(t, file.Sync())
	rehearsalMust(t, file.Close())
	directory, err := os.Open(dir)
	rehearsalMust(t, err)
	defer directory.Close()
	rehearsalMust(t, directory.Sync())
	return name, raw
}

func readHandoffAttachment(t *testing.T, name string) (handoffPendingAttachment, []byte) {
	t.Helper()
	dir := filepath.Dir(name)
	if !filepath.IsAbs(dir) || filepath.Clean(name) != name || filepath.Base(name) != "pending-attachment.json" {
		t.Fatal("attachment record is outside the test directory")
	}
	canonical, err := filepath.EvalSymlinks(dir)
	rehearsalMust(t, err)
	info, err := os.Lstat(dir)
	rehearsalMust(t, err)
	if canonical != dir || !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != 0 {
		t.Fatal("the attachment record directory is no longer privately owned")
	}
	file, err := os.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	rehearsalMust(t, err)
	defer file.Close()
	info, err = file.Stat()
	rehearsalMust(t, err)
	meta := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || meta.Uid != 0 || meta.Nlink != 1 || info.Size() > 16<<10 {
		t.Fatal("the pending attachment evidence is not a sealed fixture file")
	}
	raw, err := io.ReadAll(io.LimitReader(file, (16<<10)+1))
	rehearsalMust(t, err)
	var plan handoffPendingAttachment
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	rehearsalMust(t, decoder.Decode(&plan))
	if len(raw) > 16<<10 || decoder.Decode(new(any)) != io.EOF ||
		plan.Source.Name != handoffSource || plan.Destination.Name != handoffTarget ||
		plan.Target.Root != plan.Expected.Root || plan.Target.Bridge != plan.Expected.Bridge ||
		!apitypes.ManagementID(plan.Marker) || plan.DatabasePID <= 1 {
		t.Fatal("the attachment record no longer describes the exact fixture")
	}
	used := map[string]bool{}
	for _, id := range []string{plan.Target.Root, plan.Target.Bridge, plan.Target.Port, plan.Target.Interface,
		plan.Expected.Port, plan.Expected.Interface, plan.BridgeLocalPort, plan.Marker} {
		if !apitypes.UUID(id) || used[id] {
			t.Fatal("invalid or duplicate native identity in attachment record")
		}
		used[id] = true
	}
	return plan, raw
}

func handoffFixtureLinks() []string {
	names := []string{"lo", handoffBridge, handoffTarget, handoffSource}
	if _, err := os.Stat("/sys/class/net/ovs-system"); err == nil {
		names = append(names, "ovs-system")
	}
	return names
}

func TestNativeLinuxOVSManagementIPv4AttachmentWorker(t *testing.T) {
	journal := os.Getenv(handoffAttachmentJournal)
	if journal == "" {
		t.Skip("private attachment subprocess")
	}
	requireHandoffNamespace(t, handoffFixtureLinks()...)
	plan, _ := readHandoffAttachment(t, journal)
	source, _ := handoffLink(t, handoffSource, lifecycle.PhysicalInterface, plan.Source.LinkEpoch)
	target, _ := handoffLink(t, handoffTarget, lifecycle.OVSInternalInterface, plan.Destination.LinkEpoch)
	if source != plan.Source || target != plan.Destination {
		t.Fatal("kernel identity changed after the attachment was armed")
	}
	rehearsalMust(t, CheckOfflineAttachment(t.Context(), source.Name, int(source.IfIndex)))
	dir := filepath.Dir(journal)
	socket := filepath.Join(dir, "db.sock")
	info, err := os.Lstat(socket)
	rehearsalMust(t, err)
	if info.Mode()&os.ModeSocket == 0 || info.Sys().(*syscall.Stat_t).Uid != 0 {
		t.Fatal("the exact private OVSDB runtime socket is unavailable")
	}
	dispatchHandoffAttachment(t, socket, plan)
	// The test parent proves the independent post-image and terminates this
	// worker before it can return an acknowledgment or update the journal.
	_, _ = io.Copy(io.Discard, os.Stdin)
	t.Fatal("attachment worker returned without the planned interruption")
}

func dispatchHandoffAttachment(t *testing.T, socket string, plan handoffPendingAttachment) {
	t.Helper()
	dialer := net.Dialer{Timeout: 2 * time.Second}
	connection, err := dialer.DialContext(t.Context(), "unix", socket)
	rehearsalMust(t, err)
	defer connection.Close()
	raw, err := connection.(*net.UnixConn).SyscallConn()
	rehearsalMust(t, err)
	var peer *unix.Ucred
	var credentialErr error
	rehearsalMust(t, raw.Control(func(fd uintptr) {
		peer, credentialErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}))
	other, peerErr := os.Stat("/proc/" + strconv.Itoa(plan.DatabasePID) + "/ns/net")
	self, selfErr := os.Stat("/proc/self/ns/net")
	if credentialErr != nil || peer == nil || peer.Uid != 0 || int(peer.Pid) != plan.DatabasePID ||
		peerErr != nil || selfErr != nil || !os.SameFile(other, self) {
		t.Fatal("attachment worker could not prove the original isolated OVSDB peer")
	}

	wire, err := handoffAttachmentWire(plan)
	rehearsalMust(t, err)
	rehearsalMust(t, connection.SetDeadline(time.Now().Add(5*time.Second)))
	rehearsalMust(t, json.NewEncoder(connection).Encode(map[string]any{"method": "transact", "params": json.RawMessage(wire), "id": 1}))
	var reply struct {
		ID     int
		Error  json.RawMessage
		Result []map[string]json.RawMessage
	}
	rehearsalMust(t, json.NewDecoder(io.LimitReader(connection, 32<<10)).Decode(&reply))
	if reply.ID != 1 || string(reply.Error) != "null" || len(reply.Result) != 13 {
		t.Fatal("the private OVSDB transaction did not return the expected response")
	}
	for _, result := range reply.Result {
		if result == nil || result["error"] != nil {
			t.Fatal("the reviewed private OVSDB attachment was rejected")
		}
	}
}

func recoverInterruptedHandoffAttachment(t *testing.T, ctx context.Context, dir string, dbPID int, vsctl func(...string) string,
	target handoffOVSBinding, source, destination lifecycle.KernelInterface, baseline handoffL3, withdraw func()) handoffOVSBinding {
	t.Helper()
	plan := handoffPendingAttachment{
		Source: source, Destination: destination, InitialSource: baseline, Target: target,
		Expected:        handoffOVSBinding{Root: target.Root, Bridge: target.Bridge, Port: repository.NewID(), Interface: repository.NewID()},
		BridgeLocalPort: vsctl("get", "Port", handoffBridge, "_uuid"),
		Marker:          repository.NewID(),
		DatabasePID:     dbPID,
	}
	journal, before := recordHandoffAttachment(t, dir, plan)
	withdraw()

	binary, err := os.Executable()
	rehearsalMust(t, err)
	worker := exec.CommandContext(ctx, binary, "-test.run=^TestNativeLinuxOVSManagementIPv4AttachmentWorker$", "-test.timeout=25s")
	worker.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	worker.Env = append(os.Environ(), handoffAttachmentJournal+"="+journal)
	input, err := worker.StdinPipe()
	rehearsalMust(t, err)
	defer input.Close()
	var log bytes.Buffer
	worker.Stdout, worker.Stderr = &log, &log
	rehearsalMust(t, worker.Start())
	done := make(chan error, 1)
	go func() { done <- worker.Wait(); close(done) }()
	defer func() {
		_ = worker.Process.Kill()
		<-done
	}()
	waitHandoff(t, ctx, func() bool {
		select {
		case err := <-done:
			t.Fatalf("attachment worker exited before the interruption: %v: %.400s", err, log.Bytes())
		default:
		}
		if vsctl("--if-exists", "get", "Interface", source.Name, "_uuid") != plan.Expected.Interface {
			return false
		}
		ofport, err := strconv.Atoi(strings.Trim(vsctl("get", "Interface", source.Name, "ofport"), "[] "))
		if err != nil || ofport <= 0 {
			return false
		}
		counters := strings.Fields(vsctl("get", "Open_vSwitch", ".", "next_cfg", "cur_cfg"))
		return len(counters) == 2 && counters[0] == counters[1]
	})
	rehearsalMust(t, worker.Process.Kill())
	exit, ok := (<-done).(*exec.ExitError)
	if !ok || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatal("attachment worker did not terminate before returning a result")
	}

	reviewed, retained := readHandoffAttachment(t, journal)
	if !bytes.Equal(retained, before) {
		t.Fatal("the interrupted worker changed the durable request")
	}
	actual := checkedHandoffOVS(t, vsctl, source, false)
	if actual != reviewed.Expected {
		t.Fatal("the recovery observer did not prove the reserved identities")
	}
	for _, table := range []string{"Interface", "Port"} {
		if strings.Trim(vsctl("get", table, source.Name, "external_ids:"+handoffAttachmentMarker), `"`) != reviewed.Marker {
			t.Fatal("the live attachment does not carry the exact reviewed request marker")
		}
	}
	t.Log("durable pre-dispatch record and exact native post-image survived the interrupted attachment worker")
	return actual
}
