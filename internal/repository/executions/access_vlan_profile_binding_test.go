package executions

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/execution"
	"github.com/sampsonlor/ovs-webui/internal/migrations"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/safety"
	_ "modernc.org/sqlite"
)

func bindingSQL(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

func bindingCode(t *testing.T, err error, code string) {
	t.Helper()
	var problem *apitypes.Problem
	if !errors.As(err, &problem) || problem.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func TestAccessVLANProfileBindingUsesExplicitPinnedConfirmation(t *testing.T) {
	dsn := "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "manager.db")) + "?_pragma=foreign_keys(ON)"
	open := func() *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	db := open()
	steps := migrations.For(repository.Manager)
	bindingStep := slices.IndexFunc(steps, func(step migrations.Migration) bool { return step.Version == 18 })
	if bindingStep < 0 {
		t.Fatal("binding migration is missing")
	}
	for _, step := range steps[:bindingStep] {
		bindingSQL(t, db, step.SQL)
	}
	ctx := t.Context()
	now := time.Unix(1_780_000_000, 0).UTC()
	key := bytes.Repeat([]byte{17}, 32)
	owner, other := repository.NewID(), repository.NewID()
	object := candidate.Binding{ManagementID: repository.NewID(), OVSUUID: repository.NewID(), Table: "Port", Generation: repository.NewID()}
	mode, applied, previous := "access", 20, 10
	live := candidate.Port{Binding: object, Known: true, SchemaSupported: true, Authority: "local-managed", Dependency: "port-dependency",
		Modes: []string{mode}, Members: []string{repository.NewID()}, MemberKindsSupported: true,
		VLAN: candidate.VLAN{Mode: &mode, Tag: &applied, Trunks: []int{}, CVLANs: []int{}}}
	view := candidate.Snapshot{Generation: object.Generation, Schema: "schema", Ports: map[string]candidate.Port{object.ManagementID: live}}
	target, eligible := candidate.AccessVLANProfileTargetFor(live, view.Schema)
	if !eligible {
		t.Fatal("test Port is ineligible")
	}
	review := AccessVLANProfileBindingReview{Port: object, ProfileID: repository.NewID(), ProfileRevision: repository.NewID(),
		TransactionID: repository.NewID(), TargetRevision: target.Revision}
	original := live.VLAN
	original.Tag = &previous
	envelope := candidate.Envelope{Owner: owner, Epoch: repository.NewID(), Sequence: 1, Candidate: candidate.Candidate{
		ID: repository.NewID(), Revision: repository.NewID(), Generation: &object.Generation, State: "dirty",
		Intents: []candidate.StoredIntent{{ID: repository.NewID(), Operation: "port.vlan.set", Object: object, Before: original, Value: live.VLAN,
			AccessVLANProfile: &candidate.AccessVLANProfileOrigin{ProfileID: review.ProfileID, ProfileRevision: review.ProfileRevision, TargetRevision: candidate.Digest("original tag ten")}}},
	}}
	envelope.Sign(key)
	validated, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	validation, job, validationJob := repository.NewID(), repository.NewID(), repository.NewID()
	confirmedAt := now.Add(-time.Minute)
	record := execution.Record{ID: review.TransactionID, Sequence: "1", State: "succeeded", Owner: owner,
		ValidationID: validation, CandidateID: envelope.Candidate.ID, CandidateRevision: envelope.Candidate.Revision,
		Generation: object.Generation, Outcome: execution.Outcome{Commit: "committed", Applied: "applied", Observed: &confirmedAt},
		Authorization: execution.Authorization{Owner: owner, Validation: validation},
		Plan:          execution.Plan{ID: review.TransactionID, Envelope: envelope, Generation: object.Generation, Marker: "recorded-marker"}}
	executionBody, err := encode(record)
	if err != nil {
		t.Fatal(err)
	}
	bindingSQL(t, db, "INSERT INTO principals VALUES(?,?,0,?),(?,?,0,?)", owner, "binding-owner", []byte("fixture"), other, "binding-other", []byte("fixture"))
	bindingSQL(t, db, "INSERT INTO generations VALUES(?,?,?)", object.Generation, []byte("{}"), 1)
	bindingSQL(t, db, "INSERT INTO identities VALUES(?,?,?,?,?)", object.ManagementID, object.Generation, object.Table, object.OVSUUID, "active")
	bindingSQL(t, db, "INSERT INTO inventory_state(singleton,generation,state,reason,evidence) VALUES(1,?,'confirmed','test',?)", object.Generation, []byte("{}"))
	bindingSQL(t, db, "INSERT INTO request_receipts VALUES(?,?,?,?,?,?,?,?,?,'received',?)", repository.NewID(), repository.NewID(), review.TransactionID,
		repository.NewID(), owner, envelope.Candidate.ID, envelope.Candidate.Revision, "hash", []byte("{}"), 1)
	bindingSQL(t, db, "INSERT INTO transaction_journal VALUES(?,1,'succeeded',?)", review.TransactionID, []byte("{}"))
	bindingSQL(t, db, "INSERT INTO jobs VALUES(?,?,'succeeded',?),(?,NULL,'succeeded',?)", job, review.TransactionID, []byte("{}"), validationJob, []byte("{}"))
	bindingSQL(t, db, "INSERT INTO candidate_validations VALUES(?,?,?,?,?,?,?,?,?)", validation, owner, envelope.Candidate.ID,
		envelope.Candidate.Revision, validationJob, repository.NewID(), 1, validated, []byte("{}"))
	bindingSQL(t, db, "INSERT INTO field_executions VALUES(?,?,?,?,'succeeded',?,?)", review.TransactionID, job, owner, validation, 1, executionBody)
	saveSafety := func(state string, replace bool) {
		t.Helper()
		document, err := json.Marshal(safety.Record{State: state, Domain: "profile-binding-test", HealthyAt: &confirmedAt})
		if err != nil {
			t.Fatal(err)
		}
		if replace {
			bindingSQL(t, db, "UPDATE safe_applies SET state=?,document=? WHERE id=?", state, document, review.TransactionID)
		} else {
			bindingSQL(t, db, "INSERT INTO safe_applies VALUES(?,?,?,?,?,?,?)", review.TransactionID, owner, envelope.Epoch,
				repository.NewID(), state, "profile-binding-test", document)
		}
	}
	saveSafety("confirmed", false)
	for _, step := range steps[bindingStep:] {
		bindingSQL(t, db, step.SQL)
	}

	_, err = ReadAccessVLANProfileBinding(ctx, db, owner, object.ManagementID, key)
	bindingCode(t, err, "PROFILE_BINDING_NOT_FOUND")
	create := func(owner string, requested AccessVLANProfileBindingReview) (AccessVLANProfileBinding, error) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		result, err := CreateAccessVLANProfileBinding(ctx, tx, owner, requested, view, key, now)
		if err != nil {
			return result, err
		}
		return result, tx.Commit()
	}
	_, err = create(other, review)
	bindingCode(t, err, "NOT_FOUND")
	saveSafety("rolled-back", true)
	_, err = create(owner, review)
	bindingCode(t, err, "PROFILE_APPLICATION_NOT_FOUND")
	saveSafety("confirmed", true)
	stale := review
	stale.TargetRevision = candidate.Digest("stale target")
	_, err = create(owner, stale)
	bindingCode(t, err, "PROFILE_BINDING_TARGET_CHANGED")
	stale = review
	stale.ProfileRevision = repository.NewID()
	_, err = create(owner, stale)
	bindingCode(t, err, "PROFILE_BINDING_REVIEW_CHANGED")
	bindingSQL(t, db, "UPDATE inventory_state SET restore_required=1")
	_, err = create(owner, review)
	bindingCode(t, err, "PROFILE_BINDING_TARGET_CHANGED")
	bindingSQL(t, db, "UPDATE inventory_state SET restore_required=0")
	bindingSQL(t, db, "INSERT INTO operation_protections VALUES(?,'port.vlan',?)", object.ManagementID, review.TransactionID)
	_, err = create(owner, review)
	bindingCode(t, err, "FIELD_PROTECTED")
	bindingSQL(t, db, "DELETE FROM operation_protections WHERE resource_id=?", object.ManagementID)

	persisted, err := create(owner, review)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	_, err = create(owner, review)
	bindingCode(t, err, "PROFILE_BINDING_EXISTS")
	_, err = ReadAccessVLANProfileBinding(ctx, db, other, object.ManagementID, key)
	bindingCode(t, err, "PROFILE_BINDING_NOT_FOUND")
	got, err := ReadAccessVLANProfileBinding(ctx, db, owner, object.ManagementID, key)
	if err != nil || got != persisted || got.Tag != applied || got.ManagedField != "Port.tag" || got.Profile.Revision != review.ProfileRevision {
		t.Fatalf("lost the exact persisted binding: %+v, %v", got, err)
	}
	assertCurrent := func(latest *AccessVLANProfileReference, native, revision string) {
		t.Helper()
		comparison := got.Compare(view, latest)
		if comparison.Native.State != native || comparison.Revision != revision {
			t.Fatalf("want %s and %s, got %+v", native, revision, comparison)
		}
	}
	assertCurrent(&got.Profile, "in-sync", "current")
	latest := got.Profile
	latest.Revision = repository.NewID()
	assertCurrent(&latest, "in-sync", "outdated")
	foreign := latest
	foreign.Owner = other
	assertCurrent(&foreign, "in-sync", "unknown")
	changed := live
	changed.VLAN.Tag = &previous
	view.Ports[object.ManagementID] = changed
	assertCurrent(&latest, "drifted", "outdated")
	changed.Authority = "externally-controlled"
	view.Ports[object.ManagementID] = changed
	assertCurrent(nil, "unsupported", "unknown")
	delete(view.Ports, object.ManagementID)
	assertCurrent(&got.Profile, "unknown", "current")
	again, err := ReadAccessVLANProfileBinding(ctx, db, owner, object.ManagementID, key)
	if err != nil || again != persisted {
		t.Fatal("comparison changed the persisted binding", again, err)
	}
	bindingSQL(t, db, "UPDATE identities SET state='retired' WHERE management_id=?", object.ManagementID)
	_, err = ReadAccessVLANProfileBinding(ctx, db, owner, object.ManagementID, key)
	bindingCode(t, err, "PROFILE_BINDING_TARGET_UNAVAILABLE")
	var count int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM access_vlan_profile_bindings WHERE port_id=?", object.ManagementID).Scan(&count); err != nil || count != 1 {
		t.Fatal("retiring the Port discarded its binding evidence", count, err)
	}
	bindingSQL(t, db, "UPDATE identities SET state='active' WHERE management_id=?", object.ManagementID)
	bindingSQL(t, db, "UPDATE access_vlan_profile_bindings SET vlan_tag=23 WHERE port_id=?", object.ManagementID)
	_, err = ReadAccessVLANProfileBinding(ctx, db, owner, object.ManagementID, key)
	bindingCode(t, err, "PROFILE_BINDING_STORAGE_INVALID")
	bindingSQL(t, db, "UPDATE access_vlan_profile_bindings SET vlan_tag=? WHERE port_id=?", applied, object.ManagementID)
	detach := func(actor, revision string) (AccessVLANProfileBinding, error) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		previous, err := DetachAccessVLANProfileBinding(ctx, tx, actor, object.ManagementID, revision, key)
		if err != nil {
			return AccessVLANProfileBinding{}, err
		}
		return previous, tx.Commit()
	}
	_, err = detach(other, persisted.Revision)
	bindingCode(t, err, "PROFILE_BINDING_NOT_FOUND")
	_, err = detach(owner, repository.NewID())
	bindingCode(t, err, "PROFILE_BINDING_REVISION_CHANGED")
	bindingSQL(t, db, "INSERT INTO operation_protections VALUES(?,'port.vlan',?)", object.ManagementID, review.TransactionID)
	_, err = detach(owner, persisted.Revision)
	bindingCode(t, err, "FIELD_PROTECTED")
	bindingSQL(t, db, "DELETE FROM operation_protections WHERE resource_id=?", object.ManagementID)
	removed, err := detach(owner, persisted.Revision)
	if err != nil || removed != persisted {
		t.Fatal("explicit detach failed to return the exact prior binding", removed, err)
	}
	current, err := AccessVLANProfileBindingIsCurrent(ctx, db, owner, persisted.Revision)
	if err != nil || current {
		t.Fatal("detached binding still looks current", current, err)
	}
	history, err := ReadAccessVLANProfileApplication(ctx, db, owner, review.TransactionID, key)
	if err != nil || history.AppliedTag != applied || history.Origin.ProfileRevision != review.ProfileRevision {
		t.Fatal("detach discarded the immutable confirmation", history, err)
	}
}
