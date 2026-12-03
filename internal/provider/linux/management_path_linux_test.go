//go:build linux

package linux

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"golang.org/x/sys/unix"
)

func TestManagementPathLinuxAddressProjection(t *testing.T) {
	for _, input := range []struct {
		family byte
		prefix netip.Prefix
	}{
		{unix.AF_INET, netip.MustParsePrefix("192.0.2.8/24")},
		{unix.AF_INET6, netip.MustParsePrefix("2001:db8::8/64")},
	} {
		attrs := [][]byte{
			genericAttribute(unix.IFA_ADDRESS, input.prefix.Addr().AsSlice()),
			genericAttribute(unix.IFA_LOCAL, input.prefix.Addr().AsSlice()),
			genericAttribute(unix.IFA_FLAGS, managementPathWord(0x280)),
			genericAttribute(unix.IFA_RT_PRIORITY, managementPathWord(0)),
		}
		cache := make([]byte, 16)
		binary.NativeEndian.PutUint32(cache, lifecycle.AddressLifetimeForever)
		binary.NativeEndian.PutUint32(cache[4:], lifecycle.AddressLifetimeForever)
		attrs = append(attrs, genericAttribute(unix.IFA_CACHEINFO, cache))
		wire := managementPathAddressWire(input.family, byte(input.prefix.Bits()), 7, attrs...)
		row, applies, known, err := decodeManagementPathAddress(wire, input.family, 7)
		if err != nil || !applies || !known || row.Prefix != input.prefix || row.LocalStatic || !row.AttributesComplete ||
			row.Flags != lifecycle.PathAddressPermanent|lifecycle.PathAddressNoPrefixRoute ||
			row.PrefixRouteMetric != (lifecycle.PathNumber{Present: true}) || row.Scope != lifecycle.PathScopeGlobal {
			t.Fatalf("permanent address lost typed evidence or gained unsupported ownership: %+v, %v", row, err)
		}
		if _, applies, _, err := decodeManagementPathAddress(wire, input.family, 8); applies || err != nil {
			t.Fatal("unrelated address entered the requested scope")
		}
		for _, extra := range [][]byte{
			genericAttribute(managementIFAProtocol, []byte{2}),
			genericAttribute(unix.IFA_ANYCAST, input.prefix.Addr().AsSlice()),
		} {
			if _, applies, known, err := decodeManagementPathAddress(append(bytes.Clone(wire), extra...), input.family, 7); err != nil || !applies || known {
				t.Fatal("unprojected address did not reduce collection completeness")
			}
		}
		duplicate := append(bytes.Clone(wire), genericAttribute(unix.IFA_FLAGS, managementPathWord(0x80))...)
		if _, _, known, err := decodeManagementPathAddress(duplicate, input.family, 7); err == nil || known {
			t.Fatal("duplicate flag attribute received positive evidence")
		}
	}
}

func TestManagementPathLinuxRouteProjection(t *testing.T) {
	for _, input := range []struct {
		family byte
		gw     netip.Addr
		def    netip.Prefix
	}{
		{unix.AF_INET, netip.MustParseAddr("192.0.2.1"), netip.MustParsePrefix("0.0.0.0/0")},
		{unix.AF_INET6, netip.MustParseAddr("2001:db8::1"), netip.MustParsePrefix("::/0")},
	} {
		metrics := append(genericAttribute(unix.RTAX_MTU, managementPathWord(1400)), genericAttribute(unix.RTAX_ADVMSS, managementPathWord(1300))...)
		wire := managementPathRouteWire(input.family, 0, unix.RTPROT_STATIC, unix.RT_SCOPE_UNIVERSE,
			genericAttribute(unix.RTA_OIF, managementPathWord(8)),
			genericAttribute(unix.RTA_GATEWAY, input.gw.AsSlice()),
			genericAttribute(unix.RTA_PRIORITY, managementPathWord(0)),
			genericAttribute(unix.RTA_METRICS|unix.NLA_F_NESTED, metrics),
		)
		row, applies, known, err := decodeManagementPathRoute(wire, input.family, 8)
		if err != nil || !applies || !known || !row.AttributesComplete || row.Destination != input.def ||
			row.Gateway != input.gw || row.Protocol != lifecycle.PathRouteStatic || row.NextHops != 1 ||
			row.MTU != (lifecycle.PathNumber{Present: true, Value: 1400}) ||
			row.MSS != (lifecycle.PathNumber{Present: true, Value: 1300}) || row.Priority != (lifecycle.PathNumber{Present: true}) {
			t.Fatalf("static default route lost association or optional attributes: %+v, %v", row, err)
		}
		if _, applies, _, err := decodeManagementPathRoute(wire, input.family, 9); applies || err != nil {
			t.Fatal("route for different output interface entered scope")
		}
		for _, extra := range [][]byte{
			genericAttribute(managementRTANexthopID, managementPathWord(3)),
			genericAttribute(unix.RTA_MULTIPATH, []byte{8, 0, 0, 0, 8, 0, 0, 0}),
		} {
			if _, applies, known, err := decodeManagementPathRoute(append(bytes.Clone(wire), extra...), input.family, 8); err != nil || !applies || known {
				t.Fatal("indirect route received single-next-hop proof")
			}
			if _, applies, known, err := decodeManagementPathRoute(append(bytes.Clone(wire), extra...), input.family, 9); err != nil || !applies || known {
				t.Fatal("foreign direct output hid a possible member of indirect routing")
			}
		}
	}
	kernel := managementPathRouteWire(unix.AF_INET, 0, unix.RTPROT_KERNEL, unix.RT_SCOPE_LINK, genericAttribute(unix.RTA_OIF, managementPathWord(8)))
	if _, applies, known, err := decodeManagementPathRoute(kernel, unix.AF_INET, 8); err != nil || !applies || known {
		t.Fatal("an unassociated kernel route was promoted to static")
	}
	indirect := managementPathRouteWire(unix.AF_INET6, 0, unix.RTPROT_STATIC, unix.RT_SCOPE_UNIVERSE,
		genericAttribute(managementRTANexthopID, managementPathWord(3)))
	if _, applies, known, err := decodeManagementPathRoute(indirect, unix.AF_INET6, 8); err != nil || !applies || known {
		t.Fatal("a next-hop object hid its possible use of the observed interface")
	}
}

func TestManagementPathLinuxEpochIsIndependent(t *testing.T) {
	now := time.Now().UTC()
	scope := lifecycle.KernelInterface{
		Name: "test0", IfIndex: 7, NamespaceInode: 71, BootID: "00000000-0000-4000-8000-000000000023",
	}
	witness := lifecycle.LinuxManagementInterface{Link: scope, Proof: lifecycle.Proof{State: lifecycle.ProofVerified, ObservedAt: now}}
	if currentManagementEpoch(now, scope, witness) {
		t.Fatal("name/index and a matching namespace fabricated an epoch")
	}
	witness.Link.LinkEpoch, witness.Link.Kind = 25, lifecycle.PhysicalInterface
	if !currentManagementEpoch(now, scope, witness) {
		t.Fatal("a valid supplied epoch could not be correlated")
	}
	for _, mismatch := range []func(*lifecycle.LinuxManagementInterface){
		func(row *lifecycle.LinuxManagementInterface) { row.Link.NamespaceInode++ },
		func(row *lifecycle.LinuxManagementInterface) { row.Link.BootID = "unproved" },
		func(row *lifecycle.LinuxManagementInterface) { row.Link.IfIndex++ },
		func(row *lifecycle.LinuxManagementInterface) {
			row.ObservedAt = now.Add(-lifecycle.ObservationTTL - time.Second)
		},
		func(row *lifecycle.LinuxManagementInterface) { row.ObservedAt = now.Add(time.Second) },
		func(row *lifecycle.LinuxManagementInterface) { row.State = lifecycle.ProofUnknown },
	} {
		other := witness
		mismatch(&other)
		if currentManagementEpoch(now, scope, other) {
			t.Fatal("a mismatched incarnation provider granted link proof")
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	result := ReadManagementPath(cancelled, "test0", 7, nil)
	if result.Availability != "unknown" || result.Snapshot.Dependencies != lifecycle.DependenciesUnselected ||
		result.Snapshot.State != lifecycle.ProofUnknown || result.Snapshot.Addresses != nil {
		t.Fatal("cancelled request returned usable evidence")
	}
}

func TestManagementPathLinuxCorrelatesKernelRouteShape(t *testing.T) {
	prefix := netip.MustParsePrefix("192.0.2.18/24")
	connected := managementPathRouteWire(unix.AF_INET, 24, unix.RTPROT_KERNEL, unix.RT_SCOPE_LINK,
		genericAttribute(unix.RTA_OIF, managementPathWord(8)),
		genericAttribute(unix.RTA_DST, prefix.Masked().Addr().AsSlice()),
		genericAttribute(unix.RTA_PREFSRC, prefix.Addr().AsSlice()),
	)
	row, applies, known, err := decodeManagementPathRoute(connected, unix.AF_INET, 8)
	if err != nil || !applies || !known || row.Protocol != lifecycle.PathRouteKernel || row.GeneratedFrom.IsValid() {
		t.Fatalf("connected route lost its observed shape or gained an address dependency: %+v %v", row, err)
	}
	address := lifecycle.PathAddress{Family: lifecycle.PathIPv4, IfIndex: 8, Prefix: prefix, AttributesComplete: true}
	scoped, ok := lifecycle.AssociateKernelPathRoute(row, []lifecycle.PathAddress{address})
	if !ok || scoped.GeneratedFrom != prefix {
		t.Fatalf("the route did not correlate to its observed address: %+v", scoped)
	}
	foreign := address
	foreign.IfIndex++
	for _, in := range [][]lifecycle.PathAddress{{}, {foreign}, {address, address}} {
		if _, ok = lifecycle.AssociateKernelPathRoute(row, in); ok {
			t.Fatal("unbound or ambiguous kernel route gained a dependency")
		}
	}
}

func TestManagementPathLinuxPolicyRequiresExactDefaultShape(t *testing.T) {
	for _, item := range []struct {
		family, table byte
		priority      uint32
		bit           uint8
	}{
		{unix.AF_INET, unix.RT_TABLE_LOCAL, 0, 1},
		{unix.AF_INET, unix.RT_TABLE_MAIN, 32766, 2},
		{unix.AF_INET, unix.RT_TABLE_DEFAULT, 32767, 4},
		{unix.AF_INET6, unix.RT_TABLE_LOCAL, 0, 1},
		{unix.AF_INET6, unix.RT_TABLE_MAIN, 32766, 2},
	} {
		rule := []byte{item.family, 0, 0, 0, item.table, 0, 0, 1, 0, 0, 0, 0}
		rule = append(rule, genericAttribute(15, managementPathWord(uint32(item.table)))...)
		rule = append(rule, genericAttribute(14, managementPathWord(^uint32(0)))...)
		rule = append(rule, genericAttribute(21, []byte{unix.RTPROT_KERNEL})...)
		if item.priority != 0 {
			rule = append(rule, genericAttribute(6, managementPathWord(item.priority))...)
		}
		if got := managementDefaultRule(rule, item.family); got != item.bit {
			t.Fatalf("default rule not recognized for family %d table %d", item.family, item.table)
		}
		for _, attr := range [][]byte{
			genericAttribute(3, []byte("eth-test\x00")),
			genericAttribute(10, managementPathWord(1)),
			genericAttribute(13, managementPathWord(2)),
			genericAttribute(15, managementPathWord(uint32(item.table))),
		} {
			if got := managementDefaultRule(append(bytes.Clone(rule), attr...), item.family); got != 0 {
				t.Fatal("an augmented or duplicative rule was treated as stock policy")
			}
		}
		rule[7] = 6 // FR_ACT_BLACKHOLE
		if got := managementDefaultRule(rule, item.family); got != 0 {
			t.Fatal("an altered routing action was treated as stock policy")
		}
	}
}

func TestNativeLinuxManagementPathRead(t *testing.T) {
	if os.Getenv("OVS_LIFECYCLE_NETLINK_NATIVE_TEST") != "1" {
		t.Skip("requires an explicitly enabled disposable Linux network namespace")
	}
	self, err := os.Stat("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	host, err := os.Stat("/proc/1/ns/net")
	if err != nil || os.SameFile(self, host) {
		t.Fatal("a network namespace separate from PID 1 is required")
	}
	loopback, err := net.InterfaceByName("lo")
	if err != nil {
		t.Fatal(err)
	}
	read := ReadManagementPath(t.Context(), loopback.Name, int32(loopback.Index), nil)
	path := read.Snapshot
	if read.Availability != "available" || read.Reason != "link-incarnation-unproven" ||
		path.Dependencies != lifecycle.DependenciesUnselected || path.State != lifecycle.ProofUnknown ||
		!path.IPv4Complete || !path.IPv6Complete || path.Link.IfIndex != int32(loopback.Index) ||
		path.Link.NamespaceInode == 0 || path.Link.BootID == "" || path.Link.LinkEpoch != 0 || path.ObservedAt.IsZero() ||
		len(path.Addresses) != 0 || len(path.Routes) != 0 {
		t.Fatalf("disposable empty namespace did not return a correctly scoped preview: %+v", read)
	}
	foreign := ReadManagementPath(t.Context(), "foreign0", int32(loopback.Index), nil)
	if foreign.Availability != "unknown" || foreign.Snapshot.State != lifecycle.ProofUnknown ||
		foreign.Snapshot.IPv4Complete || foreign.Snapshot.IPv6Complete {
		t.Fatalf("another interface name was bound to the loopback index: %+v", foreign)
	}

	const source, peer = "l3-review-a", "l3-review-b"
	ctx := t.Context()
	nativeProbeIP(t, ctx, "link", "add", source, "type", "veth", "peer", "name", peer)
	// Both devices and all addresses disappear with the disposable namespace.
	nativeProbeIP(t, ctx, "link", "set", "dev", source, "addrgenmode", "none")
	nativeProbeIP(t, ctx, "link", "set", "dev", peer, "addrgenmode", "none")
	nativeProbeIP(t, ctx, "link", "set", source, "up")
	nativeProbeIP(t, ctx, "link", "set", peer, "up")
	prefix := netip.MustParsePrefix("192.0.2.18/24")
	nativeProbeIP(t, ctx, "-4", "address", "add", prefix.String(), "brd", "+", "dev", source)
	device, err := net.InterfaceByName(source)
	if err != nil {
		t.Fatal(err)
	}
	read = ReadManagementPath(ctx, source, int32(device.Index), nil)
	if read.Availability != "available" || read.RoutingPolicy != "default-only" ||
		read.Snapshot.Dependencies != lifecycle.DependenciesUnselected || read.Snapshot.State != lifecycle.ProofUnknown {
		t.Fatalf("native preview did not recognize a stock policy or incorrectly granted write evidence: %+v", read)
	}
	var sourceAddress bool
	for _, a := range read.Snapshot.Addresses {
		if a.Prefix == prefix && !a.LocalStatic {
			sourceAddress = true
		}
	}
	covered := map[lifecycle.PathRouteKind]bool{}
	for _, route := range read.Snapshot.Routes {
		if route.Protocol == lifecycle.PathRouteKernel && route.GeneratedFrom == prefix {
			covered[route.Kind] = true
		}
	}
	if !sourceAddress || !covered[lifecycle.PathRouteLocal] || !covered[lifecycle.PathRouteUnicast] || !covered[lifecycle.PathRouteBroadcast] {
		t.Fatalf("IPv4 static-shape preview lost address or local/connected/broadcast dependencies: %+v", read)
	}
	nativeProbeIP(t, ctx, "-4", "rule", "add", "priority", "123", "from", "192.0.2.18/32", "lookup", "100")
	if custom := ReadManagementPath(ctx, source, int32(device.Index), nil); custom.Availability != "available" ||
		custom.RoutingPolicy != "additional-or-altered-rules" || custom.Snapshot.Dependencies != lifecycle.DependenciesUnselected {
		t.Fatalf("a source-selected policy rule was not recognized: %+v", custom)
	}
	peerDevice, err := net.InterfaceByName(peer)
	if err != nil {
		t.Fatal(err)
	}
	sourceScope := ManagementPathDevice{Name: source, IfIndex: int32(device.Index)}
	peerScope := ManagementPathDevice{Name: peer, IfIndex: int32(peerDevice.Index)}
	preview := ReadManagementPathPreview(ctx, sourceScope, peerScope)
	if preview.Status != "preview" || preview.LinkContinuity != "verified-for-snapshot" ||
		preview.AddressRouteContinuity != "verified-for-snapshot" {
		t.Fatalf("quiet exact link pair did not have a continuity fence: %+v", preview)
	}
	for _, snapshot := range []lifecycle.ManagementPathSnapshot{preview.Source.Snapshot, preview.Destination.Snapshot} {
		if snapshot.State != lifecycle.ProofUnknown || snapshot.Link.LinkEpoch != 0 ||
			snapshot.Dependencies != lifecycle.DependenciesUnselected {
			t.Fatal("observed continuity promoted the preview to a migration authority")
		}
	}

	// Observe real kernel notifications between reads in the same private
	// namespace. A source rule change can invalidate both endpoint routes.
	for _, change := range [][]string{
		{"-4", "address", "add", "198.51.100.18/32", "dev", peer},
		{"-4", "route", "add", "203.0.113.0/24", "dev", peer, "table", "100"},
		{"-6", "rule", "add", "priority", "124", "from", "2001:db8:1::/64", "lookup", "100"},
	} {
		watch, err := openInterfaceEventSocket(managementPathAddressRouteGroups)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = unix.Close(watch) })
		nativeProbeIP(t, ctx, change...)
		if got := readManagementAddressRouteContinuity(ctx, watch); got != "changed" {
			t.Fatalf("kernel address, route or rule notification failed continuity: %s", got)
		}
	}

	// Open the same fence used by the console before replaying a same-name,
	// same-ifindex replacement in this disposable namespace.
	watch, err := openInterfaceEventSocket(unix.RTMGRP_LINK)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(watch)
	nativeProbeIP(t, ctx, "link", "del", source)
	nativeProbeIP(t, ctx, "link", "add", source, "index", strconv.Itoa(device.Index), "type", "veth", "peer", "name", peer)
	replaced, err := net.InterfaceByName(source)
	if err != nil || replaced.Index != device.Index {
		t.Fatal("fixture did not reproduce the original name and ifindex")
	}
	if got := readManagementLinkContinuity(ctx, watch, sourceScope.IfIndex, peerScope.IfIndex); got != "changed" {
		t.Fatalf("same-name and same-index replacement retained continuity: %s", got)
	}
}

func TestManagementPathLinkContinuityFailsClosed(t *testing.T) {
	if got := readManagementLinkContinuity(t.Context(), -1, 7, 8); got != "unknown" {
		t.Fatalf("invalid event socket granted continuity: %s", got)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if got := readManagementLinkContinuity(cancelled, -1, 7, 8); got != "unknown" {
		t.Fatalf("cancelled event read granted continuity: %s", got)
	}

	for _, bad := range [][]byte{
		deviceLinkNotification(unix.RTM_NEWLINK, 0, nil),
		deviceLinkNotification(unix.RTM_DELLINK, 7, []byte{0, 0, 0, 0}),
		tcMessage(unix.NLMSG_OVERRUN, 0, 0, nil),
		tcMessage(unix.RTM_NEWROUTE, 0, 0, nil),
	} {
		if _, complete := decodeRouteEventIndices(bad, nil, managementLinkEventIndex); complete {
			t.Fatal("unexpected or incomplete notification did not break the fence")
		}
	}
}

func TestManagementPathAddressRouteContinuityFailsClosed(t *testing.T) {
	if got := readManagementAddressRouteContinuity(t.Context(), -1); got != "unknown" {
		t.Fatalf("invalid event socket granted continuity: %s", got)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if got := readManagementAddressRouteContinuity(cancelled, -1); got != "unknown" {
		t.Fatalf("cancelled event read granted continuity: %s", got)
	}
}

func managementPathWord(value uint32) []byte {
	return binary.NativeEndian.AppendUint32(nil, value)
}

func managementPathAddressWire(family, prefix byte, index uint32, attrs ...[]byte) []byte {
	header := []byte{family, prefix, byte(unix.IFA_F_PERMANENT), unix.RT_SCOPE_UNIVERSE}
	header = binary.NativeEndian.AppendUint32(header, index)
	return append(header, bytes.Join(attrs, nil)...)
}

func managementPathRouteWire(family, prefix, protocol, scope byte, attrs ...[]byte) []byte {
	header := []byte{family, prefix, 0, 0, unix.RT_TABLE_MAIN, protocol, scope, unix.RTN_UNICAST, 0, 0, 0, 0}
	return append(header, bytes.Join(attrs, nil)...)
}
