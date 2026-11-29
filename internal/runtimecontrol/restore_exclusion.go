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

type restoreHostProof struct {
	boot                      string
	mount, cgroups, busSocket restoreFileProof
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
	first, ok := o.sample(ctx)
	if !ok {
		return RestoreIsolationWitness{}, errRestoreIsolationUnproven
	}
	second, ok := o.sample(ctx)
	if !ok || first != second {
		return RestoreIsolationWitness{}, errRestoreIsolationChanged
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

func (o restoreIsolationObserver) sample(ctx context.Context) (RestoreIsolationWitness, bool) {
	var result RestoreIsolationWitness
	if ctx.Err() != nil {
		return result, false
	}
	host, ok := o.host()
	if !ok {
		return result, false
	}
	owner, err := o.bus.managerOwner(ctx)
	if err != nil {
		return result, false
	}
	manager, _ := resolveUnit(TargetManager)
	web, _ := resolveUnit(TargetWeb)
	managerProof, ok := o.sampleUnit(ctx, owner, manager)
	if !ok {
		return result, false
	}
	webProof, ok := o.sampleUnit(ctx, owner, web)
	latest, hostOK := o.host()
	if !ok || !hostOK || host != latest || ctx.Err() != nil {
		return result, false
	}
	return RestoreIsolationWitness{host: host, owner: owner, manager: managerProof, web: webProof}, true
}

func (o restoreIsolationObserver) sampleUnit(ctx context.Context, owner string, unit productUnit) (restoreUnitProof, bool) {
	var proof restoreUnitProof
	var path, state string
	var properties, service busProperties
	mask, ok := o.mask(unit)
	// GetUnit only observes existing units. An unloaded masked unit is unknown;
	// loading it would mutate PID 1's in-memory unit graph.
	if !ok || !o.bus.get(ctx, &path, "o", owner, managerPath, managerIface, "GetUnit", "s", unit.name) || path != unit.path ||
		!o.bus.get(ctx, &state, "s", owner, managerPath, managerIface, "GetUnitFileState", "s", unit.name) || state != "masked" ||
		!o.bus.get(ctx, &properties, "a{sv}", owner, unit.path, propertyIface, "GetAll", "s", unitIface) ||
		!o.bus.get(ctx, &service, "a{sv}", owner, unit.path, propertyIface, "GetAll", "s", serviceIface) {
		return proof, false
	}
	proof, ok = stoppedMaskedUnit(properties, service, unit)
	if !ok {
		return proof, false
	}
	group, empty := o.cgroup(unit, proof.group)
	latestMask, maskOK := o.mask(unit)
	if !empty || !maskOK || mask != latestMask {
		return proof, false
	}
	proof.mask, proof.cgroup = mask, group
	return proof, true
}

func stoppedMaskedUnit(p, service busProperties, unit productUnit) (restoreUnitProof, bool) {
	var proof restoreUnitProof
	var names, dropIns []string
	var invocation []uint8
	var job []json.RawMessage
	var mainPID, controlPID uint32
	if p.str("Id") != unit.name || p.str("LoadState") != "masked" || p.str("UnitFileState") != "masked" ||
		p.str("FragmentPath") != restoreMaskDirectory+"/"+unit.name || p.str("ActiveState") != "inactive" || p.str("SubState") != "dead" ||
		!p.boolIs("NeedDaemonReload", false) || !p.boolIs("Transient", false) ||
		!p.read("Names", "as", &names) || !slices.Equal(names, []string{unit.name}) ||
		!p.read("DropInPaths", "as", &dropIns) || len(dropIns) != 0 ||
		!p.read("Job", "(uo)", &job) || !p.read("InvocationID", "ay", &invocation) || len(invocation) != len(proof.invocation) ||
		!p.read("StateChangeTimestampMonotonic", "t", &proof.stateChange) ||
		!p.read("InactiveExitTimestampMonotonic", "t", &proof.exitInactive) ||
		!p.read("InactiveEnterTimestampMonotonic", "t", &proof.enterInactive) ||
		!service.read("MainPID", "u", &mainPID) || mainPID != 0 ||
		!service.read("ControlPID", "u", &controlPID) || controlPID != 0 ||
		!service.read("ControlGroup", "s", &proof.group) || proof.group != "" && proof.group != restoreCgroup(unit) {
		return proof, false
	}
	pending, valid := pendingJob(job)
	if pending || !valid {
		return proof, false
	}
	copy(proof.invocation[:], invocation)
	return proof, true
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
