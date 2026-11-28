//go:build linux

package linux

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

const nativeProbeEnabled = "OVS_LIFECYCLE_TCP_NATIVE_TEST"
const nativeProbePeer = "OVS_LIFECYCLE_TCP_TEST_PEER"
const nativeProbeSource = "192.0.2.18"
const nativeProbeTarget = "192.0.2.19"
const nativeProbeLeft = "ovs-probe0"
const nativeProbeRight = "ovs-probe1"

func TestNativeLinuxManagementPathProbe(t *testing.T) {
	requireNativeProbeNamespace(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, "unshare", "--net", "--", binary, "-test.run=^TestNativeLinuxManagementPathProbePeer$", "-test.timeout=14s")
	child.Env = append(os.Environ(), nativeProbePeer+"=1")
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errors bytes.Buffer
	child.Stderr = &errors
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if child.ProcessState == nil {
			stop := child.Process.Kill()
			_ = child.Wait()
			if stop == nil && !t.Failed() {
				t.Error("owned probe peer required forced cleanup")
			}
		}
		if t.Failed() && errors.Len() != 0 {
			t.Log(errors.String())
		}
	}()
	lines := bufio.NewScanner(output)
	if !lines.Scan() || lines.Text() != "probe-peer-namespace-ready" {
		t.Fatal("owned probe peer did not enter its disposable namespace")
	}
	childNS, err := os.Stat(fmt.Sprintf("/proc/%d/ns/net", child.Process.Pid))
	parentNS, parentErr := os.Stat("/proc/self/ns/net")
	hostNS, hostErr := os.Stat("/proc/1/ns/net")
	if err != nil || parentErr != nil || hostErr != nil || os.SameFile(childNS, parentNS) || os.SameFile(childNS, hostNS) {
		t.Fatal("peer network namespace is not isolated")
	}
	// All fixture changes are inside the two disposable namespaces.
	nativeProbeIP(t, ctx, "link", "add", nativeProbeLeft, "type", "veth", "peer", "name", nativeProbeRight)
	nativeProbeIP(t, ctx, "link", "set", nativeProbeRight, "netns", strconv.Itoa(child.Process.Pid))
	nativeProbeIP(t, ctx, "address", "add", nativeProbeSource+"/24", "dev", nativeProbeLeft)
	nativeProbeIP(t, ctx, "link", "set", nativeProbeLeft, "up")
	if _, err := fmt.Fprintln(input, "probe-peer-configure"); err != nil {
		t.Fatal(err)
	}
	_ = input.Close()
	if !lines.Scan() {
		t.Fatal("owned probe peer did not publish its socket endpoints")
	}
	ends := strings.Fields(lines.Text())
	if len(ends) != 2 {
		t.Fatalf("invalid owned endpoint report: %q", lines.Text())
	}
	target, err := netip.ParseAddrPort(ends[0])
	decoy, decoyErr := netip.ParseAddrPort(ends[1])
	source := netip.MustParseAddr(nativeProbeSource)
	targetIP := netip.MustParseAddr(nativeProbeTarget)
	if err != nil || decoyErr != nil || target.Addr() != targetIP || decoy.Addr() != targetIP || decoy == target {
		t.Fatal("peer endpoints are outside the exact synthetic test scope")
	}
	linked, err := net.InterfaceByName(nativeProbeLeft)
	if err != nil {
		t.Fatal(err)
	}
	link, ok := currentManagementNamespace(linked.Name, int32(linked.Index))
	if !ok {
		t.Fatal("owned link did not yield its kernel namespace and boot")
	}
	// This fixture supplies incarnation proof explicitly. The production
	// network monitor and ownership proof remain separate lifecycle gates.
	link.Kind, link.LinkEpoch = lifecycle.PhysicalInterface, 23
	var calls atomic.Int32
	var changeEpoch atomic.Bool
	witness := func(context.Context, string, int32) lifecycle.LinuxManagementInterface {
		observed := link
		if call := calls.Add(1); changeEpoch.Load() && call%2 == 0 {
			observed.LinkEpoch++
		}
		return lifecycle.LinuxManagementInterface{
			Proof: lifecycle.Proof{State: lifecycle.ProofVerified, ObservedAt: time.Now().UTC()}, Link: observed,
		}
	}
	probe, err := NewManagementPathProbe(target, witness)
	if err != nil {
		t.Fatal(err)
	}
	wrongIndex := link
	wrongIndex.IfIndex++
	wrongNamespace := link
	wrongNamespace.NamespaceInode++
	wrongEpoch := link
	wrongEpoch.LinkEpoch++
	for _, request := range []struct {
		target netip.AddrPort
		source netip.Addr
		link   lifecycle.KernelInterface
	}{
		{decoy, source, link}, {target, source, wrongIndex}, {target, source, wrongEpoch},
		{target, source, wrongNamespace}, {target, netip.MustParseAddr("192.0.2.22"), link},
	} {
		if got := probe.Observe(ctx, request.target, request.source, request.link); got != unknownManagementProbe() {
			t.Fatalf("wrong endpoint or binding returned TCP proof: %+v", got)
		}
	}
	calls.Store(0)
	changeEpoch.Store(true)
	if got := probe.Observe(ctx, target, source, link); got != unknownManagementProbe() || calls.Load() != 2 {
		t.Fatalf("incarnation change after the handshake retained proof: %+v (witness calls %d)", got, calls.Load())
	}
	changeEpoch.Store(false)
	got := probe.Observe(ctx, target, source, link)
	if got.State != lifecycle.ProofVerified || got.ObservedAt.IsZero() || !got.Reachable ||
		got.Endpoint != target || got.SourceIP != source || got.Link != link || calls.Load() != 4 {
		t.Fatalf("exact TCP path did not qualify: %+v (witness calls %d)", got, calls.Load())
	}
	accepted := false
	for lines.Scan() {
		accepted = accepted || lines.Text() == "probe-peer-exact-source-no-payload"
		t.Log(lines.Text())
	}
	if err := child.Wait(); err != nil || !accepted {
		t.Fatalf("peer failed to verify exact source, connection counts or empty payload: %v", err)
	}
}

func TestNativeLinuxManagementPathProbePeer(t *testing.T) {
	if os.Getenv(nativeProbePeer) != "1" {
		t.Skip("disposable management-path peer subprocess")
	}
	requireNativeProbeNamespace(t)
	fmt.Println("probe-peer-namespace-ready")
	input := bufio.NewScanner(os.Stdin)
	if !input.Scan() || input.Text() != "probe-peer-configure" {
		t.Fatal("missing owned link transfer")
	}
	nativeProbeIP(t, t.Context(), "address", "add", nativeProbeTarget+"/24", "dev", nativeProbeRight)
	nativeProbeIP(t, t.Context(), "link", "set", nativeProbeRight, "up")
	endpoint := nativeProbeListener(t)
	defer endpoint.Close()
	decoy := nativeProbeListener(t)
	defer decoy.Close()
	fmt.Printf("%s %s\n", endpoint.Addr(), decoy.Addr())
	for range 2 {
		_ = endpoint.SetDeadline(time.Now().Add(8 * time.Second))
		conn, err := endpoint.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		remote := conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		var payload [1]byte
		n, err := conn.Read(payload[:])
		_ = conn.Close()
		if remote != netip.MustParseAddr(nativeProbeSource) || n != 0 || err != io.EOF {
			t.Fatalf("connection did not come from the exact source with zero payload: %s, %d bytes, %v", remote, n, err)
		}
	}
	for _, listener := range []*net.TCPListener{endpoint, decoy} {
		_ = listener.SetDeadline(time.Now().Add(150 * time.Millisecond))
		conn, err := listener.AcceptTCP()
		if conn != nil {
			_ = conn.Close()
			t.Fatal("probe opened a fallback or extra TCP connection")
		}
		if timeout, ok := err.(net.Error); !ok || !timeout.Timeout() {
			t.Fatalf("could not rule out an extra probe connection: %v", err)
		}
	}
	fmt.Println("probe-peer-exact-source-no-payload")
}

func nativeProbeListener(t *testing.T) *net.TCPListener {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP(nativeProbeTarget)})
	if err != nil {
		t.Fatal(err)
	}
	return listener
}

func nativeProbeIP(t *testing.T, ctx context.Context, args ...string) {
	t.Helper()
	command := exec.CommandContext(ctx, "ip", args...)
	if data, err := command.CombinedOutput(); err != nil {
		t.Fatalf("isolated veth fixture setup failed: %v: %s", err, data)
	}
}

func requireNativeProbeNamespace(t *testing.T) {
	t.Helper()
	if os.Getenv(nativeProbeEnabled) != "1" {
		t.Skip("requires an explicitly enabled isolated Linux network namespace")
	}
	self, selfErr := os.Stat("/proc/self/ns/net")
	host, hostErr := os.Stat("/proc/1/ns/net")
	if os.Geteuid() != 0 || selfErr != nil || hostErr != nil || os.SameFile(self, host) {
		t.Fatal("root in a network namespace separate from PID 1 is required")
	}
}
