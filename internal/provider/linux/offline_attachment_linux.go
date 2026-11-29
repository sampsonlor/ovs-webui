//go:build linux

package linux

import (
	"context"
	"errors"
	"runtime"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"golang.org/x/sys/unix"
)

// CheckOfflineAttachment refuses existing L3 state before a new system-device
// attachment and before undoing that attachment. It never writes host state.
// This is an additional refusal guard, not physical identity, ownership, or
// management-path migration authority.
func CheckOfflineAttachment(ctx context.Context, name string, index int) error {
	if !neighborInterfaceName(name) || index <= 0 {
		return apitypes.Fail(409, "HOST_DEVICE_UNPROVEN")
	}
	bounded, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	err := checkOfflineAttachment(bounded, name, index)
	if errors.Is(err, errOfflineDependency) {
		return apitypes.Fail(409, "HOST_NETWORK_DEPENDENCY_REQUIRES_SEPARATE_WORKFLOW")
	}
	if err != nil {
		return apitypes.Fail(409, "HOST_NETWORK_DEPENDENCY_UNPROVEN")
	}
	return nil
}

func checkOfflineAttachment(ctx context.Context, name string, index int) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	scope, ok := currentManagementNamespace(name, int32(index))
	if !ok {
		return errOfflineUnproven
	}
	s, err := openTCSocket()
	if err != nil {
		return err
	}
	defer unix.Close(s.fd)
	device := inventory.DeviceRequest{Name: name, IfIndex: index}
	before, err := s.linkAttributes(ctx, device)
	if err != nil {
		return err
	}
	route := neighborRoute{fd: s.fd, sequence: s.sequence, buffer: make([]byte, 64<<10)}
	for round := 0; round < 2; round++ {
		for _, family := range []byte{unix.AF_INET, unix.AF_INET6} {
			if err = route.dump(ctx, unix.RTM_GETADDR, family, func(row []byte) error { return offlineAddressRow(row, family, uint32(index)) }); err != nil {
				return err
			}
			if err = route.dump(ctx, unix.RTM_GETROUTE, family, func(row []byte) error { return offlineRouteRow(row, family, uint32(index)) }); err != nil {
				return err
			}
			if err = route.dump(ctx, unix.RTM_GETRULE, family, func(row []byte) error { return offlineRuleRow(row, family, name) }); err != nil {
				return err
			}
		}
	}
	s.sequence = route.sequence
	after, err := s.linkAttributes(ctx, device)
	last, ok := currentManagementNamespace(name, int32(index))
	if err != nil || !ok || last != scope || !sameManagementPathLink(before, after) || ctx.Err() != nil {
		return errOfflineUnproven
	}
	return nil
}
