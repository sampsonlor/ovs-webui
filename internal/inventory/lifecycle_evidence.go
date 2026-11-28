package inventory

import (
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

// ReadLifecycleOVSDB returns manager-private evidence from the same atomic
// confirmed monitor view as inventory. A disconnected or unreconciled view
// cannot supply proof even while ordinary reads can display a stale schema.
func (s *Service) ReadLifecycleOVSDB() lifecycle.OVSDBObservation {
	unknown := lifecycle.OVSDBObservation{Proof: lifecycle.Proof{State: lifecycle.ProofUnknown}}
	if s == nil {
		return unknown
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	current := s.current
	if current == nil || s.failure != "" || current.decision.State != "confirmed" || current.decision.PendingDigest != "" {
		return unknown
	}
	monitor, accepted := current.observation.Evidence, current.decision.Evidence
	age := s.now().Sub(monitor.ObservedAt)
	if !monitor.Continuous || monitor.ObservedAt.IsZero() || age < 0 || age > lifecycle.ObservationTTL ||
		monitor.Database != "Open_vSwitch" || current.observation.Schema.Name != monitor.Database ||
		monitor.Schema == "" || monitor.Schema != current.observation.Schema.Digest || monitor.Schema != accepted.Schema ||
		monitor.Peer != accepted.Peer || monitor.Boot != accepted.Boot || monitor.Root != accepted.Root ||
		!apitypes.UUID(monitor.Root) || !apitypes.UUID(current.decision.Generation) {
		return unknown
	}
	process := runtimehost.OVSDBProcessIdentity(monitor.Boot, monitor.Peer)
	if process == "" {
		return unknown
	}
	return lifecycle.OVSDBObservation{
		Proof:        lifecycle.Proof{State: lifecycle.ProofVerified, ObservedAt: monitor.ObservedAt},
		SchemaSHA256: monitor.Schema, GenerationID: current.decision.Generation,
		RootUUID: monitor.Root, ProcessIdentity: process,
		// Unavailable advances this epoch whenever a shared observation source
		// is lost. The epoch detects disconnect/reconnect during preflight,
		// including when the same daemon recovers before the second probe.
		MonitorLossEpoch: s.statisticsEpoch,
	}
}
