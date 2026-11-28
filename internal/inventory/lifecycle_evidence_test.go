package inventory

import (
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

func TestLifecycleOVSDBEvidenceUsesCurrentConfirmedMonitor(t *testing.T) {
	now := time.Now().UTC()
	generation := "00000000-0000-4000-8000-000000000072"
	observed := Evidence{
		ObservedAt: now, Continuous: true,
		Database: "Open_vSwitch", Root: "00000000-0000-4000-8000-000000000039", Schema: strings.Repeat("a", 64),
		Boot: "00000000-0000-4000-8000-000000000021", Peer: "51:12192",
	}
	newService := func() *Service {
		return &Service{now: func() time.Time { return now }, current: &view{
			observation: Observation{Schema: Schema{Name: observed.Database, Digest: observed.Schema}, Evidence: observed},
			decision:    Decision{Generation: generation, State: "confirmed", Evidence: observed},
		}}
	}
	service := newService()
	row := service.ReadLifecycleOVSDB()
	if row.State != lifecycle.ProofVerified || row.SchemaSHA256 != observed.Schema || row.GenerationID != generation ||
		row.RootUUID != observed.Root || row.ObservedAt != now ||
		row.ProcessIdentity != runtimehost.OVSDBProcessIdentity(observed.Boot, observed.Peer) {
		t.Fatalf("confirmed monitor evidence was not retained: %+v", row)
	}
	for _, tt := range []struct {
		name         string
		breakBinding func(*Service)
	}{
		{"daemon unavailable", func(s *Service) { s.Unavailable("OVSDB_UNAVAILABLE") }},
		{"first reconnect publish", func(s *Service) { s.current.observation.Evidence.Continuous = false }},
		{"pending generation", func(s *Service) { s.current.decision.State = "reconciliation-required" }},
		{"provider schema disagrees", func(s *Service) { s.current.observation.Schema.Digest = strings.Repeat("b", 64) }},
		{"accepted schema disagrees", func(s *Service) { s.current.decision.Evidence.Schema = strings.Repeat("b", 64) }},
		{"accepted peer disagrees", func(s *Service) { s.current.decision.Evidence.Peer = "55:123" }},
		{"sample too old", func(s *Service) { s.now = func() time.Time { return now.Add(lifecycle.ObservationTTL + time.Second) } }},
		{"sample in future", func(s *Service) { s.now = func() time.Time { return now.Add(-time.Second) } }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newService()
			tt.breakBinding(s)
			got := s.ReadLifecycleOVSDB()
			if got.State != lifecycle.ProofUnknown || got.SchemaSHA256 != "" || got.GenerationID != "" || got.ProcessIdentity != "" {
				t.Fatalf("unavailable monitor returned live proof: %+v", got)
			}
		})
	}
	service.Unavailable("OVSDB_UNAVAILABLE")
	service.failure = "" // Reconciled fresh monitor still identifies the same process.
	if recovered := service.ReadLifecycleOVSDB(); recovered.State != lifecycle.ProofVerified || recovered.MonitorLossEpoch == row.MonitorLossEpoch {
		t.Fatalf("continuity loss was not retained after reconnect: %+v", recovered)
	}
}
