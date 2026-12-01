//go:build linux

package linux

import (
	"encoding/binary"
	"errors"
	"net/netip"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"golang.org/x/sys/unix"
)

var errManagementPathWire = errors.New("unproven management path netlink data")

// Defined in Linux UAPI headers, but missing in the pinned x/sys types.
const managementIFAProtocol = 11
const managementRTANexthopID = 30

func decodeManagementPathAddress(data []byte, family byte, index int32) (lifecycle.PathAddress, bool, bool, error) {
	var address lifecycle.PathAddress
	if len(data) < unix.SizeofIfAddrmsg || data[0] != family {
		return address, false, false, errManagementPathWire
	}
	if int32(binary.NativeEndian.Uint32(data[4:8])) != index {
		return address, false, false, nil
	}
	attrs, err := genericAttributes(data[unix.SizeofIfAddrmsg:])
	if err != nil {
		return address, true, false, errManagementPathWire
	}
	for key := range attrs {
		switch key {
		case unix.IFA_ADDRESS, unix.IFA_LOCAL, unix.IFA_BROADCAST, unix.IFA_LABEL,
			unix.IFA_CACHEINFO, unix.IFA_FLAGS, unix.IFA_RT_PRIORITY, managementIFAProtocol:
		default:
			return address, true, false, nil
		}
	}
	if protocol, present := attrs[managementIFAProtocol]; present {
		if !protocol.scalar(1) {
			return address, true, false, errManagementPathWire
		}
		if protocol.data[0] != 0 {
			return address, true, false, nil
		}
	}
	remote, ok := managementOptionalIP(attrs, unix.IFA_ADDRESS, family)
	local, localOK := managementOptionalIP(attrs, unix.IFA_LOCAL, family)
	broadcast, broadcastOK := managementOptionalIP(attrs, unix.IFA_BROADCAST, family)
	if !ok || !localOK || !broadcastOK || !remote.IsValid() && !local.IsValid() {
		return address, true, false, errManagementPathWire
	}
	if !local.IsValid() {
		local = remote
	}
	flags := uint32(data[2])
	if value, present := attrs[unix.IFA_FLAGS]; present {
		if !value.scalar(4) {
			return address, true, false, errManagementPathWire
		}
		flags = binary.NativeEndian.Uint32(value.data)
	}
	var label string
	if value, present := attrs[unix.IFA_LABEL]; present {
		if value.flags != 0 {
			return address, true, false, errManagementPathWire
		}
		label, err = tcString(value.data)
		if err != nil {
			return address, true, false, errManagementPathWire
		}
		if !neighborInterfaceName(label) {
			return address, true, false, nil
		}
	}
	cache, present := attrs[unix.IFA_CACHEINFO]
	if !present {
		return address, true, false, nil
	}
	if !cache.scalar(16) {
		return address, true, false, errManagementPathWire
	}
	preferred := binary.NativeEndian.Uint32(cache.data[0:4])
	valid := binary.NativeEndian.Uint32(cache.data[4:8])
	metric, metricOK := managementPathNumber(attrs, unix.IFA_RT_PRIORITY)
	prefix := netip.PrefixFrom(local, int(data[1]))
	if !prefix.IsValid() || !metricOK {
		return address, true, false, errManagementPathWire
	}
	addressFlags := lifecycle.PathAddressFlags(flags)
	if data[3] != unix.RT_SCOPE_UNIVERSE || !local.IsGlobalUnicast() ||
		remote.IsValid() && remote != local || broadcast.IsValid() && (family != unix.AF_INET || !prefix.Contains(broadcast)) ||
		addressFlags&lifecycle.PathAddressPermanent == 0 ||
		addressFlags & ^(lifecycle.PathAddressPermanent|lifecycle.PathAddressNoPrefixRoute) != 0 ||
		preferred != lifecycle.AddressLifetimeForever || valid != lifecycle.AddressLifetimeForever {
		return address, true, false, nil
	}
	return lifecycle.PathAddress{
		Family: managementPathFamily(family), IfIndex: index, Prefix: prefix, Broadcast: broadcast, Label: label,
		Scope: lifecycle.PathScopeGlobal, Flags: addressFlags, PreferredLifetime: preferred, ValidLifetime: valid,
		PrefixRouteMetric: metric, AttributesComplete: true,
		// A permanent kernel address can still be managed by another owner.
		LocalStatic: false,
	}, true, true, nil
}

func decodeManagementPathRoute(data []byte, family byte, index int32) (lifecycle.PathRoute, bool, bool, error) {
	var route lifecycle.PathRoute
	if len(data) < unix.SizeofRtMsg || data[0] != family {
		return route, false, false, errManagementPathWire
	}
	attrs, err := genericAttributes(data[unix.SizeofRtMsg:])
	if err != nil {
		return route, false, false, errManagementPathWire
	}
	_, multi := attrs[unix.RTA_MULTIPATH]
	_, nexthop := attrs[managementRTANexthopID]
	if multi || nexthop {
		// A direct-looking output attribute cannot describe every member of
		// an indirect nexthop, including a member on the selected interface.
		return route, true, false, nil
	}
	oif, scoped := attrs[unix.RTA_OIF]
	if !scoped {
		return route, false, false, nil
	}
	if !oif.scalar(4) || int32(binary.NativeEndian.Uint32(oif.data)) <= 0 {
		return route, false, false, errManagementPathWire
	}
	if int32(binary.NativeEndian.Uint32(oif.data)) != index {
		return route, false, false, nil
	}
	if data[2] != 0 || data[3] != 0 {
		return route, true, false, nil
	}
	var protocol lifecycle.PathRouteProtocol
	var kind lifecycle.PathRouteKind
	switch {
	case data[5] == unix.RTPROT_STATIC && data[7] == unix.RTN_UNICAST:
		protocol, kind = lifecycle.PathRouteStatic, lifecycle.PathRouteUnicast
	case data[5] == unix.RTPROT_KERNEL && data[1] != 0:
		protocol = lifecycle.PathRouteKernel
		switch data[7] {
		case unix.RTN_UNICAST:
			kind = lifecycle.PathRouteUnicast
		case unix.RTN_LOCAL:
			kind = lifecycle.PathRouteLocal
		case unix.RTN_BROADCAST:
			kind = lifecycle.PathRouteBroadcast
		default:
			return route, true, false, nil
		}
	default:
		return route, true, false, nil
	}
	for key := range attrs {
		switch key {
		case unix.RTA_DST, unix.RTA_OIF, unix.RTA_GATEWAY, unix.RTA_PREFSRC, unix.RTA_PRIORITY,
			unix.RTA_TABLE, unix.RTA_METRICS, unix.RTA_PREF, unix.RTA_CACHEINFO:
		default:
			return route, true, false, nil
		}
	}
	table := uint32(data[4])
	if number, ok := managementPathNumber(attrs, unix.RTA_TABLE); !ok {
		return route, true, false, errManagementPathWire
	} else if number.Present {
		if table != unix.RT_TABLE_UNSPEC && table != unix.RT_TABLE_COMPAT && table != number.Value {
			return route, true, false, errManagementPathWire
		}
		table = number.Value
	}
	if table != unix.RT_TABLE_MAIN && (protocol != lifecycle.PathRouteKernel || table != unix.RT_TABLE_LOCAL) {
		return route, true, false, nil
	}
	if value, present := attrs[unix.RTA_PREF]; present && (!value.scalar(1) || value.data[0] != 0) {
		return route, true, false, nil
	}
	if value, present := attrs[unix.RTA_CACHEINFO]; present &&
		(!value.scalar(32) || binary.NativeEndian.Uint32(value.data[8:12]) != 0) {
		return route, true, false, nil
	}
	destination, dstOK := managementOptionalIP(attrs, unix.RTA_DST, family)
	gateway, gatewayOK := managementOptionalIP(attrs, unix.RTA_GATEWAY, family)
	source, srcOK := managementOptionalIP(attrs, unix.RTA_PREFSRC, family)
	priority, priorityOK := managementPathNumber(attrs, unix.RTA_PRIORITY)
	if !dstOK || !gatewayOK || !srcOK || !priorityOK {
		return route, true, false, errManagementPathWire
	}
	if !destination.IsValid() {
		if data[1] != 0 {
			return route, true, false, errManagementPathWire
		}
		destination = netip.IPv6Unspecified()
		if family == unix.AF_INET {
			destination = netip.IPv4Unspecified()
		}
	}
	prefix := netip.PrefixFrom(destination, int(data[1]))
	if !prefix.IsValid() || prefix != prefix.Masked() {
		return route, true, false, errManagementPathWire
	}
	flags := lifecycle.PathRouteFlags(binary.NativeEndian.Uint32(data[8:12]))
	if prefix.Bits() != 0 && !destination.IsGlobalUnicast() || gateway.IsValid() && !gateway.IsGlobalUnicast() ||
		source.IsValid() && !source.IsGlobalUnicast() || flags & ^lifecycle.PathRouteOnLink != 0 {
		return route, true, false, nil
	}
	var mtu, mss lifecycle.PathNumber
	if value, present := attrs[unix.RTA_METRICS]; present {
		if value.flags != 0 && value.flags != unix.NLA_F_NESTED {
			return route, true, false, errManagementPathWire
		}
		metrics, err := genericAttributes(value.data)
		if err != nil {
			return route, true, false, errManagementPathWire
		}
		for key := range metrics {
			if key != unix.RTAX_MTU && key != unix.RTAX_ADVMSS {
				return route, true, false, nil
			}
		}
		var mtuOK, mssOK bool
		mtu, mtuOK = managementPathNumber(metrics, unix.RTAX_MTU)
		mss, mssOK = managementPathNumber(metrics, unix.RTAX_ADVMSS)
		if !mtuOK || !mssOK {
			return route, true, false, errManagementPathWire
		}
	}
	scope, valid := managementPathRouteScope(protocol, gateway, flags, data[6])
	if !valid || protocol == lifecycle.PathRouteKernel && (mtu.Present || mss.Present) {
		return route, true, false, nil
	}
	return lifecycle.PathRoute{
		Family: managementPathFamily(family), IfIndex: index, Destination: prefix,
		Gateway: gateway, PreferredSource: source, Table: lifecycle.PathRouteTable(table),
		Protocol: protocol, Kind: kind, Scope: scope, Flags: flags,
		Priority: priority, MTU: mtu, MSS: mss, NextHops: 1, AttributesComplete: true,
	}, true, true, nil
}

func managementPathRouteScope(protocol lifecycle.PathRouteProtocol, gateway netip.Addr, flags lifecycle.PathRouteFlags, scope byte) (lifecycle.PathScope, bool) {
	if protocol == lifecycle.PathRouteStatic {
		if gateway.IsValid() && scope == unix.RT_SCOPE_UNIVERSE {
			return lifecycle.PathScopeGlobal, true
		}
		return lifecycle.PathScopeLink, !gateway.IsValid() && scope == unix.RT_SCOPE_LINK && flags == 0
	}
	if gateway.IsValid() || flags != 0 {
		return "", false
	}
	switch scope {
	case unix.RT_SCOPE_UNIVERSE:
		return lifecycle.PathScopeGlobal, true
	case unix.RT_SCOPE_LINK:
		return lifecycle.PathScopeLink, true
	case unix.RT_SCOPE_HOST:
		return lifecycle.PathScopeHost, true
	default:
		return "", false
	}
}

func managementPathFamily(family byte) lifecycle.PathFamily {
	if family == unix.AF_INET {
		return lifecycle.PathIPv4
	}
	return lifecycle.PathIPv6
}

func managementOptionalIP(attrs map[uint16]genericAttr, key uint16, family byte) (netip.Addr, bool) {
	value, present := attrs[key]
	if !present {
		return netip.Addr{}, true
	}
	if family == unix.AF_INET && value.scalar(4) {
		return netip.AddrFrom4([4]byte(value.data)), true
	}
	if family == unix.AF_INET6 && value.scalar(16) {
		ip := netip.AddrFrom16([16]byte(value.data))
		return ip, !ip.Is4In6()
	}
	return netip.Addr{}, false
}

func managementPathNumber(attrs map[uint16]genericAttr, key uint16) (lifecycle.PathNumber, bool) {
	value, present := attrs[key]
	if !present {
		return lifecycle.PathNumber{}, true
	}
	if !value.scalar(4) {
		return lifecycle.PathNumber{}, false
	}
	return lifecycle.PathNumber{Present: true, Value: binary.NativeEndian.Uint32(value.data)}, true
}
