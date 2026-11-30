package inventory

import (
	"context"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestVLANMigrationReviewRequiresFreshLinuxBindingAndInvalidatesLostEvents(t *testing.T) {
	f := newDeviceTest(t)
	o := f.observation
	o.Evidence.Boot = repository.NewID()
	var bind candidate.Binding
	for id, port := range o.Rows["Port"] {
		port.Values["interfaces"] = []any{f.binding.UUID}
		o.Rows["Port"][id] = port
		bind = candidate.Binding{ManagementID: f.decision.Bindings[Key("Port", id)].ManagementID, OVSUUID: id, Table: "Port", Generation: f.decision.Generation}
	}
	for i, table := range o.Schema.Tables {
		if table.Name != "Port" {
			continue
		}
		for j, c := range table.Columns {
			if c.Name == "vlan_mode" || c.Name == "tag" || c.Name == "trunks" || c.Name == "cvlans" {
				o.Schema.Tables[i].Columns[j].VLANCompatible = true
			}
		}
	}
	f.service.install(o, f.decision)
	if err := f.service.SetLocalVLANPorts([]string{bind.ManagementID}); err != nil {
		t.Fatal(err)
	}
	observer := deviceObserverFunc(func(_ context.Context, target DeviceRequest) DeviceSample {
		return DeviceSample{Availability: "known", ObservedAt: f.now, IfIndex: target.IfIndex,
			LinkIdentity: Digest("pinned synthetic sysfs inode"),
			Fields:       map[string]DeviceField{"pci_address": {Availability: "known", Value: "0000:12:00.1"}}}
	})
	f.service.SetDeviceObserver(observer)
	current := func() *candidate.VLANMigrationTarget {
		t.Helper()
		snapshot, err := f.service.CandidateSnapshot(t.Context(), []candidate.Binding{bind})
		if err != nil {
			t.Fatal(err)
		}
		return snapshot.Ports[bind.ManagementID].VLANMigration
	}
	if current() != nil {
		t.Fatal("OVS row alone proved a physical target")
	}
	f.service.SampleDevices(t.Context())
	first := current()
	if first == nil || first.IfIndex != 7 || first.PCI != "0000:12:00.1" ||
		first.Member.ManagementID != f.binding.ManagementID || first.Bridge.Table != "Bridge" {
		t.Fatalf("incomplete current physical target: %+v", first)
	}
	execution, err := f.service.ExecutionView(t.Context(), []candidate.Binding{bind})
	if err != nil {
		t.Fatal(err)
	}
	executable := execution.Candidate.Ports[bind.ManagementID].VLANMigration
	if executable == nil || *executable != *first {
		t.Fatalf("the native execution snapshot dropped the reviewed device: %+v", executable)
	}
	f.service.SampleDevices(t.Context())
	if again := current(); again == nil || *first != *again {
		t.Fatalf("routine observation changed the review without a relationship or device change: %+v", again)
	}
	f.service.HandleDeviceLinkEvents(DeviceLinkEvents{Lost: true})
	if current() != nil {
		t.Fatal("review survived loss of event continuity")
	}
	f.service.SampleDevices(t.Context())
	renewed := current()
	if renewed == nil || renewed.Revision == first.Revision || renewed.IfIndex != first.IfIndex {
		t.Fatalf("a fresh review resurrected an old epoch for the same ifindex: %+v", renewed)
	}
	f.service.HandleDeviceLinkEvents(DeviceLinkEvents{Indices: []int{first.IfIndex}})
	if current() != nil {
		t.Fatal("review survived a relevant device-change hint")
	}
}
