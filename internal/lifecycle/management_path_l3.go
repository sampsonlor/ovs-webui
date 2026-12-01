package lifecycle

import (
	"cmp"
	"net/netip"
	"slices"
)

const (
	MaxManagementPathAddresses = 32
	MaxManagementPathRoutes    = 64
	AddressLifetimeForever     = ^uint32(0)
)

type PathFamily string

const (
	PathIPv4 PathFamily = "ipv4"
	PathIPv6 PathFamily = "ipv6"
)

type PathScope string

const (
	PathScopeGlobal PathScope = "global"
	PathScopeLink   PathScope = "link"
	PathScopeHost   PathScope = "host"
)

type PathAddressFlags uint32

const (
	PathAddressPermanent     PathAddressFlags = 0x80
	PathAddressNoPrefixRoute PathAddressFlags = 0x200
)

type PathRouteFlags uint32

const PathRouteOnLink PathRouteFlags = 0x4

type PathRouteTable uint32

const (
	PathTableMain  PathRouteTable = 254
	PathTableLocal PathRouteTable = 255
)

type PathRouteProtocol string

const (
	PathRouteStatic PathRouteProtocol = "static"
	PathRouteKernel PathRouteProtocol = "kernel"
)

type PathRouteKind string

const (
	PathRouteUnicast   PathRouteKind = "unicast"
	PathRouteLocal     PathRouteKind = "local"
	PathRouteBroadcast PathRouteKind = "broadcast"
)

// PathNumber preserves optional native metrics, including a present zero.
type PathNumber struct {
	Present bool
	Value   uint32
}

// PathAddress captures every configurable attribute of the supported static
// address shape. An adapter must decline unrecognized native attributes.
type PathAddress struct {
	Family             PathFamily
	IfIndex            int32
	Prefix             netip.Prefix
	Peer, Broadcast    netip.Addr
	Label              string
	Scope              PathScope
	Flags              PathAddressFlags
	PreferredLifetime  uint32
	ValidLifetime      uint32
	PrefixRouteMetric  PathNumber
	LocalStatic        bool
	AttributesComplete bool
}

// PathRoute records separate configured routes and provable kernel-derived
// rows. GeneratedFrom is a dependency of an address move, not a direct write.
type PathRoute struct {
	Family                   PathFamily
	IfIndex                  int32
	Destination              netip.Prefix
	SourceSelector           netip.Prefix
	Gateway, PreferredSource netip.Addr
	Table                    PathRouteTable
	Protocol                 PathRouteProtocol
	Kind                     PathRouteKind
	Scope                    PathScope
	Flags                    PathRouteFlags
	Priority, MTU, MSS       PathNumber
	TOS                      uint8
	NextHops                 uint8
	UsesNexthopObject        bool
	GeneratedFrom            netip.Prefix
	AttributesComplete       bool
}

func normalizePathRows(link KernelInterface, addresses []PathAddress, routes []PathRoute) ([]PathAddress, []PathRoute, error) {
	if addresses == nil || routes == nil {
		return nil, nil, ErrManagementPathUnproven
	}
	if len(addresses) > MaxManagementPathAddresses || len(routes) > MaxManagementPathRoutes {
		return nil, nil, ErrManagementPathUnsupported
	}
	addresses, routes = slices.Clone(addresses), slices.Clone(routes)
	for i, address := range addresses {
		if !validPathAddress(link, address) {
			return nil, nil, ErrManagementPathUnsupported
		}
		for _, previous := range addresses[:i] {
			if address.Prefix.Overlaps(previous.Prefix) {
				return nil, nil, ErrManagementPathDependencies
			}
		}
	}
	coverage := make(map[netip.Prefix]addressRouteCoverage, len(addresses))
	for _, route := range routes {
		if !validPathRoute(link, route) {
			return nil, nil, ErrManagementPathUnsupported
		}
		if route.Protocol == PathRouteKernel {
			address, found := pathAddressForPrefix(addresses, route.GeneratedFrom)
			if !found || !validGeneratedPathRoute(route, address) {
				return nil, nil, ErrManagementPathDependencies
			}
			item := coverage[address.Prefix]
			item.observe(route, address)
			coverage[address.Prefix] = item
		} else if !routeDependenciesPresent(route, addresses) {
			return nil, nil, ErrManagementPathDependencies
		}
	}
	for _, address := range addresses {
		found := coverage[address.Prefix]
		if !found.local || (!found.connected && needsConnectedRoute(address)) ||
			(address.Broadcast.IsValid() && !found.broadcast) {
			return nil, nil, ErrManagementPathDependencies
		}
	}
	slices.SortFunc(addresses, func(a, b PathAddress) int { return comparePrefixes(a.Prefix, b.Prefix) })
	slices.SortFunc(routes, comparePathRoutes)
	for i := 1; i < len(routes); i++ {
		if comparePathRoutes(routes[i-1], routes[i]) == 0 {
			return nil, nil, ErrManagementPathDependencies
		}
	}
	return addresses, routes, nil
}

func validPathAddress(link KernelInterface, a PathAddress) bool {
	ip := a.Prefix.Addr()
	return a.AttributesComplete && a.LocalStatic && a.IfIndex == link.IfIndex &&
		a.Prefix.IsValid() && globalAddress(ip) && a.Family == pathFamily(ip) &&
		!a.Peer.IsValid() && a.Scope == PathScopeGlobal &&
		(a.Label == "" || a.Label == link.Name) &&
		(!a.Broadcast.IsValid() || a.Family == PathIPv4 && a.Broadcast.Is4() && a.Prefix.Contains(a.Broadcast)) &&
		a.Flags&PathAddressPermanent != 0 && a.Flags & ^(PathAddressPermanent|PathAddressNoPrefixRoute) == 0 &&
		a.ValidLifetime == AddressLifetimeForever && a.PreferredLifetime == AddressLifetimeForever &&
		validPathNumber(a.PrefixRouteMetric)
}

func validPathRoute(link KernelInterface, r PathRoute) bool {
	if !r.AttributesComplete || r.IfIndex != link.IfIndex || r.NextHops != 1 || r.UsesNexthopObject ||
		r.TOS != 0 || r.SourceSelector.IsValid() ||
		!r.Destination.IsValid() || r.Destination != r.Destination.Masked() ||
		r.Family != pathFamily(r.Destination.Addr()) || r.Family == "" ||
		!optionalPathAddress(r.Gateway, r.Family) || !optionalPathAddress(r.PreferredSource, r.Family) ||
		!validPathNumber(r.Priority) || !validPathNumber(r.MTU) || !validPathNumber(r.MSS) {
		return false
	}
	switch r.Protocol {
	case PathRouteStatic:
		return r.Table == PathTableMain && r.Kind == PathRouteUnicast && !r.GeneratedFrom.IsValid() &&
			r.Flags & ^PathRouteOnLink == 0 &&
			(r.Gateway.IsValid() && r.Scope == PathScopeGlobal ||
				!r.Gateway.IsValid() && r.Scope == PathScopeLink && r.Flags == 0)
	case PathRouteKernel:
		return r.GeneratedFrom.IsValid() && !r.Gateway.IsValid() && r.Flags == 0 &&
			(r.Table == PathTableMain || r.Table == PathTableLocal)
	}
	return false
}

func validGeneratedPathRoute(r PathRoute, address PathAddress) bool {
	ip := address.Prefix.Addr()
	if r.Family != address.Family || r.PreferredSource.IsValid() && r.PreferredSource != ip || r.MTU.Present || r.MSS.Present {
		return false
	}
	switch r.Kind {
	case PathRouteLocal:
		return r.Table == PathTableLocal && (r.Scope == PathScopeHost || r.Family == PathIPv6 && r.Scope == PathScopeGlobal) &&
			r.Destination == netip.PrefixFrom(ip, ip.BitLen())
	case PathRouteUnicast:
		return r.Table == PathTableMain && (r.Scope == PathScopeLink || r.Family == PathIPv6 && r.Scope == PathScopeGlobal) &&
			address.Flags&PathAddressNoPrefixRoute == 0 && r.Destination == address.Prefix.Masked() &&
			(address.PrefixRouteMetric.Value == 0 || r.Priority == address.PrefixRouteMetric)
	case PathRouteBroadcast:
		return r.Family == PathIPv4 && r.Table == PathTableLocal && r.Scope == PathScopeLink && r.Destination.Bits() == 32 &&
			(r.Destination.Addr() == address.Broadcast || r.Destination.Addr() == address.Prefix.Masked().Addr())
	}
	return false
}

// AssociateKernelPathRoute correlates a supported kernel-protocol route with
// exactly one observed address. The result is evidence of the row's shape and
// address dependency. It does not establish who created either row.
func AssociateKernelPathRoute(route PathRoute, addresses []PathAddress) (PathRoute, bool) {
	if route.Protocol != PathRouteKernel || route.GeneratedFrom.IsValid() {
		return PathRoute{}, false
	}
	for _, address := range addresses {
		if address.IfIndex != route.IfIndex || !address.AttributesComplete ||
			!validGeneratedPathRoute(route, address) {
			continue
		}
		if route.GeneratedFrom.IsValid() {
			return PathRoute{}, false
		}
		route.GeneratedFrom = address.Prefix
	}
	if !validPathRoute(KernelInterface{IfIndex: route.IfIndex}, route) {
		return PathRoute{}, false
	}
	return route, true
}

type addressRouteCoverage struct{ local, connected, broadcast bool }

func (x *addressRouteCoverage) observe(route PathRoute, address PathAddress) {
	switch route.Kind {
	case PathRouteLocal:
		x.local = true
	case PathRouteUnicast:
		x.connected = true
	case PathRouteBroadcast:
		x.broadcast = x.broadcast || route.Destination.Addr() == address.Broadcast
	}
}

func needsConnectedRoute(address PathAddress) bool {
	return address.Flags&PathAddressNoPrefixRoute == 0 && address.Prefix.Bits() < address.Prefix.Addr().BitLen()
}

func pathAddressForPrefix(addresses []PathAddress, prefix netip.Prefix) (PathAddress, bool) {
	for _, address := range addresses {
		if address.Prefix == prefix {
			return address, true
		}
	}
	return PathAddress{}, false
}

func routeDependenciesPresent(route PathRoute, addresses []PathAddress) bool {
	source := !route.PreferredSource.IsValid()
	reachable := !route.Gateway.IsValid() || route.Flags&PathRouteOnLink != 0
	for _, address := range addresses {
		if address.Prefix.Addr() == route.PreferredSource {
			source = true
		}
		if address.Flags&PathAddressNoPrefixRoute == 0 && address.Prefix.Contains(route.Gateway) {
			reachable = true
		}
	}
	return source && reachable
}

func disjointPathImages(source, destination ManagementEndpointImage) bool {
	for _, a := range source.Addresses {
		for _, b := range destination.Addresses {
			if a.Prefix.Overlaps(b.Prefix) {
				return false
			}
		}
	}
	for _, a := range source.Routes {
		for _, b := range destination.Routes {
			if a.Table == b.Table && a.Destination == b.Destination {
				return false
			}
		}
	}
	return true
}

func comparePrefixes(a, b netip.Prefix) int {
	if order := a.Addr().Compare(b.Addr()); order != 0 {
		return order
	}
	return cmp.Compare(a.Bits(), b.Bits())
}

func comparePathRoutes(a, b PathRoute) int {
	if order := cmp.Compare(a.Table, b.Table); order != 0 {
		return order
	}
	if order := comparePrefixes(a.Destination, b.Destination); order != 0 {
		return order
	}
	if order := cmp.Compare(a.Priority.Value, b.Priority.Value); order != 0 {
		return order
	}
	return cmp.Compare(a.Kind, b.Kind)
}

func pathFamily(a netip.Addr) PathFamily {
	if a.Zone() != "" {
		return ""
	}
	if a.Is4() {
		return PathIPv4
	}
	if a.Is6() && !a.Is4In6() {
		return PathIPv6
	}
	return ""
}

func globalAddress(a netip.Addr) bool {
	return pathFamily(a) != "" && a.IsGlobalUnicast()
}

func optionalPathAddress(a netip.Addr, family PathFamily) bool {
	return !a.IsValid() || globalAddress(a) && pathFamily(a) == family
}

func validPathNumber(number PathNumber) bool {
	return number.Present || number.Value == 0
}
