//go:build linux

package linux

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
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
