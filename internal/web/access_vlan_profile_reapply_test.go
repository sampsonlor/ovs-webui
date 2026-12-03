package web

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/migrations"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	_ "modernc.org/sqlite"
)

func TestBoundReapplyUsesOriginalPrivateRecipeRevision(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.ToSlash(filepath.Join(t.TempDir(), "web.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, migration := range migrations.For(repository.Web) {
		if _, err = db.ExecContext(ctx, migration.SQL); err != nil {
			t.Fatal(err)
		}
	}
	owner, profile, older, newer := repository.NewID(), repository.NewID(), repository.NewID(), repository.NewID()
	for index, revision := range []string{older, newer} {
		if _, err = db.ExecContext(ctx, "INSERT INTO access_vlan_profile_revisions VALUES(?,?,?,?,?,?)",
			owner, profile, index+1, revision, "synthetic revision", 120+index); err != nil {
			t.Fatal(err)
		}
	}
	selection := profileDraftSelection{ProfileID: profile, ProfileRevision: older}
	if _, err = currentDraftProfile(ctx, db, owner, selection); err == nil || err.Error() != "PROFILE_REVISION_CHANGED" {
		t.Fatal("ordinary staging selected a superseded revision", err)
	}
	selection.BindingRevision = repository.NewID()
	got, err := currentDraftProfile(ctx, db, owner, selection)
	if err != nil || got.Revision != older || got.Tag != 120 || got.Version != 1 {
		t.Fatal("explicit reapply did not read the exact older owner revision", got, err)
	}
	if _, err = currentDraftProfile(ctx, db, repository.NewID(), selection); err == nil || err.Error() != "NOT_FOUND" {
		t.Fatal("reapply exposed another owner's private revision", err)
	}
}
