package runtimecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const restoreMaskDirectory = "/etc/systemd/system"

var (
	errRestoreIsolationUnproven = errors.New("RESTORE_SERVICE_EXCLUSION_UNPROVEN")
	errRestoreIsolationChanged  = errors.New("RESTORE_SERVICE_EXCLUSION_CHANGED")
)

// RestoreIsolationError identifies the failed check without exposing unit
// properties, paths or command output.
type RestoreIsolationError struct {
	Scope string
	cause error
}

func (e *RestoreIsolationError) Error() string { return e.cause.Error() }
func (e *RestoreIsolationError) Unwrap() error { return e.cause }

// RestoreIsolationWitness identifies one stable observation of the persistent
// startup exclusion. It is only suitable for an immediate in-process recheck.
type RestoreIsolationWitness struct {
	host    restoreHostProof
	owner   string
	manager restoreUnitProof
	web     restoreUnitProof
}

type restoreFileProof struct {
	device, inode      uint64
	changeSec, changeN int64
}

type restoreNamespaceProof struct {
	device, inode uint64
}

type restoreHostProof struct {
	boot           string
	mount, cgroups restoreNamespaceProof
	busSocket      restoreFileProof
}

type restoreUnitProof struct {
	mask, cgroup                             restoreFileProof
	group                                    string
	invocation                               [16]uint8
	stateChange, exitInactive, enterInactive uint64
}

type restoreIsolationObserver struct {
	bus    *systemdSupervisor
	host   func() (restoreHostProof, bool)
	mask   func(productUnit) (restoreFileProof, bool)
	cgroup func(productUnit, string) (restoreFileProof, bool)
}

func (o restoreIsolationObserver) observe(ctx context.Context) (RestoreIsolationWitness, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	first, failure := o.sample(ctx)
	if failure != "" {
		return RestoreIsolationWitness{}, &RestoreIsolationError{Scope: failure, cause: errRestoreIsolationUnproven}
	}
	second, failure := o.sample(ctx)
	if failure != "" {
		return RestoreIsolationWitness{}, &RestoreIsolationError{Scope: failure, cause: errRestoreIsolationChanged}
	}
	if first != second {
		return RestoreIsolationWitness{}, &RestoreIsolationError{Scope: "observation_changed", cause: errRestoreIsolationChanged}
	}
	return first, nil
}

func (o restoreIsolationObserver) recheck(ctx context.Context, prior RestoreIsolationWitness) error {
	if prior == (RestoreIsolationWitness{}) {
		return errRestoreIsolationUnproven
	}
	current, err := o.observe(ctx)
	if err != nil {
		return err
	}
	if current != prior {
		return errRestoreIsolationChanged
	}
	return nil
}

func (o restoreIsolationObserver) sample(ctx context.Context) (RestoreIsolationWitness, string) {
	var result RestoreIsolationWitness
	if ctx.Err() != nil {
		return result, "canceled"
	}
	host, ok := o.host()
	if !ok {
		return result, "host"
	}
	owner, err := o.bus.managerOwner(ctx)
	if err != nil {
		return result, "systemd_manager"
	}
	manager, _ := resolveUnit(TargetManager)
	web, _ := resolveUnit(TargetWeb)
	managerProof, failure := o.sampleUnit(ctx, owner, manager)
	if failure != "" {
		return result, "manager_" + failure
	}
	webProof, failure := o.sampleUnit(ctx, owner, web)
	if failure != "" {
		return result, "web_" + failure
	}
	latest, hostOK := o.host()
	if ctx.Err() != nil {
		return result, "canceled"
	}
	if !hostOK || host != latest {
		return result, "host_changed"
	}
	return RestoreIsolationWitness{host: host, owner: owner, manager: managerProof, web: webProof}, ""
}

func (o restoreIsolationObserver) sampleUnit(ctx context.Context, owner string, unit productUnit) (restoreUnitProof, string) {
	var proof restoreUnitProof
	var state string
	var properties, service busProperties
	mask, ok := o.mask(unit)
	if !ok {
		return proof, "mask_file"
	}
	// Read the exact object path. PID 1 can resolve it from disk when the
	// masked unit has not been referenced since boot. The property calls
	// do not queue a job, and the reply must still name the canonical unit.
	if !o.bus.get(ctx, &state, "s", owner, managerPath, managerIface, "GetUnitFileState", "s", unit.name) || state != "masked" {
		return proof, "mask_state"
	}
	if !o.bus.get(ctx, &properties, "a{sv}", owner, unit.path, propertyIface, "GetAll", "s", unitIface) ||
		!o.bus.get(ctx, &service, "a{sv}", owner, unit.path, propertyIface, "GetAll", "s", serviceIface) {
		return proof, "unit_properties"
	}
	proof, failure := stoppedMaskedUnit(properties, service, unit)
	if failure != "" {
		return proof, failure
	}
	group, empty := o.cgroup(unit, proof.group)
	if !empty {
		return proof, "cgroup"
	}
	latestMask, maskOK := o.mask(unit)
	if !maskOK || mask != latestMask {
		return proof, "mask_changed"
	}
	proof.mask, proof.cgroup = mask, group
	return proof, ""
}

func stoppedMaskedUnit(p, service busProperties, unit productUnit) (restoreUnitProof, string) {
	var proof restoreUnitProof
	var names, dropIns []string
	var invocation []uint8
	var job []json.RawMessage
	var mainPID, controlPID uint32
	if p.str("Id") != unit.name || p.str("LoadState") != "masked" || p.str("UnitFileState") != "masked" ||
		p.str("FragmentPath") != restoreMaskDirectory+"/"+unit.name || p.str("ActiveState") != "inactive" || p.str("SubState") != "dead" {
		return proof, "unit_state"
	}
	if !p.boolIs("NeedDaemonReload", false) || !p.boolIs("Transient", false) ||
		!p.read("Names", "as", &names) || !slices.Equal(names, []string{unit.name}) ||
		!p.read("DropInPaths", "as", &dropIns) || len(dropIns) != 0 {
		return proof, "unit_identity"
	}
	// systemd encodes a null InvocationID as an empty byte array. This is
	// valid for a cold masked unit after reboot. Preserve a previous
	// invocation ID when one is available so an intervening start is visible.
	if !p.read("InvocationID", "ay", &invocation) || len(invocation) != 0 && len(invocation) != len(proof.invocation) ||
		!p.read("StateChangeTimestampMonotonic", "t", &proof.stateChange) ||
		!p.read("InactiveExitTimestampMonotonic", "t", &proof.exitInactive) ||
		!p.read("InactiveEnterTimestampMonotonic", "t", &proof.enterInactive) {
		return proof, "unit_incarnation"
	}
	if !service.read("MainPID", "u", &mainPID) || mainPID != 0 ||
		!service.read("ControlPID", "u", &controlPID) || controlPID != 0 ||
		!service.read("ControlGroup", "s", &proof.group) || proof.group != "" && proof.group != restoreCgroup(unit) {
		return proof, "unit_processes"
	}
	if !p.read("Job", "(uo)", &job) {
		return proof, "unit_job"
	}
	if pending, valid := pendingJob(job); pending || !valid {
		return proof, "unit_job"
	}
	copy(proof.invocation[:], invocation)
	return proof, ""
}

func restoreCgroup(unit productUnit) string { return "/system.slice/" + unit.name }

func emptyRestoreGroupEvents(data string) bool {
	var populated bool
	for _, line := range strings.Split(data, "\n") {
		key, value, _ := strings.Cut(line, " ")
		if key == "populated" {
			if populated || value != "0" {
				return false
			}
			populated = true
		}
	}
	return populated
}
