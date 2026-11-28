//go:build linux

package linux

import (
	"context"
	"errors"
	"net/netip"
	"runtime"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"golang.org/x/sys/unix"
)

const managementProbeBudget = 2 * time.Second

var ErrManagementProbeConfig = errors.New("invalid local management probe configuration")

// ManagementPathProbe is fixed to one endpoint and one incarnation authority.
// Only privileged local installation configuration supplies its endpoint.
type ManagementPathProbe struct {
	endpoint netip.AddrPort
	witness  ManagementPathLinkWitness
	active   chan struct{}
}

func NewManagementPathProbe(endpoint netip.AddrPort, witness ManagementPathLinkWitness) (*ManagementPathProbe, error) {
	if !endpoint.IsValid() || endpoint.Port() == 0 || !managementProbeAddress(endpoint.Addr()) || witness == nil {
		return nil, ErrManagementProbeConfig
	}
	return &ManagementPathProbe{endpoint: endpoint, witness: witness, active: make(chan struct{}, 1)}, nil
}

// Observe accepts the endpoint, source and exact before or after link from a
// reviewed management path. The immutable endpoint gates all socket activity.
// A successful result witnesses one TCP handshake without application data.
func (p *ManagementPathProbe) Observe(ctx context.Context, endpoint netip.AddrPort, source netip.Addr, link lifecycle.KernelInterface) lifecycle.PathProbeObservation {
	unknown := unknownManagementProbe()
	if p == nil || p.active == nil || endpoint != p.endpoint || ctx.Err() != nil ||
		!managementProbeAddress(source) || source == endpoint.Addr() || source.Is4() != endpoint.Addr().Is4() ||
		!neighborInterfaceName(link.Name) || link.Name == "lo" || link.IfIndex <= 0 ||
		link.NamespaceInode == 0 || !apitypes.UUID(link.BootID) || link.LinkEpoch == 0 ||
		(link.Kind != lifecycle.PhysicalInterface && link.Kind != lifecycle.OVSInternalInterface) {
		return unknown
	}
	select {
	case p.active <- struct{}{}:
	default:
		return unknown
	}
	deadline, cancel := context.WithTimeout(ctx, managementProbeBudget)
	defer cancel()
	result := make(chan lifecycle.PathProbeObservation, 1)
	go func() {
		observed := p.probe(deadline, source, link)
		<-p.active
		result <- observed
	}()
	select {
	case observed := <-result:
		if deadline.Err() == nil {
			return observed
		}
	case <-deadline.Done():
	}
	return unknown
}

func unknownManagementProbe() lifecycle.PathProbeObservation {
	return lifecycle.PathProbeObservation{Proof: lifecycle.Proof{State: lifecycle.ProofUnknown}}
}

func managementProbeAddress(ip netip.Addr) bool {
	return ip.IsGlobalUnicast() && !ip.Is4In6() && ip.Zone() == ""
}

func (p *ManagementPathProbe) probe(ctx context.Context, source netip.Addr, link lifecycle.KernelInterface) lifecycle.PathProbeObservation {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	unknown := unknownManagementProbe()
	scope, ok := currentManagementNamespace(link.Name, link.IfIndex)
	if !ok || scope.BootID != link.BootID || scope.NamespaceInode != link.NamespaceInode {
		return unknown
	}
	before := p.witness(ctx, link.Name, link.IfIndex)
	checkedScope, ok := currentManagementNamespace(link.Name, link.IfIndex)
	if !ok || checkedScope != scope || !currentManagementEpoch(time.Now(), scope, before) || before.Link != link || ctx.Err() != nil {
		return unknown
	}
	route, err := openTCSocket()
	if err != nil {
		return unknown
	}
	defer unix.Close(route.fd)
	beforeBinding, beforeSource, ok := observeManagementProbeBinding(ctx, &route, source, link)
	if !ok {
		return unknown
	}

	fd, ok := connectManagementProbe(ctx, p.endpoint, source, link)
	if !ok {
		return unknown
	}
	defer unix.Close(fd)

	afterBinding, afterSource, ok := observeManagementProbeBinding(ctx, &route, source, link)
	if !ok || beforeSource != afterSource || !sameManagementPathLink(beforeBinding, afterBinding) {
		return unknown
	}
	after := p.witness(ctx, link.Name, link.IfIndex)
	finalScope, ok := currentManagementNamespace(link.Name, link.IfIndex)
	observedAt := time.Now().UTC()
	if !ok || finalScope != scope || !currentManagementEpoch(observedAt, scope, before) ||
		!currentManagementEpoch(observedAt, scope, after) || after.Link != link ||
		after.ObservedAt.Before(before.ObservedAt) || !managementProbeSocketMatches(fd, p.endpoint, source, link.IfIndex) ||
		ctx.Err() != nil {
		return unknown
	}
	return lifecycle.PathProbeObservation{
		Proof:    lifecycle.Proof{State: lifecycle.ProofVerified, ObservedAt: observedAt},
		Endpoint: p.endpoint, SourceIP: source, Link: link, Reachable: true,
	}
}

func observeManagementProbeBinding(ctx context.Context, socket *tcSocket, source netip.Addr, link lifecycle.KernelInterface) (map[uint16][]byte, lifecycle.PathAddress, bool) {
	row, err := socket.linkAttributes(ctx, inventory.DeviceRequest{Name: link.Name, IfIndex: int(link.IfIndex)})
	if err != nil {
		return nil, lifecycle.PathAddress{}, false
	}
	family := byte(unix.AF_INET6)
	if source.Is4() {
		family = unix.AF_INET
	}
	dump := neighborRoute{fd: socket.fd, sequence: socket.sequence, buffer: make([]byte, 64<<10)}
	matches := 0
	var exact lifecycle.PathAddress
	err = dump.dump(ctx, unix.RTM_GETADDR, family, func(data []byte) error {
		address, applies, known, parseErr := decodeManagementPathAddress(data, family, link.IfIndex)
		if parseErr == nil && applies && known && address.Prefix.Addr() == source {
			matches++
			exact = address
		}
		return parseErr
	})
	socket.sequence = dump.sequence
	return row, exact, err == nil && matches == 1 && ctx.Err() == nil
}

func connectManagementProbe(ctx context.Context, endpoint netip.AddrPort, source netip.Addr, link lifecycle.KernelInterface) (int, bool) {
	if ctx.Err() != nil {
		return -1, false
	}
	family := unix.AF_INET6
	if source.Is4() {
		family = unix.AF_INET
	}
	fd, err := unix.Socket(family, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.IPPROTO_TCP)
	if err != nil {
		return -1, false
	}
	connected := false
	defer func() {
		if !connected {
			_ = unix.Close(fd)
		}
	}()
	if family == unix.AF_INET6 && unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, 1) != nil {
		return -1, false
	}
	if unix.SetsockoptString(fd, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, link.Name) != nil ||
		!managementProbeBoundDevice(fd, link.IfIndex) ||
		unix.Bind(fd, managementProbeSockaddr(netip.AddrPortFrom(source, 0))) != nil || ctx.Err() != nil {
		return -1, false
	}
	err = unix.Connect(fd, managementProbeSockaddr(endpoint))
	if err != nil && (err != unix.EINPROGRESS || !waitManagementConnect(ctx, fd)) {
		return -1, false
	}
	if !managementProbeSocketMatches(fd, endpoint, source, link.IfIndex) || ctx.Err() != nil {
		return -1, false
	}
	connected = true
	return fd, true
}

func waitManagementConnect(ctx context.Context, fd int) bool {
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}
	for ctx.Err() == nil {
		n, err := unix.Poll(poll, 10)
		if err == unix.EINTR || n == 0 && err == nil {
			continue
		}
		if err != nil || poll[0].Revents&unix.POLLOUT == 0 ||
			poll[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
			return false
		}
		status, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ERROR)
		return err == nil && status == 0 && ctx.Err() == nil
	}
	return false
}

func managementProbeBoundDevice(fd int, index int32) bool {
	got, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_BINDTOIFINDEX)
	return err == nil && got == int(index)
}

func managementProbeSocketMatches(fd int, endpoint netip.AddrPort, source netip.Addr, index int32) bool {
	local, localErr := unix.Getsockname(fd)
	peer, peerErr := unix.Getpeername(fd)
	if localErr != nil || peerErr != nil || !managementProbeBoundDevice(fd, index) {
		return false
	}
	localIP := managementProbeAddrPort(local)
	return localIP.Addr() == source && localIP.Port() != 0 && managementProbeAddrPort(peer) == endpoint
}

func managementProbeSockaddr(address netip.AddrPort) unix.Sockaddr {
	if address.Addr().Is4() {
		return &unix.SockaddrInet4{Addr: address.Addr().As4(), Port: int(address.Port())}
	}
	return &unix.SockaddrInet6{Addr: address.Addr().As16(), Port: int(address.Port())}
}

func managementProbeAddrPort(address unix.Sockaddr) netip.AddrPort {
	switch value := address.(type) {
	case *unix.SockaddrInet4:
		if value.Port > 0 && value.Port <= 65535 {
			return netip.AddrPortFrom(netip.AddrFrom4(value.Addr), uint16(value.Port))
		}
	case *unix.SockaddrInet6:
		if value.ZoneId == 0 && value.Port > 0 && value.Port <= 65535 {
			return netip.AddrPortFrom(netip.AddrFrom16(value.Addr), uint16(value.Port))
		}
	}
	return netip.AddrPort{}
}
