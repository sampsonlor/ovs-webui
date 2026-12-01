//go:build linux

package linux

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
)

const (
	nativeL3Rehearsal = "OVS_NATIVE_L3_REHEARSAL"
	nativeL3StepChild = "OVS_NATIVE_L3_STEP_CHILD"
	nativeL3Source    = "ovs-rehearse0"
	nativeL3Target    = "ovs-rehearse1"
	nativeL3Anchor    = "192.0.2.117/32"
	nativeL3Address   = "192.0.2.118/32"
	nativeL3Diverged  = "192.0.2.119/32"
)

type rehearsalImage struct {
	Link      lifecycle.KernelInterface
	Addresses []lifecycle.PathAddress
	Routes    []lifecycle.PathRoute
	LocalIPv4 []map[string]any
}

type rehearsalPath [2]rehearsalImage

type rehearsalStep struct {
	Before, Intermediate rehearsalPath
}

type rehearsalCrashPoint string

const (
	crashAfterDispatch           rehearsalCrashPoint = "native-dispatch-complete"
	crashAfterCompensationIntent rehearsalCrashPoint = "compensation-intent-durable"
	crashAfterCompensation       rehearsalCrashPoint = "native-compensation-complete"
)

type rehearsalChildInput struct {
	Options sqlite.Options
	Job     string
	Point   rehearsalCrashPoint
}

func TestNativeLinuxManagementPathRecoveryRehearsal(t *testing.T) {
	requireL3RehearsalNamespace(t, false)
	for _, scenario := range []struct {
		name  string
		crash rehearsalCrashPoint
		drift bool
	}{
		{name: "compensated"},
		{name: "divergence-held", drift: true},
		{name: "restart-after-compensation-intent", crash: crashAfterCompensationIntent},
		{name: "restart-after-native-compensation", crash: crashAfterCompensation},
		{name: "divergence-after-compensation-intent", crash: crashAfterCompensationIntent, drift: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
			defer cancel()
			peer := startRehearsalPeer(t, ctx)
			nativeProbeIP(t, ctx, "address", "add", nativeL3Address, "dev", nativeL3Source)
			before := readRehearsalPath(t, ctx)
			if len(before[0].Addresses) != 2 || before[0].Addresses[0].Prefix.String() != nativeL3Anchor ||
				before[0].Addresses[1].Prefix.String() != nativeL3Address ||
				len(before[0].LocalIPv4) != 2 ||
				len(before[1].Addresses) != 0 || len(before[1].LocalIPv4) != 0 {
				t.Fatalf("fixture requires exact reviewed and untouched source addresses and their local routes: %+v", before)
			}
			anchor := before[0].Addresses[0].Prefix.Addr()
			source := before[0].Addresses[1].Prefix.Addr()
			intermediate := before
			intermediate[0].Addresses = before[0].Addresses[:1]
			intermediate[0].Routes = slices.DeleteFunc(slices.Clone(before[0].Routes), func(route lifecycle.PathRoute) bool {
				return route.GeneratedFrom == before[0].Addresses[1].Prefix
			})
			intermediate[0].LocalIPv4 = nil
			for _, route := range before[0].LocalIPv4 {
				if route["dst"] == anchor.String() {
					intermediate[0].LocalIPv4 = append(intermediate[0].LocalIPv4, route)
				} else if route["dst"] != source.String() {
					t.Fatal("fixture contains an unrelated local route")
				}
			}
			if len(intermediate[0].LocalIPv4) != 1 {
				t.Fatal("fixture lost its untouched local route")
			}
			link := before[0].Link
			link.Kind, link.LinkEpoch = lifecycle.PhysicalInterface, 1 // fixture-owned veth incarnation
			probe, err := NewManagementPathProbe(peer.endpoint, rehearsalProbeWitness(link))
			rehearsalMust(t, err)
			requireRehearsalTCP(t, ctx, probe, peer.endpoint, source, link, true)
			step := rehearsalStep{Before: before, Intermediate: intermediate}
			databaseDir := t.TempDir()
			rehearsalMust(t, os.Chmod(databaseDir, 0700))
			options := sqlite.Options{Path: filepath.Join(databaseDir, "manager.db"), Kind: repository.Manager, SoftwareVersion: "native-path-rehearsal"}
			rehearsalMust(t, sqlite.Initialize(ctx, options))
			store := openRehearsalStore(t, ctx, options)
			rehearsalMust(t, store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `CREATE TABLE fixture_l3_rehearsal (
				  job_id TEXT PRIMARY KEY REFERENCES jobs(id), owner_id TEXT NOT NULL,
				  phase TEXT NOT NULL, path_scope TEXT NOT NULL, document BLOB NOT NULL CHECK(length(document)<=16384)
				) STRICT;
				CREATE UNIQUE INDEX fixture_l3_rehearsal_scope ON fixture_l3_rehearsal(path_scope) WHERE phase<>'compensated'`)
				return err
			}))
			ledger := requests.New(store)
			epoch, err := ledger.Epoch(ctx)
			rehearsalMust(t, err)
			data, err := json.Marshal(step)
			rehearsalMust(t, err)
			scope := candidate.Digest([2]lifecycle.KernelInterface{before[0].Link, before[1].Link})
			command := requests.Command{
				Principal: repository.NewID(), Credential: repository.NewID(), Epoch: epoch,
				Domain: "management", ID: apitypes.RequestID(time.Now()), Capability: "management_network.write",
				Operation: "fixtureManagementPathRehearsal", Method: "POST", URI: "/fixture/management-path", Payload: data,
			}
			reauthorize := func(ctx context.Context) error { return ctx.Err() }
			admit := func(ctx context.Context, tx *sql.Tx) (requests.Mutation, error) {
				var protected int
				if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM fixture_l3_rehearsal WHERE path_scope=? AND phase<>'compensated'`, scope).Scan(&protected); err != nil {
					return requests.Mutation{}, err
				}
				if protected != 0 {
					return requests.Mutation{}, repository.ErrConflict
				}
				ref := &apitypes.Ref{Kind: "interface", ID: repository.NewID()}
				job, err := evidence.CreateJob(ctx, tx, evidence.Job{Resource: ref, Created: time.Now()})
				if err != nil {
					return requests.Mutation{}, err
				}
				_, err = tx.ExecContext(ctx, `INSERT INTO fixture_l3_rehearsal VALUES (?,?,'prepared',?,?)`, job.ID, command.Principal, scope, data)
				return requests.Mutation{Status: 202, Body: json.RawMessage(`{}`), Resource: ref, Job: &apitypes.Ref{Kind: "job", ID: job.ID}}, err
			}
			committed, err := ledger.Execute(ctx, command, reauthorize, admit)
			rehearsalMust(t, err)
			if committed.Receipt.Job == nil || committed.Replayed {
				t.Fatal("fixture did not durably admit the exact scoped Job")
			}
			jobID := committed.Receipt.Job.ID
			rehearsalMust(t, store.Close())
			crashRehearsalStep(t, ctx, rehearsalChildInput{Options: options, Job: jobID, Point: crashAfterDispatch})
			if actual := readRehearsalPath(t, ctx); !reflect.DeepEqual(actual, step.Intermediate) {
				t.Fatalf("interruption was not at the expected native stage: %+v", actual)
			}
			requireRehearsalTCP(t, ctx, probe, peer.endpoint, source, link, false)
			store = openRehearsalStore(t, ctx, options)
			sealedStep, owner, phase := readRehearsalStep(t, ctx, store, jobID)
			if phase != "dispatch-recorded" || owner != command.Principal || !reflect.DeepEqual(sealedStep, step) {
				t.Fatal("restart did not retain the exact step, dispatch checkpoint and owner")
			}
			if scenario.crash != "" {
				rehearsalMust(t, store.Close())
				crashRehearsalStep(t, ctx, rehearsalChildInput{Options: options, Job: jobID, Point: scenario.crash})
				store = openRehearsalStore(t, ctx, options)
				sealedStep, owner, phase = readRehearsalStep(t, ctx, store, jobID)
				if phase != "compensation-recorded" || owner != command.Principal || !reflect.DeepEqual(sealedStep, step) {
					t.Fatal("restart lost the exact durable compensation intent")
				}
				wantAtCrash := intermediate
				if scenario.crash == crashAfterCompensation {
					wantAtCrash = before
				}
				if observed := readRehearsalPath(t, ctx); !reflect.DeepEqual(observed, wantAtCrash) {
					t.Fatalf("compensation interruption was not at the expected native stage: %+v", observed)
				}
			}
			want, wantPhase, wantMutations := before, "compensated", 1
			if scenario.crash == crashAfterCompensation {
				wantMutations = 0
			}
			if scenario.drift {
				nativeProbeIP(t, ctx, "address", "add", nativeL3Diverged, "dev", nativeL3Target)
				requireRehearsalTCP(t, ctx, probe, peer.endpoint, source, link, false)
				want, wantPhase, wantMutations = readRehearsalPath(t, ctx), "divergence-held", 0
			}
			mutations := 0
			got := reconcileRehearsalStep(t, ctx, store, jobID, func(point rehearsalCrashPoint) {
				if point == crashAfterCompensation {
					mutations++
				}
			})
			if got != wantPhase || mutations != wantMutations {
				t.Fatalf("recovery = %s with %d native mutations, want %s with %d", got, mutations, wantPhase, wantMutations)
			}
			if actual := readRehearsalPath(t, ctx); !reflect.DeepEqual(actual, want) {
				t.Fatalf("recovery changed unowned state or failed to restore the exact initial path: %+v", actual)
			}
			requireRehearsalTCP(t, ctx, probe, peer.endpoint, source, link, !scenario.drift)
			rehearsalMust(t, store.Close())
			store = openRehearsalStore(t, ctx, options)
			got = reconcileRehearsalStep(t, ctx, store, jobID, func(point rehearsalCrashPoint) {
				t.Fatalf("second recovery reached the %s boundary", point)
			})
			if got != wantPhase || !reflect.DeepEqual(readRehearsalPath(t, ctx), want) {
				t.Fatal("second recovery performed another native operation")
			}
			ledger = requests.New(store)
			replay, err := ledger.Execute(ctx, command, reauthorize, func(context.Context, *sql.Tx) (requests.Mutation, error) {
				return requests.Mutation{}, errors.New("original request attempted a second dispatch")
			})
			if err != nil || !replay.Replayed || replay.Receipt.Job == nil || replay.Receipt.Job.ID != jobID || replay.Receipt.CorrelationID != committed.Receipt.CorrelationID {
				t.Fatalf("retry did not resolve the original Job once: %v", err)
			}
			if scenario.drift {
				competing := command
				competing.ID, competing.Principal = apitypes.RequestID(time.Now()), repository.NewID()
				if _, err := ledger.Execute(ctx, competing, reauthorize, admit); !errors.Is(err, repository.ErrConflict) {
					t.Fatalf("another request acquired the held management path: %v", err)
				}
			}
			phases := []string{"dispatch-recorded"}
			if !scenario.drift || scenario.crash != "" {
				phases = append(phases, "compensation-recorded")
			}
			verifyRehearsalEvidence(t, ctx, store, command, jobID, replay.Receipt.CorrelationID, append(phases, wantPhase))
			connections := 2
			if scenario.drift {
				connections = 1
			}
			peer.verify(t, connections)
		})
	}
}

func TestNativeLinuxManagementPathRehearsalStepChild(t *testing.T) {
	if os.Getenv(nativeL3StepChild) != "1" {
		t.Skip("isolated management-path step subprocess")
	}
	requireL3RehearsalNamespace(t, true)
	var input rehearsalChildInput
	rehearsalMust(t, json.NewDecoder(os.Stdin).Decode(&input))
	ctx := t.Context()
	store := openRehearsalStore(t, ctx, input.Options)
	crash := func(point rehearsalCrashPoint) {
		if point == input.Point {
			rehearsalMust(t, syscall.Kill(os.Getpid(), syscall.SIGKILL))
			t.Fatal("isolated worker survived the interrupted boundary")
		}
	}
	switch input.Point {
	case crashAfterDispatch:
		step, _, phase := readRehearsalStep(t, ctx, store, input.Job)
		if phase != "prepared" || !reflect.DeepEqual(readRehearsalPath(t, ctx), step.Before) {
			t.Fatal("scoped before-image changed before dispatch")
		}
		writeRehearsalPhase(t, ctx, store, input.Job, phase, "dispatch-recorded", "running", "fixture-l3-dispatch-recorded")
		nativeProbeIP(t, ctx, "address", "del", nativeL3Address, "dev", nativeL3Source)
		crash(crashAfterDispatch)
	case crashAfterCompensationIntent, crashAfterCompensation:
		reconcileRehearsalStep(t, ctx, store, input.Job, crash)
	}
	t.Fatalf("isolated worker missed its requested crash boundary %q", input.Point)
}

func reconcileRehearsalStep(t *testing.T, ctx context.Context, store *sqlite.Store, job string, boundary func(rehearsalCrashPoint)) string {
	t.Helper()
	step, _, phase := readRehearsalStep(t, ctx, store, job)
	switch phase {
	case "compensated", "divergence-held":
		return phase
	case "dispatch-recorded", "compensation-recorded":
	default:
		t.Fatalf("unexpected recovery phase %s", phase)
	}
	actual := readRehearsalPath(t, ctx)
	if phase == "compensation-recorded" && reflect.DeepEqual(actual, step.Before) {
		writeRehearsalPhase(t, ctx, store, job, phase, "compensated", "failed", "fixture-l3-compensated")
		return "compensated"
	}
	if !reflect.DeepEqual(actual, step.Intermediate) {
		writeRehearsalPhase(t, ctx, store, job, phase, "divergence-held", "needs-attention", "fixture-l3-divergence")
		return "divergence-held"
	}
	if phase == "dispatch-recorded" {
		writeRehearsalPhase(t, ctx, store, job, phase, "compensation-recorded", "", "fixture-l3-compensation-recorded")
		boundary(crashAfterCompensationIntent)
	}
	// The exact intermediate image permits one exclusive add of the fixed
	// fixture address. The same durable intent covers a resumed add.
	nativeProbeIP(t, ctx, "address", "add", nativeL3Address, "dev", nativeL3Source)
	boundary(crashAfterCompensation)
	if !reflect.DeepEqual(readRehearsalPath(t, ctx), step.Before) {
		t.Fatal("compensation did not reproduce the complete native before-image")
	}
	writeRehearsalPhase(t, ctx, store, job, "compensation-recorded", "compensated", "failed", "fixture-l3-compensated")
	return "compensated"
}

func writeRehearsalPhase(t *testing.T, ctx context.Context, store *sqlite.Store, id, prior, next, state, reason string) {
	t.Helper()
	rehearsalMust(t, store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		job, err := evidence.LoadJob(ctx, tx, id)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE fixture_l3_rehearsal SET phase=? WHERE job_id=? AND owner_id=? AND phase=?`, next, id, job.Owner, prior)
		if err != nil {
			return err
		}
		if changed, err := result.RowsAffected(); err != nil || changed != 1 {
			return repository.ErrConflict
		}
		now := time.Now()
		if state != "" {
			transition := evidence.Transition{State: state, Reason: reason}
			switch state {
			case "running":
				transition.Dispatch = "sent"
			case "needs-attention":
				transition.Dispatch = "unknown"
			case "failed":
				transition.Dispatch, transition.Business = "completed", "failure"
			}
			if _, err = evidence.ChangeJob(ctx, tx, id, job.Sequence, transition, now); err != nil {
				return err
			}
		}
		_, err = evidence.Append(ctx, tx, evidence.Record{Collection: "audit", Origin: "Manager", Operation: job.Operation,
			Actor: job.Owner, Capability: job.Capability, Job: id, Correlation: job.Correlation,
			RequestID: job.RequestID, RequestDomain: job.RequestDomain, RequestEpoch: job.RequestEpoch, Result: next, Reason: reason, Created: now})
		return err
	}))
}

func verifyRehearsalEvidence(t *testing.T, ctx context.Context, store *sqlite.Store, command requests.Command, id, correlation string, want []string) {
	t.Helper()
	rehearsalMust(t, store.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
		job, err := evidence.LoadJob(ctx, q, id)
		if err != nil {
			return err
		}
		diverged := want[len(want)-1] == "divergence-held"
		if job.Owner != command.Principal || job.Correlation != correlation ||
			job.RequestID != command.ID || job.RequestEpoch != command.Epoch || job.RequestDomain != command.Domain ||
			(!diverged && (job.State != "failed" || job.Completed == nil)) ||
			(diverged && (job.State != "needs-attention" || job.Completed != nil)) {
			return errors.New("original Job lost its owner, request identity or durable recovery state")
		}
		rows, err := q.QueryContext(ctx, `SELECT document FROM evidence_records WHERE collection='audit' AND source='Manager'
		  AND job_id=? AND request_id=? AND operation=? ORDER BY sequence`, id, command.ID, command.Operation)
		if err != nil {
			return err
		}
		defer rows.Close()
		var phases []string
		for rows.Next() {
			var data []byte
			var audit evidence.Record
			if err := rows.Scan(&data); err != nil {
				return err
			}
			if err := json.Unmarshal(data, &audit); err != nil {
				return err
			}
			if audit.Actor != command.Principal || audit.Correlation != correlation || audit.Job != id ||
				audit.RequestID != command.ID || audit.RequestEpoch != command.Epoch || audit.RequestDomain != command.Domain {
				return errors.New("recovery Audit does not bind the original Job and request")
			}
			phases = append(phases, audit.Result)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if !slices.Equal(phases, want) {
			t.Errorf("recovery Audit phases = %v, want %v", phases, want)
		}
		return nil
	}))
}

func openRehearsalStore(t *testing.T, ctx context.Context, options sqlite.Options) *sqlite.Store {
	t.Helper()
	store, err := sqlite.Open(ctx, options)
	rehearsalMust(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func readRehearsalStep(t *testing.T, ctx context.Context, store *sqlite.Store, id string) (step rehearsalStep, owner, phase string) {
	t.Helper()
	rehearsalMust(t, store.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
		var row []byte
		if err := q.QueryRowContext(ctx, `SELECT owner_id,phase,document FROM fixture_l3_rehearsal WHERE job_id=?`, id).Scan(&owner, &phase, &row); err != nil {
			return err
		}
		return json.Unmarshal(row, &step)
	}))
	return step, owner, phase
}

func readRehearsalPath(t *testing.T, ctx context.Context) (path rehearsalPath) {
	t.Helper()
	// Independently read all IPv4 tables to check the provider's generated
	// local routes. ip omits the device field with a dev filter.
	raw, err := exec.CommandContext(ctx, "ip", "-j", "-4", "route", "show", "table", "all").Output()
	rehearsalMust(t, err)
	var routes []map[string]any
	rehearsalMust(t, json.Unmarshal(raw, &routes))
	if routes == nil {
		t.Fatal("fixture route evidence was not an array")
	}
	byName := map[string][]map[string]any{nativeL3Source: {}, nativeL3Target: {}}
	probeRoutes := 0
	for _, route := range routes {
		name, _ := route["dev"].(string)
		if name == nativeL3Source && route["protocol"] == "static" &&
			(route["dst"] == nativeL3PeerIP || route["dst"] == nativeL3PeerIP+"/32") &&
			route["scope"] == "link" && (route["table"] == nil || route["table"] == "main") {
			probeRoutes++
			continue
		}
		if (name != nativeL3Source && name != nativeL3Target) || route["type"] != "local" || route["table"] != "local" ||
			route["protocol"] != "kernel" || route["scope"] != "host" {
			t.Fatalf("unexpected route in the disposable native namespace: %+v", route)
		}
		if destination, ok := route["dst"].(string); !ok || destination == "" {
			t.Fatal("fixture local route has no destination")
		}
		byName[name] = append(byName[name], route)
	}
	if probeRoutes != 1 {
		t.Fatal("fixture lost its one exact peer route")
	}
	for index, name := range []string{nativeL3Source, nativeL3Target} {
		link, err := net.InterfaceByName(name)
		rehearsalMust(t, err)
		rawLink, err := exec.CommandContext(ctx, "ip", "-j", "-d", "link", "show", "dev", name).Output()
		rehearsalMust(t, err)
		var devices []struct {
			Index int `json:"ifindex"`
			Info  struct {
				Kind string `json:"info_kind"`
			} `json:"linkinfo"`
		}
		rehearsalMust(t, json.Unmarshal(rawLink, &devices))
		if len(devices) != 1 || devices[0].Index != link.Index || devices[0].Info.Kind != "veth" {
			t.Fatal("only the fixture's exact synthetic veth devices may be used")
		}
		read := ReadManagementPath(ctx, name, int32(link.Index), nil)
		snapshot := read.Snapshot
		if read.Availability != "available" || snapshot.Link.Name != name || snapshot.Link.IfIndex != int32(link.Index) ||
			!snapshot.IPv4Complete || !snapshot.IPv6Complete || !snapshot.AddressesComplete {
			t.Fatalf("fixture cannot inspect the exact native path: %+v", read)
		}
		routes := byName[name]
		if len(routes) != len(snapshot.Addresses) || !snapshot.RoutesComplete {
			ipv6Routes, err := exec.CommandContext(ctx, "ip", "-j", "-6", "route", "show", "table", "all", "dev", name).Output()
			t.Fatalf("unexpected fixture route/address evidence on %s: IPv4 local routes=%d addresses=%d native routes=%d routes complete=%t IPv6 routes=%q (read error: %v)",
				name, len(routes), len(snapshot.Addresses), len(snapshot.Routes), snapshot.RoutesComplete, ipv6Routes[:min(len(ipv6Routes), 1024)], err)
		}
		expected := make([]lifecycle.PathRoute, 0, len(routes)+1)
		if index == 0 {
			expected = append(expected, lifecycle.PathRoute{
				Family: lifecycle.PathIPv4, IfIndex: int32(link.Index), Destination: netip.MustParsePrefix(nativeL3PeerIP + "/32"),
				Protocol: lifecycle.PathRouteStatic, Kind: lifecycle.PathRouteUnicast, Table: lifecycle.PathTableMain,
				Scope: lifecycle.PathScopeLink, NextHops: 1, AttributesComplete: true,
			})
		}
		for _, route := range routes {
			ip, err := netip.ParseAddr(route["dst"].(string))
			rehearsalMust(t, err)
			prefix := netip.PrefixFrom(ip, 32)
			if !ip.Is4() || !slices.ContainsFunc(snapshot.Addresses, func(a lifecycle.PathAddress) bool { return a.Prefix == prefix }) {
				t.Fatalf("fixture local route has no exact address on %s: %+v", name, route)
			}
			var source netip.Addr
			if preferred, present := route["prefsrc"]; present {
				if preferred != ip.String() {
					t.Fatalf("fixture local route has an unrelated preferred source on %s: %+v", name, route)
				}
				source = ip
			}
			expected = append(expected, lifecycle.PathRoute{
				Family: lifecycle.PathIPv4, IfIndex: int32(link.Index), Destination: prefix, PreferredSource: source,
				Protocol: lifecycle.PathRouteKernel, Kind: lifecycle.PathRouteLocal, Table: lifecycle.PathTableLocal,
				Scope: lifecycle.PathScopeHost, GeneratedFrom: prefix, NextHops: 1, AttributesComplete: true,
			})
		}
		compareRoutes := func(a, b lifecycle.PathRoute) int {
			return a.Destination.Addr().Compare(b.Destination.Addr())
		}
		slices.SortFunc(expected, compareRoutes)
		slices.SortFunc(snapshot.Routes, compareRoutes)
		if !slices.Equal(snapshot.Routes, expected) {
			t.Fatalf("fixture cannot prove the complete exact route set on %s: got %+v, want %+v", name, snapshot.Routes, expected)
		}
		slices.SortFunc(routes, func(a, b map[string]any) int {
			return strings.Compare(a["dst"].(string), b["dst"].(string))
		})
		slices.SortFunc(snapshot.Addresses, func(a, b lifecycle.PathAddress) int {
			return a.Prefix.Addr().Compare(b.Prefix.Addr())
		})
		path[index] = rehearsalImage{Link: snapshot.Link, Addresses: snapshot.Addresses, Routes: snapshot.Routes, LocalIPv4: routes}
	}
	return path
}

func crashRehearsalStep(t *testing.T, ctx context.Context, input rehearsalChildInput) {
	t.Helper()
	data, err := json.Marshal(input)
	rehearsalMust(t, err)
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNativeLinuxManagementPathRehearsalStepChild$", "-test.timeout=12s")
	child.Env = append(os.Environ(), nativeL3StepChild+"=1")
	child.Stdin = bytes.NewReader(data)
	output, err := child.CombinedOutput()
	var status *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &status) || status.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("expected an isolated SIGKILL at %s: %v\n%s", input.Point, err, output)
	}
}

func requireL3RehearsalNamespace(t *testing.T, child bool) {
	t.Helper()
	if os.Getenv(nativeL3Rehearsal) != "1" {
		t.Skip("requires explicit selection of a disposable management-path rehearsal namespace")
	}
	self, err := os.Stat("/proc/self/ns/net")
	rehearsalMust(t, err)
	host, err := os.Stat("/proc/1/ns/net")
	rehearsalMust(t, err)
	if os.Geteuid() != 0 || os.SameFile(self, host) {
		t.Fatal("rehearsal only supports an isolated root-owned network namespace")
	}
	links, err := net.Interfaces()
	rehearsalMust(t, err)
	for _, link := range links {
		if link.Name != "lo" && (!child || link.Name != nativeL3Source && link.Name != nativeL3Target) {
			t.Fatal("rehearsal namespace contains an unrelated interface")
		}
	}
	if (!child && len(links) != 1) || (child && len(links) != 3) {
		t.Fatal("rehearsal namespace does not have its exact owned devices")
	}
}

func rehearsalMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
