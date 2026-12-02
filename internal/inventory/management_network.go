package inventory

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
)

const managementNetworkResourceID = "70269af0-3ca4-4a5b-bdf3-58c401a49b29"

type ManagementNetworkObservation struct {
	ID                 string         `json:"id"`
	State              string         `json:"state"`
	Sequence           string         `json:"sequence"`
	ResourceKind       string         `json:"resource_kind"`
	Source             map[string]any `json:"source"`
	AllowedActions     []string       `json:"allowed_actions"`
	ValidForMS         int64          `json:"valid_for_ms"`
	Reason             string         `json:"reason"`
	InterfaceRef       *apitypes.Ref  `json:"interface_ref,omitempty"`
	InstanceGeneration *string        `json:"instance_generation"`
	LinuxAssociation   string         `json:"linux_association"`
	LinuxObservedAt    *time.Time     `json:"linux_observed_at"`
}

func observationValidityMS(now, observed time.Time) int64 {
	if !captureSampleFresh(now, observed) {
		return 0
	}
	return (FreshFor - now.Sub(observed)).Milliseconds()
}

// ConfigureManagementNetworkObservation admits one exact Interface tuple
// from trusted process startup configuration.
func (s *Service) ConfigureManagementNetworkObservation(value string) error {
	var scope candidate.Binding
	if value != "" {
		parts := strings.SplitN(value, ",", 4)
		if len(parts) != 3 || !apitypes.ManagementID(parts[0]) || !apitypes.UUID(parts[1]) ||
			!apitypes.ManagementID(parts[2]) {
			return apitypes.Fail(422, "INVALID_MANAGEMENT_NETWORK_OBSERVATION_SCOPE")
		}
		scope = candidate.Binding{ManagementID: parts[0], OVSUUID: parts[1], Table: "Interface", Generation: parts[2]}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.managementNetworkScope = scope
	return nil
}

// ObserveManagementNetwork joins exact OVS policy to a pinned Linux device
// cache sample. It neither starts a provider operation nor selects a route.
func (s *Service) ObserveManagementNetwork(ctx context.Context) ManagementNetworkObservation {
	result := ManagementNetworkObservation{
		ID: managementNetworkResourceID, State: "unavailable", Sequence: "0", ResourceKind: "management_network",
		Source: map[string]any{"provider_id": "manager", "authority": "management-network-binding", "observed_at": nil,
			"freshness": "unavailable", "confidence": "unknown"},
		AllowedActions: []string{}, Reason: "MANAGEMENT_NETWORK_OBSERVATION_UNAVAILABLE",
		LinuxAssociation: "unavailable", ValidForMS: FreshFor.Milliseconds(),
	}
	if s == nil || ctx.Err() != nil || !s.mu.TryRLock() {
		return result
	}
	defer s.mu.RUnlock()
	scope := s.managementNetworkScope
	if scope.ManagementID == "" {
		result.State, result.Reason = "unconfigured", "MANAGEMENT_NETWORK_SCOPE_UNCONFIGURED"
		return result
	}
	v, now := s.current, s.now()
	if v == nil || v.observation.Evidence.ObservedAt.IsZero() {
		return result
	}
	if s.failure != "" || !captureSampleFresh(now, v.observation.Evidence.ObservedAt) {
		result.State, result.Reason = "stale", "MANAGEMENT_NETWORK_OVS_OBSERVATION_STALE"
		result.Source["freshness"] = "stale"
		return result
	}
	result.State = "unbound"
	if v.decision.State != "confirmed" || v.decision.Generation != scope.Generation {
		result.Reason = "MANAGEMENT_NETWORK_GENERATION_UNPROVEN"
		return result
	}
	proof, ok := scopedDeviceBinding(v, scope.ManagementID)
	if !ok || proof.ovsUUID != scope.OVSUUID || proof.generation != scope.Generation {
		result.Reason = "MANAGEMENT_NETWORK_INTERFACE_UNPROVEN"
		return result
	}
	result.InterfaceRef = &apitypes.Ref{Kind: "interface", ID: scope.ManagementID}
	result.InstanceGeneration = &scope.Generation
	result.Sequence = strconv.FormatUint(v.sequence, 10)
	result.Source = source(v, "fresh", "management-network-binding")
	result.ValidForMS = observationValidityMS(now, v.observation.Evidence.ObservedAt)
	result.Reason = "MANAGEMENT_NETWORK_LINUX_ASSOCIATION_UNAVAILABLE"
	entry, ok := s.devices.entries[scope.ManagementID]
	if !ok || entry.dirty || entry.proof != proof || entry.linkRevision == 0 || entry.sample.Availability != "known" ||
		entry.sample.IfIndex != proof.request.IfIndex || entry.sample.LinkIdentity == "" {
		return result
	}
	if !captureSampleFresh(now, entry.cachedAt) || !captureSampleFresh(now, entry.sample.ObservedAt) {
		result.State, result.Reason = "stale", "MANAGEMENT_NETWORK_LINUX_ASSOCIATION_STALE"
		result.LinuxAssociation = "stale"
		return result
	}
	at := entry.sample.ObservedAt.UTC()
	result.LinuxAssociation, result.LinuxObservedAt = "observed", &at
	result.ValidForMS = min(result.ValidForMS, observationValidityMS(now, entry.cachedAt), observationValidityMS(now, at))
	result.Reason = "MANAGEMENT_NETWORK_LINK_INCARNATION_UNPROVEN"
	return result
}
