package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
)

var (
	ErrManagementPathUnproven      = errors.New("MANAGEMENT_PATH_UNPROVEN")
	ErrManagementPathUnsupported   = errors.New("MANAGEMENT_PATH_L3_UNSUPPORTED")
	ErrManagementPathDependencies  = errors.New("MANAGEMENT_PATH_DEPENDENCIES_UNREVIEWED")
	ErrManagementPathReviewChanged = errors.New("MANAGEMENT_PATH_REVIEW_CHANGED")
	ErrManagementPathRecovery      = errors.New("MANAGEMENT_PATH_RECOVERY_UNPROVEN")
	ErrManagementPathReachability  = errors.New("MANAGEMENT_PATH_REACHABILITY_UNPROVEN")
)

type LinuxInterfaceKind string

const (
	PhysicalInterface    LinuxInterfaceKind = "physical"
	OVSInternalInterface LinuxInterfaceKind = "ovs-internal"
)

// KernelInterface is a read-side association witness. The observer must use
// a stable link epoch within the named boot and network namespace.
type KernelInterface struct {
	Name           string
	IfIndex        int32
	NamespaceInode uint64
	BootID         string
	LinkEpoch      uint64
	Kind           LinuxInterfaceKind
}

type OVSManagementInterface struct {
	Proof
	Binding    candidate.Binding
	Name       string
	IfIndex    int32
	NativeType string
}

type LinuxManagementInterface struct {
	Proof
	Link KernelInterface
}

type DependencyCoverage string

const (
	DependenciesClear      DependencyCoverage = "proven-clear"
	DependenciesUnselected DependencyCoverage = "unselected-dependencies"
)

// The provider proves both families were checked, even when one is empty.
// DependenciesClear covers routing rules, competing routes and owners,
// including other Interfaces whose state could affect either endpoint.
type ManagementPathSnapshot struct {
	Proof
	Link              KernelInterface
	IPv4Complete      bool
	IPv6Complete      bool
	AddressesComplete bool
	RoutesComplete    bool
	Dependencies      DependencyCoverage
	Addresses         []PathAddress
	Routes            []PathRoute
}

type ManagementEndpointObservation struct {
	OVS   OVSManagementInterface
	Linux LinuxManagementInterface
	L3    ManagementPathSnapshot
}

type ManagementPathObservations struct {
	Generation, SchemaSHA256 string
	Source, Destination      ManagementEndpointObservation
}

type ManagementEndpointImage struct {
	Binding   candidate.Binding
	Link      KernelInterface
	Addresses []PathAddress
	Routes    []PathRoute
}

type ManagementPathImage struct {
	Source, Destination ManagementEndpointImage
}

type ManagementPathReview struct {
	Generation, SchemaSHA256 string
	BeforeSHA256             string
	Before                   ManagementPathImage
}

// A review chooses the complete source address/route set by exact attributes.
// Kernel-derived route rows are reviewed dependencies of address changes.
type ManagementPathIntent struct {
	Source, Destination  candidate.Binding
	ExpectedBeforeSHA256 string
	Addresses            []PathAddress
	Routes               []PathRoute
	ProbeTarget          netip.AddrPort
	ProbeSource          netip.Addr
}

type ManagementPathRecovery struct {
	ManagementBackup ManagementBackupObservation
	NativeCheckpoint NativeRecoveryObservation
	// This witness covers the persisted exact Linux/OVS before-images, not an
	// attempt to restore the manager's live SQLite files during compensation.
	BeforeImage BoundObservation
	// The provider checks a root-configured TCP target over the intact source.
	BaselineProbe PathProbeObservation
}

type PathProbeObservation struct {
	Proof
	Link      KernelInterface
	Endpoint  netip.AddrPort
	SourceIP  netip.Addr
	Reachable bool
}

type ManagementPathTransition struct {
	Before, After ManagementPathImage
}

type ManagementPathProbePlan struct {
	Endpoint      netip.AddrPort
	SourceIP      netip.Addr
	Before, After KernelInterface
}

// A proposal supplies complete states for the Safe Apply journal. The future
// providers must observe and compare each staged transition, recheck binding
// and path, and prove compensation. The two before/after states do not order
// native operations or promise that OVSDB and rtnetlink can commit together.
type ManagementPathPlan struct {
	Generation, SchemaSHA256 string
	BeforeSHA256             string
	BackupPairID             string
	Forward, Compensation    ManagementPathTransition
	Probe                    ManagementPathProbePlan
}

var pathInterfaceName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$`)

const managementPathReviewFormat = "ovs-management-path-v1"

func ReviewManagementPath(now time.Time, o ManagementPathObservations) (ManagementPathReview, error) {
	if !generationID.MatchString(o.Generation) || !digest(o.SchemaSHA256) {
		return ManagementPathReview{}, ErrManagementPathUnproven
	}
	source, err := endpointImage(now, o.Generation, o.Source, PhysicalInterface)
	if err != nil {
		return ManagementPathReview{}, err
	}
	destination, err := endpointImage(now, o.Generation, o.Destination, OVSInternalInterface)
	if err != nil {
		return ManagementPathReview{}, err
	}
	if source.Binding.ManagementID == destination.Binding.ManagementID || source.Binding.OVSUUID == destination.Binding.OVSUUID ||
		source.Link.Name == destination.Link.Name || source.Link.IfIndex == destination.Link.IfIndex ||
		source.Link.BootID != destination.Link.BootID || source.Link.NamespaceInode != destination.Link.NamespaceInode {
		return ManagementPathReview{}, ErrManagementPathUnproven
	}
	if len(source.Addresses) == 0 || !disjointPathImages(source, destination) {
		return ManagementPathReview{}, ErrManagementPathDependencies
	}
	review := ManagementPathReview{
		Generation: o.Generation, SchemaSHA256: o.SchemaSHA256,
		Before: ManagementPathImage{Source: source, Destination: destination},
	}
	data, err := json.Marshal(struct {
		Format, Generation, SchemaSHA256 string
		Before                           ManagementPathImage
	}{managementPathReviewFormat, review.Generation, review.SchemaSHA256, review.Before})
	if err != nil {
		return ManagementPathReview{}, ErrManagementPathUnproven
	}
	sum := sha256.Sum256(data)
	review.BeforeSHA256 = hex.EncodeToString(sum[:])
	return review, nil
}

func PlanManagementPath(now time.Time, intent ManagementPathIntent, observations ManagementPathObservations, recovery ManagementPathRecovery) (ManagementPathPlan, error) {
	review, err := ReviewManagementPath(now, observations)
	if err != nil {
		return ManagementPathPlan{}, err
	}
	before := review.Before
	if intent.Source != before.Source.Binding || intent.Destination != before.Destination.Binding ||
		intent.ExpectedBeforeSHA256 != review.BeforeSHA256 {
		return ManagementPathPlan{}, ErrManagementPathReviewChanged
	}
	addresses, routes, err := normalizePathRows(before.Source.Link, intent.Addresses, intent.Routes)
	if err != nil || !slices.Equal(addresses, before.Source.Addresses) || !slices.Equal(routes, before.Source.Routes) {
		return ManagementPathPlan{}, ErrManagementPathDependencies
	}
	if matchManagementBackup(now, recovery.ManagementBackup, review.Generation) != ProofVerified ||
		matchNativeRecovery(now, recovery.NativeCheckpoint, review.Generation, review.SchemaSHA256) != ProofVerified ||
		matchDigest(now, recovery.BeforeImage, review.BeforeSHA256) != ProofVerified {
		return ManagementPathPlan{}, ErrManagementPathRecovery
	}
	if !validPathProbe(now, intent, before.Source, recovery.BaselineProbe) {
		return ManagementPathPlan{}, ErrManagementPathReachability
	}

	after := clonePathImage(before)
	after.Source.Addresses, after.Source.Routes = []PathAddress{}, []PathRoute{}
	for _, address := range before.Source.Addresses {
		address.IfIndex = after.Destination.Link.IfIndex
		if address.Label != "" {
			address.Label = after.Destination.Link.Name
		}
		after.Destination.Addresses = append(after.Destination.Addresses, address)
	}
	for _, route := range before.Source.Routes {
		route.IfIndex = after.Destination.Link.IfIndex
		after.Destination.Routes = append(after.Destination.Routes, route)
	}
	after.Destination.Addresses, after.Destination.Routes, err = normalizePathRows(after.Destination.Link, after.Destination.Addresses, after.Destination.Routes)
	if err != nil {
		return ManagementPathPlan{}, err
	}
	return ManagementPathPlan{
		Generation: review.Generation, SchemaSHA256: review.SchemaSHA256, BeforeSHA256: review.BeforeSHA256,
		BackupPairID: recovery.ManagementBackup.PairID,
		Forward:      ManagementPathTransition{Before: before, After: after},
		Compensation: ManagementPathTransition{Before: clonePathImage(after), After: clonePathImage(before)},
		Probe: ManagementPathProbePlan{Endpoint: intent.ProbeTarget, SourceIP: intent.ProbeSource,
			Before: before.Source.Link, After: before.Destination.Link},
	}, nil
}

func validPathProbe(now time.Time, intent ManagementPathIntent, source ManagementEndpointImage, probe PathProbeObservation) bool {
	if !intent.ProbeTarget.IsValid() || intent.ProbeTarget.Port() == 0 || !globalAddress(intent.ProbeTarget.Addr()) ||
		!globalAddress(intent.ProbeSource) || pathFamily(intent.ProbeSource) != pathFamily(intent.ProbeTarget.Addr()) ||
		intent.ProbeSource == intent.ProbeTarget.Addr() || probe.Proof.at(now) != ProofVerified || !probe.Reachable ||
		probe.Endpoint != intent.ProbeTarget || probe.SourceIP != intent.ProbeSource || probe.Link != source.Link {
		return false
	}
	return slices.ContainsFunc(source.Addresses, func(address PathAddress) bool {
		return address.Prefix.Addr() == intent.ProbeSource
	})
}

func endpointImage(now time.Time, generation string, o ManagementEndpointObservation, kind LinuxInterfaceKind) (ManagementEndpointImage, error) {
	link, binding := o.Linux.Link, o.OVS.Binding
	if o.OVS.Proof.at(now) != ProofVerified || o.Linux.Proof.at(now) != ProofVerified ||
		o.L3.Proof.at(now) != ProofVerified || !o.L3.IPv4Complete || !o.L3.IPv6Complete ||
		!o.L3.AddressesComplete || !o.L3.RoutesComplete || o.L3.Link != link ||
		binding.Table != "Interface" || binding.Generation != generation ||
		!apitypes.ManagementID(binding.ManagementID) || !apitypes.UUID(binding.OVSUUID) ||
		o.OVS.Name != link.Name || o.OVS.IfIndex != link.IfIndex || link.Kind != kind ||
		!pathInterfaceName.MatchString(link.Name) || link.Name == "lo" || link.IfIndex <= 0 ||
		link.NamespaceInode == 0 || !apitypes.UUID(link.BootID) || link.LinkEpoch == 0 ||
		!matchesNativeInterfaceKind(o.OVS.NativeType, kind) {
		return ManagementEndpointImage{}, ErrManagementPathUnproven
	}
	if o.L3.Dependencies == DependenciesUnselected {
		return ManagementEndpointImage{}, ErrManagementPathDependencies
	}
	if o.L3.Dependencies != DependenciesClear {
		return ManagementEndpointImage{}, ErrManagementPathUnproven
	}
	addresses, routes, err := normalizePathRows(link, o.L3.Addresses, o.L3.Routes)
	if err != nil {
		return ManagementEndpointImage{}, err
	}
	return ManagementEndpointImage{Binding: binding, Link: link, Addresses: addresses, Routes: routes}, nil
}

func matchesNativeInterfaceKind(nativeType string, kind LinuxInterfaceKind) bool {
	if kind == PhysicalInterface {
		return nativeType == "system" || nativeType == ""
	}
	return kind == OVSInternalInterface && nativeType == "internal"
}

func clonePathImage(image ManagementPathImage) ManagementPathImage {
	image.Source.Addresses = slices.Clone(image.Source.Addresses)
	image.Source.Routes = slices.Clone(image.Source.Routes)
	image.Destination.Addresses = slices.Clone(image.Destination.Addresses)
	image.Destination.Routes = slices.Clone(image.Destination.Routes)
	return image
}
