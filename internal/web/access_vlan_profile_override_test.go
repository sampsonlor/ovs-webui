package web

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/migrations"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
	_ "modernc.org/sqlite"
)

func TestWorkspaceOverrideRevisionAndReapplyMutualExclusion(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(t.TempDir(), "web.db"))+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range migrations.For(repository.Web) {
		exec(step.SQL)
	}
	owner, epoch := repository.NewID(), repository.NewID()
	binding := workspaceProfileBinding{Revision: repository.NewID(), Tag: 120,
		Object: candidate.Binding{Table: "Port", ManagementID: repository.NewID(), Generation: repository.NewID(), OVSUUID: repository.NewID()}}
	tag, target := 121, strings.Repeat("a", 64)
	accept := profileOverrideCommand{Action: "accept-current", ObservedTag: &tag, TargetRevision: &target}
	write := func(revision string, command profileOverrideCommand) (profileOverrideView, error) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := requests.Command{Principal: owner, Epoch: epoch, ID: apitypes.RequestID(time.Now()), Precondition: `"` + revision + `"`}
		view, err := writeProfileOverride(ctx, tx, c, binding, command)
		if err != nil {
			return view, err
		}
		return view, tx.Commit()
	}
	accepted, err := write(binding.Revision, accept)
	if err != nil || accepted.EventID == nil || *accepted.OverrideTag != tag {
		t.Fatal("accept failed", accepted, err)
	}
	if err = requireNoProfileOverride(ctx, db, owner, binding); err == nil || err.Error() != "PROFILE_OVERRIDE_CLEAR_REQUIRED" {
		t.Fatal("accept-first allowed reapply staging", err)
	}
	replaced := binding
	replaced.Revision = repository.NewID()
	if view, err := loadProfileOverride(ctx, db, owner, replaced); err != nil || view.OverrideTag != nil || view.EventID != nil {
		t.Fatal("new binding inherited an old private override", view, err)
	}
	cleared, err := write(accepted.Revision, profileOverrideCommand{Action: "clear"})
	if err != nil || cleared.OverrideTag != nil || cleared.Revision == binding.Revision {
		t.Fatal("clear did not advance the empty state", cleared, err)
	}
	if _, err = write(binding.Revision, accept); err == nil || err.Error() != "PROFILE_OVERRIDE_REVISION_CHANGED" {
		t.Fatal("stale empty revision survived accept and clear", err)
	}
	if err = requireNoProfileOverride(ctx, db, owner, binding); err != nil {
		t.Fatal("cleared override blocked pinned reapply", err)
	}
	envelope := candidate.Envelope{Owner: owner, Epoch: epoch, Candidate: candidate.Candidate{
		ID: repository.NewID(), Revision: repository.NewID(), State: "dirty",
		Intents: []candidate.StoredIntent{{AccessVLANProfile: &candidate.AccessVLANProfileOrigin{BindingRevision: binding.Revision}}},
	}}
	raw, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO candidate_workspaces VALUES(?,?,?,?,?)", owner, envelope.Candidate.ID, envelope.Candidate.Revision, envelope.Sequence, raw)
	if _, err = write(cleared.Revision, accept); err == nil || err.Error() != "PROFILE_OVERRIDE_REAPPLY_IN_PROGRESS" {
		t.Fatal("stage-first allowed an override mutation", err)
	}
	var events int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM access_vlan_profile_override_events").Scan(&events); err != nil || events != 2 {
		t.Fatal("failed mutations left events", events, err)
	}
	event, err := scanProfileOverrideEvent(db.QueryRowContext(ctx, "SELECT "+profileOverrideEventFields+
		" FROM access_vlan_profile_override_events e WHERE e.id=?", cleared.Revision))
	if err != nil || event.Object != binding.Object || event.Action != "clear" || event.PriorTag == nil ||
		*event.PriorTag != tag || event.Tag != nil || event.OwnerID != owner || event.RequestEpoch != epoch {
		t.Fatal("invalid durable clear event", event, err)
	}
}
