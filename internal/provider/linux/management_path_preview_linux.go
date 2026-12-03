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
	Status         string             `json:"status"`
	LinkContinuity string             `json:"link_continuity"`
	Source         ManagementPathRead `json:"source"`
	Destination    ManagementPathRead `json:"destination"`
}

// ReadManagementPathPreview fences two Linux snapshots in this network namespace.
// Continuity applies only to this observation interval. It does not supply a
// persistent link epoch, prove the link's OVS association, or select dependencies.
func ReadManagementPathPreview(ctx context.Context, source, destination ManagementPathDevice) ManagementPathPreview {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	scope, scoped := currentManagementNamespace("", 0)
	if !scoped || ctx.Err() != nil {
		return unknownManagementPathPreview("namespace-unproven", "unknown")
	}

	// Subscribe before either snapshot and check the queue synchronously after
	// both. The normal inventory observer coalesces events for cache refresh.
	fd, err := openInterfaceEventSocket(unix.RTMGRP_LINK)
	if err == nil {
		defer unix.Close(fd)
	}
	result := ManagementPathPreview{
		Status: "preview", LinkContinuity: "unknown",
		Source:      ReadManagementPath(ctx, source.Name, source.IfIndex, nil),
		Destination: ReadManagementPath(ctx, destination.Name, destination.IfIndex, nil),
	}
	finalScope, scoped := currentManagementNamespace("", 0)
	if !scoped || finalScope != scope || ctx.Err() != nil {
		return unknownManagementPathPreview("namespace-unproven", "unknown")
	}
	for _, sample := range []ManagementPathRead{result.Source, result.Destination} {
		if sample.Availability != "available" {
			result.Status = "unavailable"
			continue
		}
		if sample.Snapshot.Link.BootID != scope.BootID || sample.Snapshot.Link.NamespaceInode != scope.NamespaceInode {
			return unknownManagementPathPreview("namespace-unproven", "unknown")
		}
	}
	if err != nil {
		// Preserve the standalone, non-authoritative snapshots when no
		// subscription could be established.
		return result
	}
	continuity := readManagementLinkContinuity(ctx, fd, source.IfIndex, destination.IfIndex)
	switch continuity {
	case "changed":
		return unknownManagementPathPreview("interface-binding-changed", continuity)
	case "unknown":
		return unknownManagementPathPreview("link-notifications-unproven", continuity)
	}
	if result.Status == "preview" {
		result.LinkContinuity = continuity
	}
	return result
}

func unknownManagementPathPreview(reason, continuity string) ManagementPathPreview {
	return ManagementPathPreview{
		Status: "unavailable", LinkContinuity: continuity,
		Source: unknownManagementPath(reason), Destination: unknownManagementPath(reason),
	}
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
