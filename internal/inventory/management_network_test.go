package inventory

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestManagementNetworkUsesOnlyApprovedCurrentAssociation(t *testing.T) {
	f := newDeviceTest(t)
	read := func() ManagementNetworkObservation { return f.service.ObserveManagementNetwork(t.Context()) }
	if observed := read(); observed.State != "unconfigured" || observed.InterfaceRef != nil {
		t.Fatal("the default scope disclosed an interface")
	}
	scope := strings.Join([]string{f.binding.ManagementID, f.binding.UUID, f.decision.Generation}, ",")
	if err := f.service.ConfigureManagementNetworkObservation(scope); err != nil {
		t.Fatal(err)
	}
	if err := f.service.ConfigureManagementNetworkObservation("synthetic-eth0,42,/test/path"); err == nil {
		t.Fatal("a host name, index or path changed the admission")
	}
	var samples atomic.Int32
	fingerprint := Digest("private-synthetic-pinned-sysfs-identity")
	f.service.SetDeviceObserver(deviceObserverFunc(func(_ context.Context, req DeviceRequest) DeviceSample {
		samples.Add(1)
		return DeviceSample{Availability: "known", IfIndex: req.IfIndex, ObservedAt: f.now, LinkIdentity: fingerprint}
	}))
	if pending := read(); pending.State != "unbound" || pending.InterfaceRef == nil || pending.LinuxObservedAt != nil {
		t.Fatal("the OVS-only evidence claimed a Linux association")
	}
	f.service.SampleDevices(t.Context())
	sampleCount := samples.Load()
	known := read()
	if sampleCount != 1 || samples.Load() != sampleCount || known.State != "unbound" ||
		known.Reason != "MANAGEMENT_NETWORK_LINK_INCARNATION_UNPROVEN" || known.InterfaceRef == nil ||
		known.InterfaceRef.ID != f.binding.ManagementID || known.InterfaceRef.Kind != "interface" ||
		known.InstanceGeneration == nil || *known.InstanceGeneration != f.decision.Generation ||
		known.LinuxAssociation != "observed" || known.LinuxObservedAt == nil || !known.LinuxObservedAt.Equal(f.now) ||
		known.AllowedActions == nil || len(known.AllowedActions) != 0 {
		t.Fatal("the exact pair did not expose a read-only sampled association")
	}
	raw, err := json.Marshal(known)
	if err != nil {
		t.Fatal(err)
	}
	for _, suppressed := range []string{fingerprint, f.binding.UUID, "synthetic-1", "synthetic-2", "ifindex", "routes", "addresses", "peer"} {
		if strings.Contains(string(raw), suppressed) {
			t.Fatal("private provider evidence was projected")
		}
	}
	f.service.HandleDeviceLinkEvents(DeviceLinkEvents{Lost: true})
	if lost := read(); lost.LinuxAssociation != "unavailable" || lost.LinuxObservedAt != nil || samples.Load() != sampleCount {
		t.Fatal("cache invalidation did not remove Linux evidence without a provider call")
	}
}

func TestManagementNetworkDoesNotRebindOrRecoverAStaleSample(t *testing.T) {
	f := newDeviceTest(t)
	scope := []string{f.binding.ManagementID, f.binding.UUID, f.decision.Generation}
	configure := func(value []string) {
		t.Helper()
		if err := f.service.ConfigureManagementNetworkObservation(strings.Join(value, ",")); err != nil {
			t.Fatal(err)
		}
	}
	read := func() ManagementNetworkObservation { return f.service.ObserveManagementNetwork(t.Context()) }
	for _, axis := range []int{0, 1, 2} {
		changed := slices.Clone(scope)
		changed[axis] = repository.NewID()
		configure(changed)
		got := read()
		if got.State != "unbound" || got.InterfaceRef != nil || got.InstanceGeneration != nil {
			t.Fatal("a changed admission tuple returned the current interface")
		}
	}
	configure(scope)
	f.service.SetDeviceObserver(deviceObserverFunc(func(_ context.Context, req DeviceRequest) DeviceSample {
		return DeviceSample{Availability: "known", IfIndex: req.IfIndex, ObservedAt: f.now.Add(-FreshFor - time.Second), LinkIdentity: "test"}
	}))
	f.service.SampleDevices(t.Context())
	if stale := read(); stale.State != "stale" || stale.LinuxAssociation != "stale" || stale.LinuxObservedAt != nil {
		t.Fatal("a stale Linux sample was allowed to describe the current link")
	}
	addEventTestDevice(f, "scope-duplicate", 7)
	if ambiguous := read(); ambiguous.State != "unbound" || ambiguous.InterfaceRef != nil {
		t.Fatal("an ambiguous exact index disclosed the former binding")
	}
	f.now = f.now.Add(FreshFor + time.Second)
	if stale := read(); stale.State != "stale" || stale.InterfaceRef != nil || stale.InstanceGeneration != nil {
		t.Fatal("stale inventory preserved a resource reference")
	}
}

func TestManagementNetworkLifetimeUsesTheOldestObservation(t *testing.T) {
	for _, evidence := range []string{"ovs", "linux"} {
		t.Run(evidence, func(t *testing.T) {
			f := newDeviceTest(t)
			scope := strings.Join([]string{f.binding.ManagementID, f.binding.UUID, f.decision.Generation}, ",")
			if err := f.service.ConfigureManagementNetworkObservation(scope); err != nil {
				t.Fatal(err)
			}
			f.now = f.now.Add(FreshFor - 100*time.Millisecond)
			sampleTime := f.now
			if evidence == "linux" {
				sampleTime = f.observation.Evidence.ObservedAt
				f.observation.Evidence.ObservedAt = f.now
				f.service.install(f.observation, f.decision)
			}
			f.service.SetDeviceObserver(deviceObserverFunc(func(_ context.Context, req DeviceRequest) DeviceSample {
				return DeviceSample{Availability: "known", IfIndex: req.IfIndex, ObservedAt: sampleTime, LinkIdentity: "current"}
			}))
			f.service.SampleDevices(t.Context())
			observed := f.service.ObserveManagementNetwork(t.Context())
			if observed.LinuxAssociation != "observed" || observed.ValidForMS != 100 {
				t.Fatalf("remaining lifetime did not honor the oldest evidence: %+v", observed)
			}
			f.now = f.now.Add(101 * time.Millisecond)
			expired := f.service.ObserveManagementNetwork(t.Context())
			if expired.State != "stale" || expired.LinuxObservedAt != nil {
				t.Fatalf("expired evidence still described a Linux link: %+v", expired)
			}
		})
	}
}
