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
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

const (
	nativeL3PeerChild = "OVS_NATIVE_L3_REHEARSAL_PEER"
	nativeL3PeerIP    = "192.0.2.120"
	nativeL3SourceEnd = "ovs-rehearsep0"
	nativeL3TargetEnd = "ovs-rehearsep1"
)

type rehearsalPeer struct {
	command  *exec.Cmd
	input    io.WriteCloser
	report   *bufio.Scanner
	endpoint netip.AddrPort
}

func startRehearsalPeer(t *testing.T, ctx context.Context) *rehearsalPeer {
	t.Helper()
	binary, err := os.Executable()
	rehearsalMust(t, err)
	command := exec.CommandContext(ctx, "unshare", "--net", "--", binary,
		"-test.run=^TestNativeLinuxManagementPathRehearsalPeer$", "-test.timeout=17s")
	command.Env = append(os.Environ(), nativeL3PeerChild+"=1")
	input, err := command.StdinPipe()
	rehearsalMust(t, err)
	output, err := command.StdoutPipe()
	rehearsalMust(t, err)
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	rehearsalMust(t, command.Start())
	t.Cleanup(func() {
		_ = input.Close()
		if command.ProcessState == nil {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
		if t.Failed() && diagnostics.Len() > 0 {
			t.Log(diagnostics.String())
		}
	})
	report := bufio.NewScanner(output)
	if !report.Scan() || report.Text() != "rehearsal-peer-ready" {
		t.Fatal("owned TCP peer did not enter its fresh network namespace")
	}
	// Hold this namespace until the parent removes its veth ends, even
	// when the peer has already completed its socket verification.
	namespace, err := os.Open(fmt.Sprintf("/proc/%d/ns/net", command.Process.Pid))
	rehearsalMust(t, err)
	t.Cleanup(func() { _ = namespace.Close() })
	peer, err := namespace.Stat()
	rehearsalMust(t, err)
	self, err := os.Stat("/proc/self/ns/net")
	rehearsalMust(t, err)
	host, err := os.Stat("/proc/1/ns/net")
	rehearsalMust(t, err)
	if os.SameFile(peer, self) || os.SameFile(peer, host) {
		t.Fatal("TCP peer cannot share the rehearsal or host namespace")
	}
	for _, pair := range [][2]string{{nativeL3Source, nativeL3SourceEnd}, {nativeL3Target, nativeL3TargetEnd}} {
		side, other := pair[0], pair[1]
		nativeProbeIP(t, ctx, "link", "add", side, "type", "veth", "peer", "name", other)
		t.Cleanup(func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			nativeProbeIP(t, cleanup, "link", "del", side)
		})
		nativeProbeIP(t, ctx, "link", "set", other, "netns", strconv.Itoa(command.Process.Pid))
		bringUpRehearsalLink(t, ctx, side)
	}
	// Keep an untouched IPv4 address so withdrawing the reviewed address
	// does not disable IPv4 on the device or flush its fixed peer route.
	nativeProbeIP(t, ctx, "address", "add", nativeL3Anchor, "dev", nativeL3Source)
	nativeProbeIP(t, ctx, "route", "add", nativeL3PeerIP+"/32", "dev", nativeL3Source, "scope", "link", "proto", "static")
	_, err = fmt.Fprintln(input, "configure")
	rehearsalMust(t, err)
	if !report.Scan() {
		t.Fatal("owned TCP peer did not report a listening endpoint")
	}
	endpoint, err := netip.ParseAddrPort(report.Text())
	if err != nil || endpoint.Addr() != netip.MustParseAddr(nativeL3PeerIP) || endpoint.Port() == 0 {
		t.Fatal("TCP peer reported an endpoint outside the synthetic path")
	}
	return &rehearsalPeer{command: command, input: input, report: report, endpoint: endpoint}
}

func (p *rehearsalPeer) verify(t *testing.T, want int) {
	t.Helper()
	_, err := fmt.Fprintln(p.input, "verify", want)
	rehearsalMust(t, err)
	rehearsalMust(t, p.input.Close())
	verified := false
	for p.report.Scan() {
		verified = verified || p.report.Text() == "rehearsal-peer-verified"
		t.Log(p.report.Text())
	}
	rehearsalMust(t, p.report.Err())
	rehearsalMust(t, p.command.Wait())
	if !verified {
		t.Fatal("owned TCP peer could not verify exact-source, empty handshakes")
	}
}

func bringUpRehearsalLink(t *testing.T, ctx context.Context, name string) {
	t.Helper()
	switch name {
	case nativeL3Source, nativeL3Target, nativeL3SourceEnd, nativeL3TargetEnd:
	default:
		t.Fatalf("unexpected private rehearsal link %q", name)
	}
	rehearsalMust(t, ctx.Err())
	link, err := net.InterfaceByName(name)
	rehearsalMust(t, err)
	if link.Flags&net.FlagUp != 0 {
		t.Fatalf("private rehearsal link %s is already up", name)
	}
	// This IPv4 fixture owns four veths inside its verified namespaces.
	// addrgenmode none still permits the kernel's IPv6 multicast route.
	knob := filepath.Join("/proc/sys/net/ipv6/conf", name, "disable_ipv6")
	setting, err := os.OpenFile(knob, os.O_WRONLY, 0)
	rehearsalMust(t, err)
	_, writeErr := setting.WriteString("1\n")
	closeErr := setting.Close()
	rehearsalMust(t, writeErr)
	rehearsalMust(t, closeErr)
	value, err := os.ReadFile(knob)
	rehearsalMust(t, err)
	if strings.TrimSpace(string(value)) != "1" {
		t.Fatalf("IPv6 is still enabled on private rehearsal link %s", name)
	}
	nativeProbeIP(t, ctx, "link", "set", "dev", name, "up")
}

func rehearsalProbeWitness(link lifecycle.KernelInterface) ManagementPathLinkWitness {
	return func(ctx context.Context, name string, index int32) lifecycle.LinuxManagementInterface {
		if ctx.Err() != nil || name != link.Name || index != link.IfIndex {
			return lifecycle.LinuxManagementInterface{}
		}
		native, err := net.InterfaceByName(name)
		scope, known := currentManagementNamespace(name, index)
		if err != nil || native.Index != int(index) || !known ||
			scope.NamespaceInode != link.NamespaceInode || scope.BootID != link.BootID {
			return lifecycle.LinuxManagementInterface{}
		}
		return lifecycle.LinuxManagementInterface{
			Link: link, Proof: lifecycle.Proof{State: lifecycle.ProofVerified, ObservedAt: time.Now().UTC()},
		}
	}
}

func requireRehearsalTCP(t *testing.T, ctx context.Context, probe *ManagementPathProbe, endpoint netip.AddrPort,
	source netip.Addr, link lifecycle.KernelInterface, reachable bool) {
	t.Helper()
	got := probe.Observe(ctx, endpoint, source, link)
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
	if !reachable {
		if got != unknownManagementProbe() {
			t.Fatalf("unavailable exact path gave a TCP observation: %+v", got)
		}
		return
	}
	if got.State != lifecycle.ProofVerified || !got.Reachable || got.ObservedAt.IsZero() ||
		got.SourceIP != source || got.Endpoint != endpoint || got.Link != link {
		t.Fatalf("TCP observation failed to bind the exact synthetic path: %+v", got)
	}
}

func TestNativeLinuxManagementPathRehearsalPeer(t *testing.T) {
	if os.Getenv(nativeL3PeerChild) != "1" {
		t.Skip("owned management-path TCP peer subprocess")
	}
	requireL3RehearsalNamespace(t, false)
	fmt.Println("rehearsal-peer-ready")
	control := bufio.NewScanner(os.Stdin)
	if !control.Scan() || control.Text() != "configure" {
		t.Fatal("missing owned peer links")
	}
	links, err := net.Interfaces()
	rehearsalMust(t, err)
	if len(links) != 3 {
		t.Fatal("TCP peer requires exactly its veth pair and loopback")
	}
	for _, link := range links {
		if link.Name != "lo" && link.Name != nativeL3SourceEnd && link.Name != nativeL3TargetEnd {
			t.Fatal("TCP peer namespace contains an unrelated interface")
		}
	}
	ctx := t.Context()
	bringUpRehearsalLink(t, ctx, nativeL3SourceEnd)
	bringUpRehearsalLink(t, ctx, nativeL3TargetEnd)
	nativeProbeIP(t, ctx, "address", "add", nativeL3PeerIP+"/32", "dev", nativeL3SourceEnd)
	for _, address := range []string{nativeL3Address, nativeL3Anchor} {
		nativeProbeIP(t, ctx, "route", "add", address, "dev", nativeL3SourceEnd, "scope", "link", "proto", "static")
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP(nativeL3PeerIP)})
	rehearsalMust(t, err)
	defer listener.Close()
	listening := listener.Addr().(*net.TCPAddr).AddrPort()
	endpoint := netip.AddrPortFrom(listening.Addr().Unmap(), listening.Port())
	fmt.Println(endpoint)
	if !control.Scan() || control.Text() != "verify 1" && control.Text() != "verify 2" {
		t.Fatal("TCP peer did not receive a bounded verification request")
	}
	want := 1
	if control.Text() == "verify 2" {
		want = 2
	}
	for range want {
		rehearsalMust(t, listener.SetDeadline(time.Now().Add(2*time.Second)))
		connection, err := listener.AcceptTCP()
		rehearsalMust(t, err)
		rehearsalMust(t, connection.SetReadDeadline(time.Now().Add(2*time.Second)))
		remote := connection.RemoteAddr().(*net.TCPAddr).AddrPort()
		local := connection.LocalAddr().(*net.TCPAddr).AddrPort()
		var payload [1]byte
		n, err := connection.Read(payload[:])
		_ = connection.Close()
		if remote.Addr().Unmap() != netip.MustParsePrefix(nativeL3Address).Addr() ||
			local.Addr().Unmap() != endpoint.Addr() || local.Port() != endpoint.Port() || n != 0 || err != io.EOF {
			t.Fatal("TCP peer received an unexpected source, destination or application payload")
		}
	}
	rehearsalMust(t, listener.SetDeadline(time.Now().Add(150*time.Millisecond)))
	connection, err := listener.AcceptTCP()
	if connection != nil {
		_ = connection.Close()
		t.Fatal("unavailable phase sent a fallback or extra TCP connection")
	}
	if timeout, ok := err.(net.Error); !ok || !timeout.Timeout() {
		t.Fatalf("could not rule out another test connection: %v", err)
	}
	fmt.Println("rehearsal-peer-verified")
}
