package lifecycle

import (
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/candidate"
)

func pathEndpoint(name string, index int32, kind LinuxInterfaceKind, prefix string) ManagementEndpointObservation {
	stamp := Proof{State: ProofVerified, ObservedAt: reviewedAt}
	link := KernelInterface{
		Name: name, IfIndex: index, NamespaceInode: 321, BootID: "00000000-0000-4000-8000-000000000090",
		LinkEpoch: uint64(index), Kind: kind,
	}
	binding := candidate.Binding{
		ManagementID: fmt.Sprintf("00000000-0000-4000-8000-%012d", index),
		OVSUUID:      fmt.Sprintf("00000000-0000-4000-8000-%012d", index+100),
		Generation:   fixtureGeneration, Table: "Interface",
	}
	native := "system"
	if kind == OVSInternalInterface {
		native = "internal"
	}
	l3 := ManagementPathSnapshot{
		Proof: stamp, Link: link, IPv4Complete: true, IPv6Complete: true,
		AddressesComplete: true, RoutesComplete: true, Dependencies: DependenciesClear,
		Addresses: []PathAddress{}, Routes: []PathRoute{},
	}
	if prefix != "" {
		p := netip.MustParsePrefix(prefix)
		family := pathFamily(p.Addr())
		address := PathAddress{
			Family: family, IfIndex: index, Prefix: p, Scope: PathScopeGlobal, Flags: PathAddressPermanent,
			PreferredLifetime: AddressLifetimeForever, ValidLifetime: AddressLifetimeForever,
			LocalStatic: true, AttributesComplete: true,
		}
		if family == PathIPv4 {
			address.Label = name
		}
		base := PathRoute{
			Family: family, IfIndex: index, PreferredSource: p.Addr(), Protocol: PathRouteKernel,
			NextHops: 1, GeneratedFrom: p, AttributesComplete: true,
		}
		local, connected := base, base
		local.Table, local.Kind, local.Scope = PathTableLocal, PathRouteLocal, PathScopeHost
		local.Destination = netip.PrefixFrom(p.Addr(), p.Addr().BitLen())
		connected.Table, connected.Kind, connected.Scope = PathTableMain, PathRouteUnicast, PathScopeLink
		connected.Destination = p.Masked()
		l3.Addresses = []PathAddress{address}
		l3.Routes = []PathRoute{local, connected}
	}
	return ManagementEndpointObservation{
		OVS:   OVSManagementInterface{Proof: stamp, Binding: binding, Name: name, IfIndex: index, NativeType: native},
		Linux: LinuxManagementInterface{Proof: stamp, Link: link},
		L3:    l3,
	}
}

func pathFixture() ManagementPathObservations {
	source := pathEndpoint("eth-mgmt0", 7, PhysicalInterface, "192.0.2.9/24")
	source.L3.Addresses[0].Broadcast = netip.MustParseAddr("192.0.2.255")
	source.L3.Addresses[0].PrefixRouteMetric = PathNumber{Present: true, Value: 19}
	source.L3.Routes[1].Priority = source.L3.Addresses[0].PrefixRouteMetric
	broadcast := source.L3.Routes[0]
	broadcast.Destination = netip.MustParsePrefix("192.0.2.255/32")
	broadcast.Kind, broadcast.Scope = PathRouteBroadcast, PathScopeLink
	defaultRoute := PathRoute{
		Family: PathIPv4, IfIndex: source.Linux.Link.IfIndex, Destination: netip.MustParsePrefix("0.0.0.0/0"),
		Gateway: netip.MustParseAddr("192.0.2.1"), PreferredSource: netip.MustParseAddr("192.0.2.9"),
		Table: PathTableMain, Protocol: PathRouteStatic, Kind: PathRouteUnicast, Scope: PathScopeGlobal,
		Priority: PathNumber{Present: true, Value: 27}, MTU: PathNumber{Present: true, Value: 1420},
		MSS: PathNumber{Present: true}, NextHops: 1, AttributesComplete: true,
	}
	source.L3.Routes = append(source.L3.Routes, broadcast, defaultRoute)
	return ManagementPathObservations{
		Generation: fixtureGeneration, SchemaSHA256: episodeDigest(2), Source: source,
		Destination: pathEndpoint("ovs-mgmt0", 12, OVSInternalInterface, "198.51.100.2/24"),
	}
}

func pathApproved(t *testing.T, o ManagementPathObservations, probe string) (ManagementPathReview, ManagementPathIntent, ManagementPathRecovery) {
	t.Helper()
	review, err := ReviewManagementPath(reviewedAt, o)
	if err != nil {
		t.Fatal(err)
	}
	intent := ManagementPathIntent{
		Source: o.Source.OVS.Binding, Destination: o.Destination.OVS.Binding, ExpectedBeforeSHA256: review.BeforeSHA256,
		Addresses: slices.Clone(o.Source.L3.Addresses), Routes: slices.Clone(o.Source.L3.Routes),
		ProbeTarget: netip.MustParseAddrPort(probe), ProbeSource: o.Source.L3.Addresses[0].Prefix.Addr(),
	}
	stamp := Proof{State: ProofVerified, ObservedAt: reviewedAt}
	recovery := ManagementPathRecovery{
		ManagementBackup: ManagementBackupObservation{Proof: stamp, PairID: fixturePair, GenerationID: o.Generation},
		NativeCheckpoint: NativeRecoveryObservation{Proof: stamp, GenerationID: o.Generation, SchemaSHA256: o.SchemaSHA256},
		BeforeImage:      BoundObservation{Proof: stamp, Value: review.BeforeSHA256},
		BaselineProbe: PathProbeObservation{
			Proof: stamp, Link: o.Source.Linux.Link, Endpoint: intent.ProbeTarget, SourceIP: intent.ProbeSource, Reachable: true,
		},
	}
	return review, intent, recovery
}

func TestManagementPathTypedForwardAndCompensation(t *testing.T) {
	o := pathFixture()
	review, intent, recovery := pathApproved(t, o, "192.0.2.90:443")
	slices.Reverse(intent.Routes)
	plan, err := PlanManagementPath(reviewedAt, intent, o, recovery)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.Forward.Before, review.Before) ||
		!reflect.DeepEqual(plan.Compensation.Before, plan.Forward.After) ||
		!reflect.DeepEqual(plan.Compensation.After, plan.Forward.Before) || plan.BackupPairID != fixturePair {
		t.Fatalf("both checkpoint transitions must exactly invert one another: %+v", plan)
	}
	before, after := plan.Forward.Before, plan.Forward.After
	if after.Source.Addresses == nil || after.Source.Routes == nil || len(after.Source.Addresses)+len(after.Source.Routes) != 0 ||
		after.Source.Binding != before.Source.Binding || after.Destination.Binding != before.Destination.Binding {
		t.Fatal("plan did not preserve identities or explicitly empty the source L3 state")
	}
	if plan.Probe.SourceIP != intent.ProbeSource || plan.Probe.Endpoint != intent.ProbeTarget ||
		plan.Probe.Before != before.Source.Link || plan.Probe.After != before.Destination.Link {
		t.Fatalf("probe targets were not bound to checked kernel links: %+v", plan.Probe)
	}
	address := before.Source.Addresses[0]
	address.IfIndex, address.Label = after.Destination.Link.IfIndex, after.Destination.Link.Name
	if !slices.Contains(after.Destination.Addresses, address) ||
		!slices.Contains(after.Destination.Addresses, before.Destination.Addresses[0]) {
		t.Fatal("migration lost a preserved address attribute or an unrelated destination address")
	}
	for _, route := range before.Source.Routes {
		route.IfIndex = after.Destination.Link.IfIndex
		if !slices.Contains(after.Destination.Routes, route) {
			t.Fatalf("moved route attributes changed: %+v", route)
		}
	}
	for _, route := range before.Destination.Routes {
		if !slices.Contains(after.Destination.Routes, route) {
			t.Fatalf("unrelated destination route changed: %+v", route)
		}
	}
	plan.Forward.Before.Source.Addresses[0].Label = "altered"
	plan.Forward.After.Destination.Routes[0].MSS = PathNumber{Present: true, Value: 1}
	if !reflect.DeepEqual(plan.Compensation.After, review.Before) ||
		reflect.DeepEqual(plan.Compensation.Before, plan.Forward.After) || o.Source.L3.Addresses[0].Label != "eth-mgmt0" {
		t.Fatal("plan and compensation retained mutable aliases")
	}
}

func TestManagementPathSupportsProvenStaticIPv6(t *testing.T) {
	o := pathFixture()
	o.Source = pathEndpoint("eth-mgmt0", 7, PhysicalInterface, "fd60:46::2/64")
	_, intent, recovery := pathApproved(t, o, "[fd60:46::10]:443")
	plan, err := PlanManagementPath(reviewedAt, intent, o, recovery)
	if err != nil {
		t.Fatal(err)
	}
	address := o.Source.L3.Addresses[0]
	address.IfIndex = o.Destination.Linux.Link.IfIndex
	if !slices.Contains(plan.Forward.After.Destination.Addresses, address) {
		t.Fatal("the typed IPv6 path did not preserve the static address")
	}
}

func TestManagementPathReviewRequiresCompleteIndependentBindings(t *testing.T) {
	tests := []struct {
		name   string
		change func(*ManagementPathObservations)
		want   error
	}{
		{"generation changed", func(o *ManagementPathObservations) { o.Source.OVS.Binding.Generation = otherGeneration }, ErrManagementPathUnproven},
		{"OVS disagrees with Linux name", func(o *ManagementPathObservations) { o.Destination.OVS.Name = "different" }, ErrManagementPathUnproven},
		{"OVS disagrees with Linux index", func(o *ManagementPathObservations) { o.Source.OVS.IfIndex++ }, ErrManagementPathUnproven},
		{"physical proof is missing", func(o *ManagementPathObservations) { o.Source.Linux.Link.Kind = "virtual" }, ErrManagementPathUnproven},
		{"OVS internal kind is missing", func(o *ManagementPathObservations) { o.Destination.OVS.NativeType = "system" }, ErrManagementPathUnproven},
		{"different namespaces", func(o *ManagementPathObservations) {
			o.Source.Linux.Link.NamespaceInode++
			o.Source.L3.Link = o.Source.Linux.Link
		}, ErrManagementPathUnproven},
		{"old Linux observation", func(o *ManagementPathObservations) { o.Source.Linux.ObservedAt = reviewedAt.Add(-time.Minute) }, ErrManagementPathUnproven},
		{"IPv6 coverage missing", func(o *ManagementPathObservations) { o.Source.L3.IPv6Complete = false }, ErrManagementPathUnproven},
		{"unsupported policy rule", func(o *ManagementPathObservations) { o.Source.L3.Dependencies = DependenciesUnselected }, ErrManagementPathDependencies},
		{"missing versus empty routes", func(o *ManagementPathObservations) { o.Destination.L3.Routes = nil }, ErrManagementPathUnproven},
		{"IPv4 address alias", func(o *ManagementPathObservations) { o.Source.L3.Addresses[0].Label += ":1" }, ErrManagementPathUnsupported},
		{"dynamic IPv4 address", func(o *ManagementPathObservations) { o.Source.L3.Addresses[0].ValidLifetime = 5 }, ErrManagementPathUnsupported},
		{"unclassified route attributes", func(o *ManagementPathObservations) { o.Source.L3.Routes[3].AttributesComplete = false }, ErrManagementPathUnsupported},
		{"unreviewed route table", func(o *ManagementPathObservations) { o.Source.L3.Routes[3].Table = 99 }, ErrManagementPathUnsupported},
		{"unreviewed route family", func(o *ManagementPathObservations) { o.Source.L3.Routes[3].Family = "mpls" }, ErrManagementPathUnsupported},
		{"multipath", func(o *ManagementPathObservations) { o.Source.L3.Routes[3].NextHops = 2 }, ErrManagementPathUnsupported},
		{"shared nexthop", func(o *ManagementPathObservations) { o.Source.L3.Routes[3].UsesNexthopObject = true }, ErrManagementPathUnsupported},
		{"unreviewed source selector", func(o *ManagementPathObservations) {
			o.Source.L3.Routes[3].SourceSelector = netip.MustParsePrefix("192.0.2.0/24")
		}, ErrManagementPathUnsupported},
		{"missing connected route", func(o *ManagementPathObservations) { o.Source.L3.Routes = slices.Delete(o.Source.L3.Routes, 1, 2) }, ErrManagementPathDependencies},
		{"unreviewed generated route override", func(o *ManagementPathObservations) {
			o.Source.L3.Routes[1].MTU = PathNumber{Present: true, Value: 1400}
		}, ErrManagementPathDependencies},
		{"unexplained connected metric", func(o *ManagementPathObservations) {
			o.Source.L3.Routes[1].Priority.Value++
		}, ErrManagementPathDependencies},
		{"unreviewed gateway", func(o *ManagementPathObservations) {
			o.Source.L3.Routes[3].Gateway = netip.MustParseAddr("203.0.113.1")
		}, ErrManagementPathDependencies},
		{"overlapping destination subnet", func(o *ManagementPathObservations) {
			o.Destination = pathEndpoint("ovs-mgmt0", 12, OVSInternalInterface, "192.0.2.12/24")
		}, ErrManagementPathDependencies},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			o := pathFixture()
			test.change(&o)
			if _, err := ReviewManagementPath(reviewedAt, o); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
}

func TestManagementPathRechecksReviewCoverageRecoveryAndProbe(t *testing.T) {
	tests := []struct {
		name   string
		change func(*ManagementPathObservations, *ManagementPathIntent, *ManagementPathRecovery)
		want   error
	}{
		{"native route changed after approval", func(o *ManagementPathObservations, _ *ManagementPathIntent, _ *ManagementPathRecovery) {
			o.Source.L3.Routes[3].Priority.Value++
		}, ErrManagementPathReviewChanged},
		{"kernel index reused", func(o *ManagementPathObservations, _ *ManagementPathIntent, _ *ManagementPathRecovery) {
			o.Destination.Linux.Link.LinkEpoch++
			o.Destination.L3.Link = o.Destination.Linux.Link
		}, ErrManagementPathReviewChanged},
		{"operator missed a configured route", func(_ *ManagementPathObservations, i *ManagementPathIntent, _ *ManagementPathRecovery) {
			i.Routes = i.Routes[:3]
		}, ErrManagementPathDependencies},
		{"binding superseded", func(_ *ManagementPathObservations, i *ManagementPathIntent, _ *ManagementPathRecovery) {
			i.Source.OVSUUID = fixturePair
		}, ErrManagementPathReviewChanged},
		{"pair scoped to another generation", func(_ *ManagementPathObservations, _ *ManagementPathIntent, r *ManagementPathRecovery) {
			r.ManagementBackup.GenerationID = otherGeneration
		}, ErrManagementPathRecovery},
		{"native checkpoint wrong schema", func(_ *ManagementPathObservations, _ *ManagementPathIntent, r *ManagementPathRecovery) {
			r.NativeCheckpoint.SchemaSHA256 = episodeDigest(1)
		}, ErrManagementPathRecovery},
		{"missing durable before image", func(_ *ManagementPathObservations, _ *ManagementPathIntent, r *ManagementPathRecovery) {
			r.BeforeImage.Value = strings.Repeat("a", 64)
		}, ErrManagementPathRecovery},
		{"unreachable baseline", func(_ *ManagementPathObservations, _ *ManagementPathIntent, r *ManagementPathRecovery) {
			r.BaselineProbe.Reachable = false
		}, ErrManagementPathReachability},
		{"baseline another probe target", func(_ *ManagementPathObservations, _ *ManagementPathIntent, r *ManagementPathRecovery) {
			r.BaselineProbe.Endpoint = netip.MustParseAddrPort("192.0.2.89:443")
		}, ErrManagementPathReachability},
		{"probe source is not moving", func(_ *ManagementPathObservations, i *ManagementPathIntent, r *ManagementPathRecovery) {
			i.ProbeSource = netip.MustParseAddr("192.0.2.8")
			r.BaselineProbe.SourceIP = i.ProbeSource
		}, ErrManagementPathReachability},
		{"probe traversed a different link", func(_ *ManagementPathObservations, _ *ManagementPathIntent, r *ManagementPathRecovery) {
			r.BaselineProbe.Link.IfIndex++
		}, ErrManagementPathReachability},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			o := pathFixture()
			_, intent, recovery := pathApproved(t, o, "192.0.2.90:443")
			test.change(&o, &intent, &recovery)
			if proposal, err := PlanManagementPath(reviewedAt, intent, o, recovery); !errors.Is(err, test.want) ||
				!reflect.DeepEqual(proposal, ManagementPathPlan{}) {
				t.Fatalf("unexpected result %+v and error %v, want zero plan and %v", proposal, err, test.want)
			}
		})
	}
}

func TestManagementPathReviewCanonicalAcrossDumpOrder(t *testing.T) {
	o := pathFixture()
	first, _, _ := pathApproved(t, o, "192.0.2.90:443")
	slices.Reverse(o.Source.L3.Routes)
	o.Source.L3.ObservedAt = o.Source.L3.ObservedAt.Add(time.Second)
	second, err := ReviewManagementPath(reviewedAt.Add(time.Second), o)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("same canonical before-image changed: %v", err)
	}
}
