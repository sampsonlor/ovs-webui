package inventory

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
)

// DeviceRequest is constructed only from the current native Interface row.
// Public reads cannot supply host paths or a replacement device binding.
type DeviceRequest struct {
	Name    string
	IfIndex int
}
type DeviceField struct {
	Value        any    `json:"value"`
	Availability string `json:"availability"`
	Reason       string `json:"reason"`
}
type DeviceHardwareField struct {
	Value, Availability, Reason, Authority string
	ObservedAt                             time.Time
}
type DeviceHardwareObservation struct {
	PCIFunction, SwitchPort, Connector DeviceHardwareField
}
type DeviceSample struct {
	Availability string
	Reason       string
	ObservedAt   time.Time
	IfIndex      int
	Fields       map[string]DeviceField
	Hardware     *DeviceHardwareObservation
	// Private identifier of the pinned sysfs device object. The current boot
	// and native association are bound separately before it can admit a review.
	LinkIdentity string
}
type DeviceObserver interface {
	Observe(context.Context, DeviceRequest) DeviceSample
}

func (s *Service) SetDeviceObserver(p DeviceObserver) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices.observer = p
	s.devices.session = repository.NewID()
	s.devices.invalidate()
}

func deviceRequest(row Row) (DeviceRequest, bool) {
	typ, typeKnown := row.Values["type"].(string)
	name, nameKnown := row.Values["name"].(string)
	index, err := strconv.ParseInt(textValue(row.Values["ifindex"]), 10, 32)
	return DeviceRequest{Name: name, IfIndex: int(index)}, typeKnown && nameKnown && slices.Contains([]string{"", "system", "internal"}, typ) && err == nil && index > 0
}

func deviceUnavailable(reason string) DeviceSample {
	return DeviceSample{Availability: "unavailable", Reason: reason, Fields: map[string]DeviceField{}}
}

// The OVS snapshot and Linux sample are separate observations. Join them only
// while the association and observation epoch still match the current view.
func (s *Service) readDevice(v *view, b Binding, fresh string, epoch uint64) map[string]any {
	proof, eligible := deviceBinding(v, b.UUID)
	var sample DeviceSample
	if fresh != "fresh" {
		sample = deviceUnavailable("OVS_ASSOCIATION_STALE")
	} else if !eligible {
		sample = deviceUnavailable("OVS_DEVICE_BINDING_UNPROVEN")
	} else {
		sample = s.cachedDevice(proof, epoch)
	}
	confidence, freshness := "unknown", "unavailable"
	var at, index any
	if !sample.ObservedAt.IsZero() {
		at = sample.ObservedAt.UTC()
	}
	now := s.now()
	if sample.Availability == "known" {
		age := now.Sub(sample.ObservedAt)
		if sample.IfIndex != proof.request.IfIndex || sample.ObservedAt.IsZero() || age < 0 || age > FreshFor {
			sample = deviceUnavailable("LINUX_OBSERVATION_EXPIRED")
			at = nil
		} else {
			confidence, freshness, index = "proven", "fresh", sample.IfIndex
		}
	}
	view := map[string]any{
		"availability": sample.Availability, "reason": sample.Reason, "ifindex": index, "fields": maps.Clone(sample.Fields),
		"source": map[string]any{"provider_id": "linux", "authority": "linux-sysfs-observation", "observed_at": at, "freshness": freshness, "confidence": confidence},
	}
	if sample.Hardware != nil && sample.Availability == "known" {
		view["hardware"] = map[string]any{
			"pci_function": hardwareFieldResource(sample.Hardware.PCIFunction, "linux-sysfs-pci", now),
			"switch_port":  hardwareFieldResource(sample.Hardware.SwitchPort, "linux-devlink-port", now),
			"connector":    hardwareFieldResource(sample.Hardware.Connector, "linux-ethtool-linkinfo", now),
		}
	}
	return view
}

func hardwareFieldResource(field DeviceHardwareField, authority string, now time.Time) map[string]any {
	availability, confidence, freshness := "unknown", "unknown", "unavailable"
	reason := "LINUX_HARDWARE_ROLE_UNPROVEN"
	var value, at any
	age := now.Sub(field.ObservedAt)
	if field.Authority == authority && !field.ObservedAt.IsZero() && age >= 0 && age <= FreshFor {
		at, freshness = field.ObservedAt.UTC(), "fresh"
		if field.Reason != "" {
			reason = field.Reason
		}
		if field.Availability == "known" && field.Value != "" {
			value, availability, confidence, reason = field.Value, "known", "proven", ""
		}
	} else if field.Authority == authority && !field.ObservedAt.IsZero() && age > FreshFor {
		freshness, reason = "stale", "LINUX_OBSERVATION_EXPIRED"
	}
	return map[string]any{
		"value": value, "availability": availability, "reason": reason,
		"source": map[string]any{"provider_id": "linux", "authority": authority, "observed_at": at, "freshness": freshness, "confidence": confidence},
	}
}
