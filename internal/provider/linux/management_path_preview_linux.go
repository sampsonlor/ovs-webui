//go:build linux

package linux

import (
	"context"
	"runtime"

	"golang.org/x/sys/unix"
)

type ManagementPathDevice struct {
	Name    string
	IfIndex int32
}

type ManagementPathPreview struct {
	Status                 string             `json:"status"`
	LinkContinuity         string             `json:"link_continuity"`
	AddressRouteContinuity string             `json:"address_route_continuity"`
	Source                 ManagementPathRead `json:"source"`
	Destination            ManagementPathRead `json:"destination"`
}

const managementPathAddressRouteGroups = unix.RTMGRP_IPV4_IFADDR | unix.RTMGRP_IPV6_IFADDR |
	unix.RTMGRP_IPV4_ROUTE | unix.RTMGRP_IPV6_ROUTE | unix.RTMGRP_IPV4_RULE | 1<<(unix.RTNLGRP_IPV6_RULE-1)

// ReadManagementPathPreview fences two Linux snapshots in this network namespace.
// Continuity applies only to this observation interval. It does not supply a
// persistent link epoch, prove the link's OVS association, or select dependencies.
func ReadManagementPathPreview(ctx context.Context, source, destination ManagementPathDevice) ManagementPathPreview {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	scope, scoped := currentManagementNamespace("", 0)
	if !scoped || ctx.Err() != nil {
		return unknownManagementPathPreview("namespace-unproven", "unknown", "unknown")
	}

	// Subscribe before either snapshot and check the queue synchronously after
	// both. The normal inventory observer coalesces events for cache refresh.
	linkEvents, linkErr := openInterfaceEventSocket(unix.RTMGRP_LINK)
	if linkErr == nil {
		defer unix.Close(linkEvents)
	}
	addressRouteEvents, addressRouteErr := openInterfaceEventSocket(managementPathAddressRouteGroups)
	if addressRouteErr == nil {
		defer unix.Close(addressRouteEvents)
	}
	result := ManagementPathPreview{
		Status: "preview", LinkContinuity: "unknown", AddressRouteContinuity: "unknown",
		Source:      ReadManagementPath(ctx, source.Name, source.IfIndex, nil),
		Destination: ReadManagementPath(ctx, destination.Name, destination.IfIndex, nil),
	}
	finalScope, scoped := currentManagementNamespace("", 0)
	if !scoped || finalScope != scope || ctx.Err() != nil {
		return unknownManagementPathPreview("namespace-unproven", "unknown", "unknown")
	}
	for _, sample := range []ManagementPathRead{result.Source, result.Destination} {
		if sample.Availability != "available" {
			result.Status = "unavailable"
			continue
		}
		if sample.Snapshot.Link.BootID != scope.BootID || sample.Snapshot.Link.NamespaceInode != scope.NamespaceInode {
			return unknownManagementPathPreview("namespace-unproven", "unknown", "unknown")
		}
	}
	if linkErr == nil {
		continuity := readManagementLinkContinuity(ctx, linkEvents, source.IfIndex, destination.IfIndex)
		switch continuity {
		case "changed":
			return unknownManagementPathPreview("interface-binding-changed", continuity, "unknown")
		case "unknown":
			return unknownManagementPathPreview("link-notifications-unproven", continuity, "unknown")
		}
		if result.Status == "preview" {
			result.LinkContinuity = continuity
		}
	}
	if addressRouteErr == nil {
		continuity := readManagementAddressRouteContinuity(ctx, addressRouteEvents)
		switch continuity {
		case "changed":
			return unknownManagementPathPreview("address-route-set-changed", result.LinkContinuity, continuity)
		case "unknown":
			return unknownManagementPathPreview("address-route-notifications-unproven", result.LinkContinuity, continuity)
		}
		if result.Status == "preview" {
			result.AddressRouteContinuity = continuity
		}
	}
	return result
}

func unknownManagementPathPreview(reason, link, addressRoute string) ManagementPathPreview {
	return ManagementPathPreview{
		Status: "unavailable", LinkContinuity: link, AddressRouteContinuity: addressRoute,
		Source: unknownManagementPath(reason), Destination: unknownManagementPath(reason),
	}
}

// A change anywhere in the namespace can affect routing dependencies for the
// pair. An empty, intact queue is the only result that proves continuity here.
func readManagementAddressRouteContinuity(ctx context.Context, fd int) string {
	var buffer [routeEventBufferSize]byte
	for range routeEventDatagrams {
		if ctx.Err() != nil {
			return "unknown"
		}
		n, _, flags, sender, err := unix.Recvmsg(fd, buffer[:], nil, unix.MSG_DONTWAIT)
		switch err {
		case unix.EINTR:
			continue
		case unix.EAGAIN:
			loss, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ERROR)
			if err == nil && loss == 0 && ctx.Err() == nil {
				return "verified-for-snapshot"
			}
		case nil:
			peer, valid := sender.(*unix.SockaddrNetlink)
			if n >= unix.SizeofNlMsghdr && n <= len(buffer) && flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) == 0 &&
				valid && peer.Family == unix.AF_NETLINK && peer.Pid == 0 && peer.Groups != 0 &&
				peer.Groups & ^uint32(managementPathAddressRouteGroups) == 0 {
				return "changed"
			}
		}
		return "unknown"
	}
	return "unknown"
}

func readManagementLinkContinuity(ctx context.Context, fd int, source, destination int32) string {
	var buffer [routeEventBufferSize]byte
	var indices [routeEventBatch]int
	for range routeEventDatagrams {
		if ctx.Err() != nil {
			return "unknown"
		}
		n, _, flags, sender, err := unix.Recvmsg(fd, buffer[:], nil, unix.MSG_DONTWAIT)
		switch err {
		case unix.EINTR:
			continue
		case unix.EAGAIN:
			loss, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ERROR)
			if err != nil || loss != 0 || ctx.Err() != nil {
				return "unknown"
			}
			return "verified-for-snapshot"
		case nil:
		default:
			return "unknown"
		}
		if n <= 0 || n > len(buffer) || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 || !kernelRouteEventSender(sender, unix.RTMGRP_LINK) {
			return "unknown"
		}
		links, complete := decodeRouteEventIndices(buffer[:n], indices[:0], managementLinkEventIndex)
		if !complete {
			return "unknown"
		}
		for _, index := range links {
			if index == int(source) || index == int(destination) {
				return "changed"
			}
		}
	}
	return "unknown"
}

func managementLinkEventIndex(kind uint16, payload []byte) (int, bool) {
	if kind != unix.RTM_NEWLINK && kind != unix.RTM_DELLINK {
		return 0, false
	}
	index, complete := deviceLinkEventIndex(kind, payload)
	return index, complete && index > 0
}
