//go:build linux

package linux

import (
	"context"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"golang.org/x/sys/unix"
)

func TestManagementProbeRequiresOneExactEndpointAndSourceScope(t *testing.T) {
	target := netip.MustParseAddrPort("192.0.2.19:8443")
	source := netip.MustParseAddr("192.0.2.18")
	var calls atomic.Int32
	witness := func(context.Context, string, int32) lifecycle.LinuxManagementInterface {
		calls.Add(1)
		return lifecycle.LinuxManagementInterface{}
	}
	for _, invalid := range []netip.AddrPort{
		{}, netip.MustParseAddrPort("192.0.2.19:0"), netip.MustParseAddrPort("127.0.0.1:8443"),
		netip.MustParseAddrPort("[::ffff:192.0.2.19]:8443"), netip.MustParseAddrPort("[fe80::1%eth0]:8443"),
	} {
		if probe, err := NewManagementPathProbe(invalid, witness); probe != nil || err != ErrManagementProbeConfig {
			t.Fatalf("nonqualifying endpoint %s entered local configuration", invalid)
		}
	}
	if probe, err := NewManagementPathProbe(target, nil); probe != nil || err != ErrManagementProbeConfig {
		t.Fatal("missing persistent incarnation authority qualified")
	}
	probe, err := NewManagementPathProbe(target, witness)
	if err != nil {
		t.Fatal(err)
	}
	link := lifecycle.KernelInterface{
		Name: "eth0", IfIndex: 7, NamespaceInode: 9, LinkEpoch: 41,
		BootID: "00000000-0000-4000-8000-000000000019", Kind: lifecycle.PhysicalInterface,
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	withoutEpoch := link
	withoutEpoch.LinkEpoch = 0
	for _, tt := range []struct {
		context context.Context
		target  netip.AddrPort
		source  netip.Addr
		link    lifecycle.KernelInterface
	}{
		{context.Background(), netip.MustParseAddrPort("192.0.2.19:8444"), source, link},
		{context.Background(), target, netip.MustParseAddr("2001:db8::1"), link},
		{context.Background(), target, target.Addr(), link},
		{context.Background(), target, source, withoutEpoch},
		{cancelled, target, source, link},
	} {
		if got := probe.Observe(tt.context, tt.target, tt.source, tt.link); got != unknownManagementProbe() {
			t.Fatalf("unproven request returned socket evidence: %+v", got)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid input invoked the incarnation provider")
	}
	probe.active <- struct{}{}
	if got := probe.Observe(context.Background(), target, source, link); got != unknownManagementProbe() {
		t.Fatal("overlapping probes were admitted")
	}
	<-probe.active
}

func TestManagementProbeNumericSocketsRetainExactFamilyAndPort(t *testing.T) {
	for _, endpoint := range []netip.AddrPort{
		netip.MustParseAddrPort("192.0.2.19:8443"), netip.MustParseAddrPort("[2001:db8::19]:8443"),
	} {
		if got := managementProbeAddrPort(managementProbeSockaddr(endpoint)); got != endpoint {
			t.Fatalf("numeric socket lost endpoint: want %s, got %s", endpoint, got)
		}
	}
	bad := &unix.SockaddrInet6{Addr: [16]byte{0xfe, 0x80}, Port: 8443, ZoneId: 7}
	if got := managementProbeAddrPort(bad); got.IsValid() {
		t.Fatal("a scoped v6 address entered exact global socket proof")
	}
}
