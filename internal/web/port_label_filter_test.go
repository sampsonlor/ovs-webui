package web

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestPortLabelFilterSelectsWholeOwnerAndGenerationDocument(t *testing.T) {
	db := portLabelDatabase(t)
	ctx := context.Background()
	owner, other, generation, old := repository.NewID(), repository.NewID(), repository.NewID(), repository.NewID()
	a, b, unmatched, foreign, retired := repository.NewID(), repository.NewID(), repository.NewID(), repository.NewID(), repository.NewID()
	doc := portLabelDocument{Revision: repository.NewID(), Labels: map[string]string{
		a: "RACK 北", b: "RACK 北", unmatched: "rack 北",
	}}
	for _, seed := range []struct {
		owner, generation string
		document          portLabelDocument
	}{
		{owner, generation, doc},
		{other, generation, portLabelDocument{Revision: repository.NewID(), Labels: map[string]string{foreign: "RACK 北"}}},
		{owner, old, portLabelDocument{Revision: repository.NewID(), Labels: map[string]string{retired: "RACK 北"}}},
	} {
		body, err := json.Marshal(seed.document)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("INSERT INTO metadata(kind,owner_id,id,document) VALUES('label',?,?,?)",
			seed.owner, portLabelPrefix+seed.generation, body); err != nil {
			t.Fatal(err)
		}
	}
	current, err := loadPortLabelDocument(ctx, db, owner, generation)
	if err != nil {
		t.Fatal(err)
	}
	wanted := []string{a, b}
	slices.Sort(wanted)
	key := [32]byte{1}
	selection := current.selectPorts(key, owner, generation, "RACK 北")
	if selection.PrincipalID != owner || selection.Generation != generation ||
		selection.LabelRevision != doc.Revision || !slices.Equal(selection.PortIDs, wanted) {
		t.Fatal("selection escaped owner, generation or exact match")
	}
	if different := current.selectPorts(key, owner, generation, "rack 北"); different.MatchKey == selection.MatchKey ||
		!slices.Equal(different.PortIDs, []string{unmatched}) {
		t.Fatal("selection did not bind the case-sensitive label")
	}
	if current.selectPorts(key, owner, generation, "RACK 北").MatchKey != selection.MatchKey ||
		current.selectPorts([32]byte{2}, owner, generation, "RACK 北").MatchKey == selection.MatchKey {
		t.Fatal("exact query should be stable within one Web process and unlinkable using another process key")
	}
	if empty := current.selectPorts(key, owner, generation, "absent"); empty.PortIDs == nil || len(empty.PortIDs) != 0 {
		t.Fatal("no matches did not produce an explicit empty selection")
	}
}
