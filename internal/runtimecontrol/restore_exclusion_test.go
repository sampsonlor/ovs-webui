package runtimecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestRestoreIsolationRequiresBothPersistentExclusions(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*restoreIsolationFixture)
	}{
		{"missing Manager mask", func(f *restoreIsolationFixture) { f.masks[0] = restoreFileProof{} }},
		{"runtime-only Manager mask", func(f *restoreIsolationFixture) { f.states[0] = "masked-runtime" }},
		{"unresolved Web unit", func(f *restoreIsolationFixture) { f.unresolved = true }},
		{"unknown PID 1 bus owner", func(f *restoreIsolationFixture) { f.manager.ownerPID = 2 }},
		{"untrusted host mount", func(f *restoreIsolationFixture) { f.host = restoreHostProof{} }},
		{"Web cgroup descendants", func(f *restoreIsolationFixture) { f.populated = true }},
		{"active Web service", func(f *restoreIsolationFixture) { f.web.unitProps["ActiveState"] = variant("s", "active") }},
		{"Web still stopping", func(f *restoreIsolationFixture) { f.web.unitProps["SubState"] = variant("s", "stop-sigterm") }},
		{"Web job queued", func(f *restoreIsolationFixture) {
			f.web.unitProps["Job"] = variant("(uo)", []any{17, jobPrefix + "17"})
		}},
		{"ambiguous zero job", func(f *restoreIsolationFixture) { f.web.unitProps["Job"] = variant("(uo)", []any{0, jobPrefix + "17"}) }},
		{"effective unit differs from disk mask", func(f *restoreIsolationFixture) { f.web.unitProps["LoadState"] = variant("s", "loaded") }},
		{"runtime override wins", func(f *restoreIsolationFixture) {
			f.web.unitProps["FragmentPath"] = variant("s", "/run/systemd/system/"+f.web.unit.name)
		}},
		{"canonical name is an alias", func(f *restoreIsolationFixture) { f.web.unitProps["Id"] = variant("s", "other.service") }},
		{"unit has alternate names", func(f *restoreIsolationFixture) {
			f.web.unitProps["Names"] = variant("as", []string{f.web.unit.name, "other.service"})
		}},
		{"config cache stale", func(f *restoreIsolationFixture) { f.web.unitProps["NeedDaemonReload"] = variant("b", true) }},
		{"transient unit", func(f *restoreIsolationFixture) { f.web.unitProps["Transient"] = variant("b", true) }},
		{"overridden unit", func(f *restoreIsolationFixture) {
			f.web.unitProps["DropInPaths"] = variant("as", []string{"/etc/other.conf"})
		}},
		{"missing invocation evidence", func(f *restoreIsolationFixture) { delete(f.web.unitProps, "InvocationID") }},
		{"invalid invocation length", func(f *restoreIsolationFixture) { f.web.unitProps["InvocationID"] = variant("ay", []int{1}) }},
		{"nonzero main PID", func(f *restoreIsolationFixture) { f.web.serviceProps["MainPID"] = variant("u", 8) }},
		{"nonzero control PID", func(f *restoreIsolationFixture) { f.web.serviceProps["ControlPID"] = variant("u", 7) }},
		{"incomplete process proof", func(f *restoreIsolationFixture) { delete(f.web.serviceProps, "ControlPID") }},
		{"custom cgroup", func(f *restoreIsolationFixture) { f.web.serviceProps["ControlGroup"] = variant("s", "/elsewhere") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newRestoreIsolationFixture(t)
			test.change(f)
			proof, err := f.observer.observe(t.Context())
			if !errors.Is(err, errRestoreIsolationUnproven) || proof != (RestoreIsolationWitness{}) {
				t.Fatalf("unsafe service evidence accepted: proof=%#v err=%v", proof, err)
			}
		})
	}
}

func TestRestoreIsolationAcceptsColdMaskedUnitsWithoutAnInvocation(t *testing.T) {
	f := newRestoreIsolationFixture(t)
	previous := f.web.unitProps["InvocationID"]
	f.manager.unitProps["InvocationID"] = variant("ay", []int{})
	f.web.unitProps["InvocationID"] = variant("ay", []int{})
	proof, err := f.observer.observe(t.Context())
	if err != nil || proof.manager.invocation != ([16]uint8{}) || proof.web.invocation != ([16]uint8{}) {
		t.Fatalf("could not qualify freshly booted masked units: %v", err)
	}
	f.web.unitProps["InvocationID"] = previous
	if err := f.observer.recheck(t.Context(), proof); !errors.Is(err, errRestoreIsolationChanged) {
		t.Fatalf("new service invocation was not fenced: %v", err)
	}
}

func TestRestoreIsolationWitnessFencesPairGateRecheck(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*restoreIsolationFixture)
	}{
		{"mask replaced", func(f *restoreIsolationFixture) { f.masks[1].inode++ }},
		{"same unit started and stopped", func(f *restoreIsolationFixture) {
			f.web.unitProps["InactiveExitTimestampMonotonic"] = variant("t", 182)
		}},
		{"bus restarted", func(f *restoreIsolationFixture) { f.host.busSocket.inode++ }},
		{"boot changed", func(f *restoreIsolationFixture) { f.host.boot = "different" }},
		{"mount namespace changed", func(f *restoreIsolationFixture) { f.host.mount.inode++ }},
		{"cgroup namespace changed", func(f *restoreIsolationFixture) { f.host.cgroups.inode++ }},
		{"cgroup re-created", func(f *restoreIsolationFixture) { f.cgroup.inode++ }},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newRestoreIsolationFixture(t)
			proof, err := f.observer.observe(t.Context())
			if err != nil || proof.manager.mask != f.masks[0] || proof.web.mask != f.masks[1] {
				t.Fatalf("expected a stable authenticated pair, got %#v: %v", proof, err)
			}
			if err := f.observer.recheck(t.Context(), proof); err != nil {
				t.Fatal("pair gate recheck refused identical evidence", err)
			}
			test.change(f)
			if err := f.observer.recheck(t.Context(), proof); !errors.Is(err, errRestoreIsolationChanged) {
				t.Fatalf("unstable pair gate recheck: %v", err)
			}
		})
	}
}

func TestRestoreIsolationRejectsChangesWithinOneObservation(t *testing.T) {
	f := newRestoreIsolationFixture(t)
	f.web.changeOnSecondRead = func() { f.web.unitProps["StateChangeTimestampMonotonic"] = variant("t", 5) }
	if _, err := f.observer.observe(t.Context()); !errors.Is(err, errRestoreIsolationChanged) {
		t.Fatalf("paired observations disagreed: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.observer.observe(ctx); !errors.Is(err, errRestoreIsolationUnproven) {
		t.Fatalf("canceled admission: %v", err)
	}
}

func TestRestoreIsolationReportsTheFailedQualification(t *testing.T) {
	f := newRestoreIsolationFixture(t)
	f.web.serviceProps["ControlPID"] = variant("u", 9)
	_, err := f.observer.observe(t.Context())
	var failure *RestoreIsolationError
	if !errors.Is(err, errRestoreIsolationUnproven) || !errors.As(err, &failure) || failure.Scope != "web_unit_processes" {
		t.Fatalf("missing fixed diagnostic scope: %#v", err)
	}
}

func TestRestoreIsolationRequiresExplicitEmptyCgroupEvents(t *testing.T) {
	if !emptyRestoreGroupEvents("populated 0\nfrozen 0\n") {
		t.Fatal("did not recognize a kernel empty subtree")
	}
	for _, unsafe := range []string{"", "frozen 0\n", "populated 1\n", "populated 0\npopulated 0\n", "populated unknown\n"} {
		if emptyRestoreGroupEvents(unsafe) {
			t.Fatalf("ambiguous subtree check accepted: %q", unsafe)
		}
	}
}

type restoreIsolationFixture struct {
	observer              restoreIsolationObserver
	manager, web          *systemdFixture
	states                [2]string
	masks                 [2]restoreFileProof
	host                  restoreHostProof
	cgroup                restoreFileProof
	unresolved, populated bool
}

func newRestoreIsolationFixture(t *testing.T) *restoreIsolationFixture {
	t.Helper()
	f := &restoreIsolationFixture{
		manager: newSystemdFixture(t, TargetManager), web: newSystemdFixture(t, TargetWeb),
		states: [2]string{"masked", "masked"}, masks: [2]restoreFileProof{{inode: 11}, {inode: 12}},
		host:   restoreHostProof{boot: "boot", busSocket: restoreFileProof{inode: 30}},
		cgroup: restoreFileProof{inode: 16},
	}
	for _, unit := range []*systemdFixture{f.manager, f.web} {
		for key, value := range map[string]string{
			"LoadState": "masked", "UnitFileState": "masked", "ActiveState": "inactive", "SubState": "dead",
			"FragmentPath": restoreMaskDirectory + "/" + unit.unit.name,
		} {
			unit.unitProps[key] = variant("s", value)
		}
		unit.unitProps["Transient"] = variant("b", false)
		for _, key := range []string{"StateChangeTimestampMonotonic", "InactiveExitTimestampMonotonic", "InactiveEnterTimestampMonotonic"} {
			unit.unitProps[key] = variant("t", 2)
		}
		unit.serviceProps["MainPID"] = variant("u", 0)
		unit.serviceProps["ControlPID"] = variant("u", 0)
		unit.serviceProps["ControlGroup"] = variant("s", restoreCgroup(unit.unit))
	}
	index := func(unit productUnit) int {
		if unit == f.manager.unit {
			return 0
		}
		if unit == f.web.unit {
			return 1
		}
		t.Fatalf("unexpected unit: %s", unit.name)
		return -1
	}
	f.observer = restoreIsolationObserver{
		host: func() (restoreHostProof, bool) { return f.host, f.host.boot != "" },
		mask: func(unit productUnit) (restoreFileProof, bool) {
			mask := f.masks[index(unit)]
			return mask, mask.inode != 0
		},
		cgroup: func(unit productUnit, _ string) (restoreFileProof, bool) {
			return f.cgroup, index(unit) == 0 || !f.populated
		},
		bus: &systemdSupervisor{call: func(ctx context.Context, args ...string) ([]byte, error) {
			unit := f.manager
			switch args[3] {
			case "GetNameOwner", "GetConnectionUnixProcessID", "GetConnectionUnixUser":
			case "GetUnitFileState":
				if args[5] == f.web.unit.name {
					unit = f.web
				}
				unit.expectCall(args, ":1.27", managerPath, managerIface, "GetUnitFileState", "s", unit.unit.name)
				return json.Marshal(map[string]any{"type": "s", "data": []any{f.states[index(unit.unit)]}})
			case "GetAll":
				if args[1] == f.web.unit.path {
					if f.unresolved {
						return nil, errors.New("unit properties unavailable")
					}
					unit = f.web
				}
			default:
				t.Fatalf("non-observational bus method invoked: %s", args[3])
			}
			return unit.call(ctx, args...)
		}},
	}
	return f
}
