//go:build linux

package linux

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"golang.org/x/sys/unix"
)

const (
	handoffEnabled    = "OVS_CI_IPV4_HANDOFF"
	handoffPeer       = "OVS_CI_IPV4_HANDOFF_PEER"
	handoffSource     = "l3-src"
	handoffTarget     = "l3-int"
	handoffBridge     = "l3-br"
	handoffRemote     = "l3-peer"
	handoffIP         = "192.0.2.118"
	handoffPeerIP     = "192.0.2.120"
	handoffProbeCount = 5
)

type handoffL3 struct {
	Addresses []lifecycle.PathAddress
	Routes    []lifecycle.PathRoute
}

type handoffOVSBinding struct {
	Root, Bridge, Port, Interface string
}

func TestNativeLinuxOVSManagementIPv4Handoff(t *testing.T) {
	requireHandoffNamespace(t, "lo")
	// Keep the spawning thread alive for the scoped child death signals.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	// Kernel module initialization affects the VM as a whole. Reuse an
	// already initialized kernel fixture. The test never loads modules.
	if _, err := os.Stat("/sys/module/openvswitch"); err != nil {
		t.Fatal("the disposable VM must already have the kernel OVS datapath")
	}
	schema := os.Getenv("OVS_EXECUTION_SCHEMA")
	info, err := os.Lstat(schema)
	if err != nil || !filepath.IsAbs(schema) || filepath.Base(schema) != "vswitch-3.3.9.ovsschema" ||
		!info.Mode().IsRegular() || info.Size() > 512<<10 {
		t.Fatal("exact bounded 3.3.9 fixture schema required")
	}
	peer := startHandoffPeer(t, ctx)
	dir := t.TempDir()
	rehearsalMust(t, os.Chmod(dir, 0700))
	db, socket := filepath.Join(dir, "fixture.db"), filepath.Join(dir, "db.sock")
	ovsRun := func(binary string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = append(os.Environ(), "OVS_RUNDIR="+dir, "OVS_DBDIR="+dir, "OVS_LOGDIR="+dir)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("private %s failed: %v: %.600s", binary, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	ovsRun("ovsdb-tool", "create", db, schema)
	dbPID := startHandoffDaemon(t, ctx, dir, "ovsdb-server", socket, db, "--remote=punix:"+socket, "--unixctl="+filepath.Join(dir, "db.ctl"))
	vsctl := func(args ...string) string {
		return ovsRun("ovs-vsctl", append([]string{"--timeout=5", "--db=unix:" + socket}, args...)...)
	}
	vsctl("--no-wait", "init")
	switchSocket := filepath.Join(dir, "switch.ctl")
	startHandoffDaemon(t, ctx, dir, "ovs-vswitchd", switchSocket, "unix:"+socket, "--unixctl="+switchSocket)
	vsctl("add-br", handoffBridge, "--", "set", "Bridge", handoffBridge, "datapath_type=system", "fail_mode=standalone",
		"--", "add-port", handoffBridge, handoffTarget, "--", "set", "Interface", handoffTarget, "type=internal",
		`mac="02:51:04:09:00:01"`, "--", "set", "Port", handoffBridge, "external_ids:handoff-sentinel=preserve")
	// Keep routing proofs limited to the fixture's exact IPv4 path.
	for _, name := range []string{handoffBridge, handoffTarget, handoffSource} {
		bringUpHandoffLink(t, ctx, name)
	}
	if _, err := net.InterfaceByName("ovs-system"); err == nil {
		// This namespace was empty before this exact kernel daemon started.
		requireHandoffNamespace(t, "lo", "ovs-system", handoffBridge, handoffTarget, handoffSource)
	} else {
		requireHandoffNamespace(t, "lo", handoffBridge, handoffTarget, handoffSource)
	}
	source, witnessSource := handoffLink(t, handoffSource, lifecycle.PhysicalInterface, 1)
	destination, witnessTarget := handoffLink(t, handoffTarget, lifecycle.OVSInternalInterface, 2)
	witness := func(ctx context.Context, name string, index int32) lifecycle.LinuxManagementInterface {
		if name == source.Name {
			return witnessSource(ctx, name, index)
		}
		return witnessTarget(ctx, name, index)
	}
	observe := func(link lifecycle.KernelInterface) handoffL3 {
		got := ReadManagementPath(ctx, link.Name, link.IfIndex, witness)
		s := got.Snapshot
		if got.Availability != "available" || got.RoutingPolicy != "default-only" || s.State != lifecycle.ProofVerified ||
			s.Link != link || !s.AddressesComplete || !s.RoutesComplete || !s.IPv4Complete || !s.IPv6Complete {
			t.Fatalf("incomplete fixture Linux scope %s: %+v", link.Name, got)
		}
		slices.SortFunc(s.Routes, func(a, b lifecycle.PathRoute) int {
			return a.Destination.Addr().Compare(b.Destination.Addr())
		})
		return handoffL3{s.Addresses, s.Routes}
	}
	ip := func(args ...string) { nativeProbeIP(t, ctx, args...) }
	moveAddress := func(action, name string) { ip("address", action, handoffIP+"/32", "dev", name) }
	moveRoute := func(action, name, metric string) {
		ip("route", action, handoffPeerIP+"/32", "dev", name, "scope", "link", "proto", "static", "metric", metric)
	}
	targetBinding := checkedHandoffOVS(t, vsctl, destination, true)
	portAbsent := func() bool {
		return vsctl("--if-exists", "get", "Port", handoffSource, "_uuid") == "" &&
			vsctl("--if-exists", "get", "Interface", handoffSource, "_uuid") == ""
	}
	targetUnchanged := func() bool {
		return checkedHandoffOVS(t, vsctl, destination, true) == targetBinding &&
			strings.Trim(vsctl("get", "Port", handoffBridge, "external_ids:handoff-sentinel"), `"`) == "preserve"
	}
	routesOnly := func(device string, count int) bool {
		type routeDevice struct {
			Device string `json:"dev"`
		}
		var rows []routeDevice
		wire := ovsRun("ip", "-j", "-4", "route", "show", "table", "all")
		rehearsalMust(t, json.Unmarshal([]byte(wire), &rows))
		return rows != nil && len(rows) == count && !slices.ContainsFunc(rows, func(row routeDevice) bool { return row.Device != device })
	}
	if !portAbsent() || !targetUnchanged() || !routesOnly("", 0) {
		t.Fatal("physical source must be outside OVS with an exact prepared target")
	}
	moveAddress("add", source.Name)
	moveRoute("add", source.Name, "23")
	before, empty := observe(source), observe(destination)
	if len(before.Addresses) != 1 || len(before.Routes) != 2 || len(empty.Addresses)+len(empty.Routes) != 0 ||
		!routesOnly(source.Name, 2) {
		t.Fatalf("unexpected baseline L3: %+v %+v", before, empty)
	}
	address := before.Addresses[0]
	local := netip.MustParsePrefix(handoffIP + "/32")
	remote := netip.MustParsePrefix(handoffPeerIP + "/32")
	if address.Prefix != local || address.Flags != lifecycle.PathAddressPermanent ||
		address.PreferredLifetime != lifecycle.AddressLifetimeForever || address.ValidLifetime != lifecycle.AddressLifetimeForever ||
		address.Label != source.Name || address.Scope != lifecycle.PathScopeGlobal {
		t.Fatal("baseline address outside exact static /32 fixture")
	}
	localRow, staticRow := 0, 0
	for _, row := range before.Routes {
		switch {
		case row.Table == lifecycle.PathTableLocal && row.Kind == lifecycle.PathRouteLocal &&
			row.Protocol == lifecycle.PathRouteKernel && row.Destination == local && row.GeneratedFrom == local:
			localRow++
		case row.Table == lifecycle.PathTableMain && row.Kind == lifecycle.PathRouteUnicast &&
			row.Protocol == lifecycle.PathRouteStatic && row.Destination == remote && row.Scope == lifecycle.PathScopeLink &&
			row.Priority == (lifecycle.PathNumber{Present: true, Value: 23}):
			staticRow++
		}
	}
	if localRow != 1 || staticRow != 1 {
		t.Fatalf("fixture peer route or generated local route differs: %+v", before.Routes)
	}
	moved := handoffL3{slices.Clone(before.Addresses), slices.Clone(before.Routes)}
	moved.Addresses[0].IfIndex, moved.Addresses[0].Label = destination.IfIndex, destination.Name
	for i := range moved.Routes {
		moved.Routes[i].IfIndex = destination.IfIndex
	}
	probe, err := NewManagementPathProbe(peer.endpoint, witness)
	rehearsalMust(t, err)
	reachable := func(link lifecycle.KernelInterface) {
		waitHandoff(t, ctx, func() bool {
			p := probe.Observe(ctx, peer.endpoint, local.Addr(), link)
			return p.State == lifecycle.ProofVerified && p.Reachable && p.Link == link && p.SourceIP == local.Addr()
		})
	}
	reachable(source)

	withdraw := func() {
		if !portAbsent() || !targetUnchanged() || !routesOnly(source.Name, 2) ||
			!reflect.DeepEqual(observe(source), before) || !reflect.DeepEqual(observe(destination), empty) {
			t.Fatal("pre-attach image has changed")
		}
		moveRoute("del", source.Name, "23")
		moveAddress("del", source.Name)
		rehearsalMust(t, CheckOfflineAttachment(ctx, source.Name, int(source.IfIndex)))
		if !reflect.DeepEqual(observe(source), empty) || !targetUnchanged() || !routesOnly("", 0) {
			t.Fatal("source withdrawal did not preserve the scoped target")
		}
	}
	attach := func() handoffOVSBinding {
		withdraw()
		vsctl("add-port", handoffBridge, source.Name)
		binding := checkedHandoffOVS(t, vsctl, source, false)
		if binding.Port == targetBinding.Port || binding.Interface == targetBinding.Interface || !targetUnchanged() {
			t.Fatal("attachment did not bind distinct exact native rows")
		}
		return binding
	}
	restore := func(attached handoffOVSBinding, targetImage handoffL3, applied bool) bool {
		routeDevice := ""
		if applied {
			routeDevice = destination.Name
		}
		if !targetUnchanged() || checkedHandoffOVS(t, vsctl, source, false) != attached ||
			!reflect.DeepEqual(observe(source), empty) || !reflect.DeepEqual(observe(destination), targetImage) ||
			!routesOnly(routeDevice, len(targetImage.Routes)) {
			return false
		}
		if applied {
			moveRoute("del", destination.Name, "23")
			moveAddress("del", destination.Name)
		}
		rehearsalMust(t, CheckOfflineAttachment(ctx, source.Name, int(source.IfIndex)))
		vsctl("del-port", handoffBridge, source.Name)
		if !portAbsent() || !targetUnchanged() {
			t.Fatal("inverse attachment changed an unrelated row")
		}
		moveAddress("add", source.Name)
		moveRoute("add", source.Name, "23")
		return reflect.DeepEqual(observe(source), before) && reflect.DeepEqual(observe(destination), empty) &&
			routesOnly(source.Name, 2)
	}
	attached := attach()
	moveAddress("add", destination.Name)
	moveRoute("add", destination.Name, "23")
	if !reflect.DeepEqual(observe(destination), moved) || !reflect.DeepEqual(observe(source), empty) ||
		!targetUnchanged() || !routesOnly(destination.Name, 2) {
		t.Fatal("cutover did not place the exact L3 image on the reviewed target")
	}
	reachable(destination)
	// Deliberate foreign data exists only in the test-owned namespace.
	// Recovery must leave this route and the OVS graph unchanged.
	moveRoute("add", destination.Name, "24")
	drifted := observe(destination)
	if restore(attached, moved, true) || !reflect.DeepEqual(observe(destination), drifted) || !targetUnchanged() {
		t.Fatal("compensation overwrote foreign route evidence")
	}
	moveRoute("del", destination.Name, "24")
	if !restore(attached, moved, true) {
		t.Fatal("normal compensation did not restore the complete original scope")
	}
	reachable(source)
	// Retain only the exact post-attach observation at the deliberate phase
	// boundary and recover by reading the live graph and Linux images again.
	// This is a fixture stop before target L3, rather than daemon-crash proof.
	interrupted := attach()
	if !restore(interrupted, empty, false) {
		t.Fatal("post-attach compensation did not restore the complete original scope")
	}
	reachable(source)
	crashed := recoverInterruptedHandoffAttachment(t, ctx, dir, dbPID, vsctl, targetBinding, source, destination, before, withdraw)
	if !restore(crashed, empty, false) {
		t.Fatal("interrupted worker recovery did not restore the exact baseline")
	}
	reachable(source)
	peer.verify(t, handoffProbeCount)
	t.Log("private kernel OVS IPv4 /32 cutover, exact restoration, foreign route hold, and post-attach recovery verified")
}

func checkedHandoffOVS(t *testing.T, vsctl func(...string) string, link lifecycle.KernelInterface, internal bool) handoffOVSBinding {
	t.Helper()
	if strings.Trim(vsctl("get", "Bridge", handoffBridge, "datapath_type"), `"`) != "system" ||
		vsctl("iface-to-br", link.Name) != handoffBridge || vsctl("port-to-br", link.Name) != handoffBridge {
		t.Fatal("interface or Port is outside the reviewed kernel OVS Bridge")
	}
	nativeType := strings.Trim(vsctl("get", "Interface", link.Name, "type"), `"`)
	typeOK := internal && nativeType == "internal" || !internal && (nativeType == "" || nativeType == "system")
	ofport, err := strconv.Atoi(strings.Trim(vsctl("get", "Interface", link.Name, "ofport"), "[] "))
	ifindex, indexErr := strconv.Atoi(strings.Trim(vsctl("get", "Interface", link.Name, "ifindex"), "[] "))
	if err != nil || indexErr != nil || ofport <= 0 || ifindex != int(link.IfIndex) ||
		!typeOK ||
		vsctl("get", "Interface", link.Name, "error") != "[]" {
		t.Fatal("OVS did not observe the reviewed healthy native interface and its kernel index")
	}
	binding := handoffOVSBinding{vsctl("get", "Open_vSwitch", ".", "_uuid"), vsctl("get", "Bridge", handoffBridge, "_uuid"),
		vsctl("get", "Port", link.Name, "_uuid"), vsctl("get", "Interface", link.Name, "_uuid")}
	for _, id := range []string{binding.Root, binding.Bridge, binding.Port, binding.Interface} {
		if !apitypes.UUID(id) {
			t.Fatal("native OVS binding missing")
		}
	}
	if strings.Trim(vsctl("get", "Port", link.Name, "interfaces"), "[] ") != binding.Interface {
		t.Fatal("Port does not have exactly the reviewed Interface")
	}
	return binding
}

func requireHandoffNamespace(t *testing.T, names ...string) {
	t.Helper()
	if os.Getenv(handoffEnabled) != "1" {
		t.Skip("requires explicit selection in a disposable GitHub-owned Linux VM")
	}
	if os.Geteuid() != 0 || os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
		t.Fatal("disposable hosted VM credentials required")
	}
	if err := exec.CommandContext(t.Context(), "systemd-detect-virt", "--vm", "--quiet").Run(); err != nil {
		t.Fatal("hosted kernel fixture requires a VM witness")
	}
	self, e1 := os.Stat("/proc/self/ns/net")
	initial, e2 := os.Stat("/proc/1/ns/net")
	if e1 != nil || e2 != nil || os.SameFile(self, initial) {
		t.Fatal("fixture cannot use PID 1's network namespace")
	}
	interfaces, err := net.Interfaces()
	rehearsalMust(t, err)
	if len(interfaces) != len(names) {
		t.Fatal("unexpected network links in the fixture namespace")
	}
	for _, link := range interfaces {
		if !slices.Contains(names, link.Name) {
			t.Fatal("unowned interface in the fixture namespace")
		}
	}
}

func bringUpHandoffLink(t *testing.T, ctx context.Context, name string) {
	t.Helper()
	switch name {
	case handoffBridge, handoffTarget, handoffSource, handoffRemote:
	default:
		t.Fatal("unowned fixture interface")
	}
	rehearsalMust(t, os.WriteFile(filepath.Join("/proc/sys/net/ipv6/conf", name, "disable_ipv6"), []byte("1\n"), 0600))
	nativeProbeIP(t, ctx, "link", "set", "dev", name, "up")
}

func handoffLink(t *testing.T, name string, kind lifecycle.LinuxInterfaceKind, epoch uint64) (lifecycle.KernelInterface, ManagementPathLinkWitness) {
	t.Helper()
	native, err := net.InterfaceByName(name)
	rehearsalMust(t, err)
	link, ok := currentManagementNamespace(name, int32(native.Index))
	if !ok || len(native.HardwareAddr) != 6 {
		t.Fatal("unproven created Linux device")
	}
	mac := native.HardwareAddr.String()
	link.Kind, link.LinkEpoch = kind, epoch
	check := rehearsalProbeWitness(link)
	return link, func(ctx context.Context, name string, index int32) lifecycle.LinuxManagementInterface {
		current, err := net.InterfaceByName(name)
		if err != nil || current.HardwareAddr.String() != mac {
			return lifecycle.LinuxManagementInterface{}
		}
		return check(ctx, name, index)
	}
}

func waitHandoff(t *testing.T, ctx context.Context, check func() bool) {
	t.Helper()
	wait, stop := context.WithTimeout(ctx, 32*time.Second)
	defer stop()
	for wait.Err() == nil {
		if check() {
			return
		}
		select {
		case <-wait.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Fatal("fixture observation deadline elapsed")
}

func startHandoffDaemon(t *testing.T, ctx context.Context, dir, binary, socket string, args ...string) int {
	t.Helper()
	log, err := os.OpenFile(filepath.Join(dir, binary+".log"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	rehearsalMust(t, err)
	t.Cleanup(func() { _ = log.Close() })
	pidfile := "--pidfile=" + filepath.Join(dir, binary+".pid")
	cmd := exec.CommandContext(ctx, binary, append(args, pidfile, "--no-chdir")...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	cmd.Env = append(os.Environ(), "OVS_RUNDIR="+dir, "OVS_DBDIR="+dir, "OVS_LOGDIR="+dir)
	cmd.Stdout, cmd.Stderr = log, log
	rehearsalMust(t, cmd.Start())
	exited := make(chan error, 1)
	go func() {
		exited <- cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})
	dialer := net.Dialer{Timeout: 100 * time.Millisecond}
	waitHandoff(t, ctx, func() bool {
		select {
		case err := <-exited:
			output := make([]byte, 800)
			n, _ := log.ReadAt(output, 0)
			t.Fatalf("private %s exited before readiness: %v: %s", binary, err, output[:n])
		default:
		}
		info, err := os.Lstat(socket)
		if os.IsNotExist(err) {
			return false
		}
		if err != nil || info.Mode()&os.ModeSocket == 0 {
			t.Fatalf("private %s endpoint is not a Unix socket: %v", binary, err)
		}
		conn, err := dialer.DialContext(ctx, "unix", socket)
		if err != nil {
			return false
		}
		defer conn.Close()
		raw, err := conn.(*net.UnixConn).SyscallConn()
		rehearsalMust(t, err)
		var peer *unix.Ucred
		var credentialErr error
		rehearsalMust(t, raw.Control(func(fd uintptr) {
			peer, credentialErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		}))
		sharing, shareErr := os.Stat(fmt.Sprintf("/proc/%d/ns/net", cmd.Process.Pid))
		self, selfErr := os.Stat("/proc/self/ns/net")
		if credentialErr != nil || peer == nil || int(peer.Pid) != cmd.Process.Pid ||
			peer.Uid != uint32(os.Geteuid()) || peer.Gid != uint32(os.Getegid()) ||
			shareErr != nil || selfErr != nil || !os.SameFile(sharing, self) {
			t.Fatal("private OVS daemon socket peer or network namespace differs")
		}
		return true
	})
	return cmd.Process.Pid
}

func startHandoffPeer(t *testing.T, ctx context.Context) *rehearsalPeer {
	t.Helper()
	binary, err := os.Executable()
	rehearsalMust(t, err)
	child := exec.CommandContext(ctx, "unshare", "--net", "--", binary,
		"-test.run=^TestNativeLinuxOVSManagementIPv4HandoffPeer$", "-test.timeout=100s")
	child.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	child.Env = append(os.Environ(), handoffPeer+"=1")
	input, err := child.StdinPipe()
	rehearsalMust(t, err)
	output, err := child.StdoutPipe()
	rehearsalMust(t, err)
	rehearsalMust(t, child.Start())
	t.Cleanup(func() {
		_ = input.Close()
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	})
	report := bufio.NewScanner(output)
	if !report.Scan() || report.Text() != "handoff-peer-ready" {
		t.Fatal("peer must prove fresh namespace before link transfer")
	}
	other, e1 := os.Stat(fmt.Sprintf("/proc/%d/ns/net", child.Process.Pid))
	self, e2 := os.Stat("/proc/self/ns/net")
	initial, e3 := os.Stat("/proc/1/ns/net")
	if e1 != nil || e2 != nil || e3 != nil || os.SameFile(other, self) || os.SameFile(other, initial) {
		t.Fatal("scope of fixture TCP peer differs")
	}
	nativeProbeIP(t, ctx, "link", "add", handoffSource, "type", "veth", "peer", "name", handoffRemote)
	nativeProbeIP(t, ctx, "link", "set", handoffRemote, "netns", strconv.Itoa(child.Process.Pid))
	_, err = fmt.Fprintln(input, "configure")
	rehearsalMust(t, err)
	if !report.Scan() {
		t.Fatal("peer did not publish its private endpoint")
	}
	endpoint, err := netip.ParseAddrPort(report.Text())
	if err != nil || endpoint.Addr() != netip.MustParseAddr(handoffPeerIP) || endpoint.Port() == 0 {
		t.Fatal("peer reported an endpoint outside the fixture")
	}
	return &rehearsalPeer{command: child, input: input, report: report, endpoint: endpoint}
}

func TestNativeLinuxOVSManagementIPv4HandoffPeer(t *testing.T) {
	if os.Getenv(handoffPeer) != "1" {
		t.Skip("disposable TCP peer subprocess")
	}
	requireHandoffNamespace(t, "lo")
	fmt.Println("handoff-peer-ready")
	control := bufio.NewScanner(os.Stdin)
	if !control.Scan() || control.Text() != "configure" {
		t.Fatal("missing owned peer link transfer")
	}
	requireHandoffNamespace(t, "lo", handoffRemote)
	ctx := t.Context()
	bringUpHandoffLink(t, ctx, handoffRemote)
	nativeProbeIP(t, ctx, "address", "add", handoffPeerIP+"/32", "dev", handoffRemote)
	nativeProbeIP(t, ctx, "route", "add", handoffIP+"/32", "dev", handoffRemote, "scope", "link", "proto", "static")
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP(handoffPeerIP)})
	rehearsalMust(t, err)
	defer listener.Close()
	address := listener.Addr().(*net.TCPAddr).AddrPort()
	fmt.Println(netip.AddrPortFrom(address.Addr().Unmap(), address.Port()))
	if !control.Scan() || control.Text() != fmt.Sprintf("verify %d", handoffProbeCount) {
		t.Fatal("peer must verify the exact phase probes")
	}
	for range handoffProbeCount {
		rehearsalMust(t, listener.SetDeadline(time.Now().Add(2*time.Second)))
		connection, err := listener.AcceptTCP()
		rehearsalMust(t, err)
		rehearsalMust(t, connection.SetReadDeadline(time.Now().Add(2*time.Second)))
		remote := connection.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		var payload [1]byte
		n, err := connection.Read(payload[:])
		_ = connection.Close()
		if remote != netip.MustParseAddr(handoffIP) || n != 0 || err != io.EOF {
			t.Fatal("peer witness saw different source or an unexpected payload")
		}
	}
	rehearsalMust(t, listener.SetDeadline(time.Now().Add(150*time.Millisecond)))
	connection, err := listener.AcceptTCP()
	if connection != nil {
		_ = connection.Close()
		t.Fatal("unaccounted forwarding observation")
	}
	if timeout, ok := err.(net.Error); !ok || !timeout.Timeout() {
		t.Fatal("peer did not prove exact observation count")
	}
	fmt.Println("rehearsal-peer-verified")
}
