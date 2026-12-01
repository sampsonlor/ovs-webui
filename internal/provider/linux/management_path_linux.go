//go:build linux

package linux

import (
	"context"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"golang.org/x/sys/unix"
)

const managementPathReadBudget = 500 * time.Millisecond

var managementPathReadSlot = make(chan struct{}, 1)

// ManagementPathLinkWitness is a separately trusted incarnation provider.
// Implementations must honor cancellation. Name and index alone are not an
// incarnation and implementations must not mint an epoch during these reads.
type ManagementPathLinkWitness func(context.Context, string, int32) lifecycle.LinuxManagementInterface

type ManagementPathRead struct {
	Availability  string                           `json:"availability"`
	Reason        string                           `json:"reason"`
	RoutingPolicy string                           `json:"routing_policy"`
	Snapshot      lifecycle.ManagementPathSnapshot `json:"snapshot"`
}

// ReadManagementPath observes one exact interface in the current namespace.
// Without a separately verified link epoch the useful rows are a preview. No
// result from this read establishes configurable address ownership, competing
// routing rules, other link dependencies, or permission to migrate.
func ReadManagementPath(ctx context.Context, name string, index int32, witness ManagementPathLinkWitness) ManagementPathRead {
	if !neighborInterfaceName(name) || index <= 0 {
		return unknownManagementPath("interface-binding-unproven")
	}
	if ctx.Err() != nil {
		return unknownManagementPath("observation-interrupted")
	}
	select {
	case managementPathReadSlot <- struct{}{}:
	default:
		return unknownManagementPath("observation-busy")
	}
	bounded, cancel := context.WithTimeout(ctx, managementPathReadBudget)
	defer cancel()
	done := make(chan ManagementPathRead, 1)
	go func() {
		read := collectManagementPath(bounded, name, index, witness)
		<-managementPathReadSlot
		done <- read
	}()
	select {
	case read := <-done:
		if bounded.Err() == nil {
			return read
		}
	case <-bounded.Done():
	}
	return unknownManagementPath("observation-interrupted")
}

func unknownManagementPath(reason string) ManagementPathRead {
	return ManagementPathRead{
		Availability: "unknown", Reason: reason, RoutingPolicy: "unknown",
		Snapshot: lifecycle.ManagementPathSnapshot{
			Proof: lifecycle.Proof{State: lifecycle.ProofUnknown}, Dependencies: lifecycle.DependenciesUnselected,
		},
	}
}

func collectManagementPath(ctx context.Context, name string, index int32, witness ManagementPathLinkWitness) ManagementPathRead {
	// Socket namespace and /proc/thread-self refer to the same OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	link, ok := currentManagementNamespace(name, index)
	if !ok {
		return unknownManagementPath("namespace-unproven")
	}
	var beforeEpoch lifecycle.LinuxManagementInterface
	if witness != nil {
		beforeEpoch = witness(ctx, name, index)
	}
	s, err := openTCSocket()
	if err != nil {
		return unknownManagementPath("route-socket-unavailable")
	}
	defer unix.Close(s.fd)
	device := inventory.DeviceRequest{Name: name, IfIndex: int(index)}
	before, err := s.linkAttributes(ctx, device)
	if err != nil {
		return unknownManagementPath("interface-binding-unproven")
	}
	socket := neighborRoute{fd: s.fd, sequence: s.sequence, buffer: make([]byte, 64<<10)}
	first, err := readManagementPathRows(ctx, &socket, index)
	if err != nil {
		return unknownManagementPath("address-route-dump-unproven")
	}
	firstPolicy := readManagementPathPolicy(ctx, &socket)
	second, err := readManagementPathRows(ctx, &socket, index)
	if err != nil {
		return unknownManagementPath("address-route-dump-unproven")
	}
	secondPolicy := readManagementPathPolicy(ctx, &socket)
	s.sequence = socket.sequence
	after, err := s.linkAttributes(ctx, device)
	finalScope, sameScope := currentManagementNamespace(name, index)
	if err != nil || !sameScope || finalScope != link || !sameManagementPathLink(before, after) || ctx.Err() != nil {
		return unknownManagementPath("interface-binding-changed")
	}
	if !first.equal(second) {
		return unknownManagementPath("address-route-set-changed")
	}
	if firstPolicy.state != "unknown" && secondPolicy.state != "unknown" && firstPolicy != secondPolicy {
		return unknownManagementPath("routing-policy-changed")
	}
	policy := "unknown"
	if firstPolicy == secondPolicy {
		policy = firstPolicy.state
	}
	var afterEpoch lifecycle.LinuxManagementInterface
	if witness != nil {
		afterEpoch = witness(ctx, name, index)
	}
	now := time.Now().UTC()
	state := lifecycle.ProofUnknown
	reason := "link-incarnation-unproven"
	if currentManagementEpoch(now, link, beforeEpoch) && currentManagementEpoch(now, link, afterEpoch) {
		if beforeEpoch.Link != afterEpoch.Link || afterEpoch.ObservedAt.Before(beforeEpoch.ObservedAt) {
			return unknownManagementPath("interface-binding-changed")
		}
		link, state, reason = afterEpoch.Link, lifecycle.ProofVerified, "dependencies-unselected"
	}
	if ctx.Err() != nil {
		return unknownManagementPath("observation-interrupted")
	}
	return ManagementPathRead{
		Availability: "available", Reason: reason, RoutingPolicy: policy,
		Snapshot: lifecycle.ManagementPathSnapshot{
			Proof: lifecycle.Proof{State: state, ObservedAt: now}, Link: link,
			IPv4Complete: true, IPv6Complete: true, AddressesComplete: first.addressesComplete, RoutesComplete: first.routesComplete,
			Dependencies: lifecycle.DependenciesUnselected, Addresses: first.addresses, Routes: first.routes,
		},
	}
}

func currentManagementNamespace(name string, index int32) (lifecycle.KernelInterface, bool) {
	info, err := os.Stat("/proc/thread-self/ns/net")
	if err != nil {
		return lifecycle.KernelInterface{}, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Ino == 0 {
		return lifecycle.KernelInterface{}, false
	}
	boot, err := os.Open("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return lifecycle.KernelInterface{}, false
	}
	defer boot.Close()
	raw, err := io.ReadAll(io.LimitReader(boot, 65))
	bootID := strings.TrimSpace(string(raw))
	if err != nil || len(raw) > 64 || !apitypes.UUID(bootID) {
		return lifecycle.KernelInterface{}, false
	}
	return lifecycle.KernelInterface{Name: name, IfIndex: index, NamespaceInode: stat.Ino, BootID: bootID}, true
}

func sameManagementPathLink(first, second map[uint16][]byte) bool {
	for _, key := range []uint16{unix.IFLA_IFNAME, unix.IFLA_ADDRESS, unix.IFLA_PERM_ADDRESS, unix.IFLA_LINK, unix.IFLA_LINK_NETNSID, unix.IFLA_MASTER, unix.IFLA_LINKINFO} {
		if !slices.Equal(first[key], second[key]) {
			return false
		}
	}
	return true
}

func currentManagementEpoch(now time.Time, sampled lifecycle.KernelInterface, witness lifecycle.LinuxManagementInterface) bool {
	link := witness.Link
	age := now.Sub(witness.ObservedAt)
	return witness.State == lifecycle.ProofVerified && !witness.ObservedAt.IsZero() && age >= 0 && age <= lifecycle.ObservationTTL &&
		link.Name == sampled.Name && link.IfIndex == sampled.IfIndex && link.NamespaceInode == sampled.NamespaceInode &&
		link.BootID == sampled.BootID && link.LinkEpoch != 0 &&
		(link.Kind == lifecycle.PhysicalInterface || link.Kind == lifecycle.OVSInternalInterface)
}

type managementPathRows struct {
	addresses                         []lifecycle.PathAddress
	routes                            []lifecycle.PathRoute
	addressesComplete, routesComplete bool
}

func (a managementPathRows) equal(b managementPathRows) bool {
	return a.addressesComplete == b.addressesComplete && a.routesComplete == b.routesComplete &&
		slices.Equal(a.addresses, b.addresses) && slices.Equal(a.routes, b.routes)
}

func readManagementPathRows(ctx context.Context, s *neighborRoute, index int32) (managementPathRows, error) {
	result := managementPathRows{
		addresses: []lifecycle.PathAddress{}, routes: []lifecycle.PathRoute{},
		addressesComplete: true, routesComplete: true,
	}
	for _, family := range []byte{unix.AF_INET, unix.AF_INET6} {
		if err := s.dump(ctx, unix.RTM_GETADDR, family, func(data []byte) error {
			row, applies, known, err := decodeManagementPathAddress(data, family, index)
			if err != nil || !applies {
				return err
			}
			result.addressesComplete = result.addressesComplete && known
			if known {
				if len(result.addresses) == lifecycle.MaxManagementPathAddresses {
					return errManagementPathWire
				}
				result.addresses = append(result.addresses, row)
			}
			return nil
		}); err != nil {
			return managementPathRows{}, err
		}
		if err := s.dump(ctx, unix.RTM_GETROUTE, family, func(data []byte) error {
			row, applies, known, err := decodeManagementPathRoute(data, family, index)
			if err != nil || !applies {
				return err
			}
			result.routesComplete = result.routesComplete && known
			if known {
				if len(result.routes) == lifecycle.MaxManagementPathRoutes {
					return errManagementPathWire
				}
				result.routes = append(result.routes, row)
			}
			return nil
		}); err != nil {
			return managementPathRows{}, err
		}
	}
	rows := result.routes[:0]
	for _, route := range result.routes {
		if route.Protocol == lifecycle.PathRouteKernel {
			associated, ok := lifecycle.AssociateKernelPathRoute(route, result.addresses)
			if !ok {
				result.routesComplete = false
				continue
			}
			route = associated
		}
		rows = append(rows, route)
	}
	result.routes = rows
	return result, nil
}
