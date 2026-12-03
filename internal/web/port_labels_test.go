package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/migrations"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func requirePortLabelProblem(t *testing.T, err error, code string) {
	t.Helper()
	var problem *apitypes.Problem
	if !errors.As(err, &problem) || problem.Code != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
}

func portLabelDatabase(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(migrations.For(repository.Web)[0].SQL); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestUserPortLabelScopeRequiresFreshManagerPortIdentity(t *testing.T) {
	owner, port, generation := repository.NewID(), repository.NewID(), repository.NewID()
	body := map[string]any{
		"resource_kind": "port", "id": port, "management_id": port, "instance_generation": generation,
		"source": map[string]any{"provider_id": "ovsdb", "authority": "ovsdb", "freshness": "fresh",
			"confidence": "proven", "observed_at": "2026-12-02T11:04:52.123Z"},
	}
	read := func(status int, value map[string]any) (portLabelScope, error) {
		t.Helper()
		wire, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return verifiedPortLabelScope(owner, port, authn.Response{Status: status, Body: wire})
	}
	got, err := read(200, body)
	if err != nil || got != (portLabelScope{owner: owner, port: port, generation: generation}) {
		t.Fatal("exact current inventory scope was withheld", err)
	}
	for field, invalid := range map[string]any{"resource_kind": "interface", "id": repository.NewID(),
		"management_id": repository.NewID(), "instance_generation": nil, "source": false} {
		old := body[field]
		body[field] = invalid
		_, err = read(200, body)
		requirePortLabelProblem(t, err, "PORT_LABEL_SCOPE_UNAVAILABLE")
		body[field] = old
	}
	for field, invalid := range map[string]string{"provider_id": "browser", "authority": "unknown",
		"freshness": "stale", "confidence": "partial", "observed_at": "unavailable"} {
		source := body["source"].(map[string]any)
		old := source[field]
		source[field] = invalid
		_, err = read(200, body)
		requirePortLabelProblem(t, err, "PORT_LABEL_SCOPE_UNAVAILABLE")
		source[field] = old
	}
	_, err = read(404, body)
	requirePortLabelProblem(t, err, "PORT_LABEL_SCOPE_UNAVAILABLE")
	_, err = read(503, body)
	requirePortLabelProblem(t, err, "PORT_LABEL_SCOPE_UNAVAILABLE")
}

func TestUserPortLabelCommandRequiresExplicitBoundedInput(t *testing.T) {
	requestID := apitypes.RequestID(time.Now())
	generation := repository.NewID()
	makeBody := func(label any) []byte {
		b, err := json.Marshal(map[string]any{"request_id": requestID, "expected_generation": generation, "label": label})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, wanted := range []string{"", "机房南区", strings.Repeat("网", maxPortLabelLength)} {
		got, err := parsePortLabelCommand(makeBody(wanted), requestID, generation)
		if err != nil || got != wanted {
			t.Fatal("valid bounded label was refused", err)
		}
	}
	for _, invalid := range []any{nil, 2, " trailing ", "two\nlines", "two\tfields", "two\u2028lines", strings.Repeat("网", maxPortLabelLength+1)} {
		_, err := parsePortLabelCommand(makeBody(invalid), requestID, generation)
		requirePortLabelProblem(t, err, "INVALID_PORT_LABEL")
	}
	valid := string(makeBody("Core"))
	for _, invalid := range []string{
		strings.Replace(valid, `,"label":"Core"`, "", 1),
		strings.TrimSuffix(valid, "}") + `,"label":"duplicate"}`,
		strings.TrimSuffix(valid, "}") + `,"owner_id":"untrusted"}`,
	} {
		_, err := parsePortLabelCommand([]byte(invalid), requestID, generation)
		requirePortLabelProblem(t, err, "INVALID_PORT_LABEL")
	}
	_, err := parsePortLabelCommand([]byte(valid), apitypes.RequestID(time.Now()), generation)
	requirePortLabelProblem(t, err, "IDEMPOTENCY_KEY_MISMATCH")
	_, err = parsePortLabelCommand([]byte(valid), requestID, repository.NewID())
	requirePortLabelProblem(t, err, "PORT_LABEL_SCOPE_CHANGED")
	_, err = parsePortLabelCommand([]byte(valid), requestID, "")
	requirePortLabelProblem(t, err, "PORT_LABEL_SCOPE_UNAVAILABLE")
}

func TestUserPortLabelsFenceOwnerPortGenerationAndStaleETags(t *testing.T) {
	db := portLabelDatabase(t)
	ctx := context.Background()
	scope := portLabelScope{owner: repository.NewID(), port: repository.NewID(), generation: repository.NewID()}
	read := func(s portLabelScope) portLabelView {
		t.Helper()
		record, err := loadPortLabels(ctx, db, s)
		if err != nil {
			t.Fatal(err)
		}
		return record.view(s)
	}
	write := func(s portLabelScope, label, etag string, commit bool) (portLabelView, error) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		view, err := writePortLabel(ctx, tx, s, label, etag)
		if err == nil && commit {
			err = tx.Commit()
		}
		return view, err
	}
	etag := func(view portLabelView) string { return `"` + view.Revision + `"` }
	empty := read(scope)
	created, err := write(scope, "Rack 1", etag(empty), true)
	if err != nil || created.Label != "Rack 1" || created.Revision == empty.Revision {
		t.Fatal("create failed", err)
	}
	unchanged, err := write(scope, "Rack 1", etag(created), true)
	if err != nil || unchanged != created {
		t.Fatal("a same-value save changed state", err)
	}
	for _, denied := range []string{etag(empty), "W/" + etag(created), "*", ""} {
		_, err = write(scope, "wrong update", denied, true)
		requirePortLabelProblem(t, err, "ETAG_MISMATCH")
	}
	for _, unrelated := range []portLabelScope{
		{owner: repository.NewID(), port: scope.port, generation: scope.generation},
		{owner: scope.owner, port: repository.NewID(), generation: scope.generation},
		{owner: scope.owner, port: scope.port, generation: repository.NewID()},
	} {
		view := read(unrelated)
		if view.Label != "" || view.Revision == created.Revision {
			t.Fatal("unrelated scope inherited a label")
		}
		_, err = write(unrelated, "mis-scoped", etag(created), true)
		requirePortLabelProblem(t, err, "ETAG_MISMATCH")
	}
	if _, err = write(scope, "uncommitted", etag(created), false); err != nil || read(scope) != created {
		t.Fatal("rolled-back mutation escaped transaction", err)
	}
	cleared, err := write(scope, "", etag(created), true)
	if err != nil || cleared.Label != "" || cleared.Revision == empty.Revision || read(scope) != cleared {
		t.Fatal("clear resurrected the original empty-state ETag", err)
	}
	_, err = write(scope, "replay older empty state", etag(empty), true)
	requirePortLabelProblem(t, err, "ETAG_MISMATCH")
}

func TestUserPortLabelsBoundStoredDocumentsAndWithholdCorruption(t *testing.T) {
	db := portLabelDatabase(t)
	ctx := context.Background()
	scope := portLabelScope{owner: repository.NewID(), port: repository.NewID(), generation: repository.NewID()}
	key := portLabelPrefix + scope.generation
	doc := portLabelDocument{Revision: repository.NewID(), Labels: map[string]string{}}
	for i := 0; i < maxPortLabels; i++ {
		doc.Labels[repository.NewID()] = "full"
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO metadata VALUES('label',?,?,?)", scope.owner, key, b); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = writePortLabel(ctx, tx, scope, "overflow", `"`+doc.view(scope).Revision+`"`); tx.Rollback() != nil {
		t.Fatal("failed to close capacity test transaction")
	}
	requirePortLabelProblem(t, err, "PORT_LABEL_CAPACITY_REACHED")
	for _, invalid := range [][]byte{
		[]byte(strings.Repeat(" ", maxPortLabelDocument+1)),
		[]byte(`{"revision":"invalid","labels":{}}`),
		[]byte(`{"revision":"` + doc.Revision + `","labels":null}`),
		[]byte(`{"revision":"` + doc.Revision + `","labels":{"bad-port":"hidden"}}`),
	} {
		if _, err = db.Exec("UPDATE metadata SET document=? WHERE kind='label' AND owner_id=? AND id=?", invalid, scope.owner, key); err != nil {
			t.Fatal(err)
		}
		_, err = loadPortLabels(ctx, db, scope)
		requirePortLabelProblem(t, err, "PORT_LABEL_STORAGE_INVALID")
	}
}

func TestUserPortLabelDocumentBudgetDoesNotBlockExistingLabels(t *testing.T) {
	db := portLabelDatabase(t)
	ctx := context.Background()
	known := portLabelScope{owner: repository.NewID(), port: repository.NewID(), generation: repository.NewID()}
	open := portLabelScope{owner: repository.NewID(), port: known.port, generation: known.generation}
	doc := portLabelDocument{Revision: repository.NewID(), Labels: map[string]string{known.port: "before"}}
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO metadata VALUES('label',?,?,?)", known.owner, portLabelPrefix+known.generation, body); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`
		WITH RECURSIVE slots(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM slots WHERE n < ?)
		INSERT INTO metadata(kind,owner_id,id,document)
		SELECT 'label','capacity-fixture',? || n,X'7B7D' FROM slots
	`, maxPortLabelDocuments-1, portLabelPrefix); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	empty := portLabelDocument{}.view(open)
	_, err = writePortLabel(ctx, tx, open, "overflow", `"`+empty.Revision+`"`)
	requirePortLabelProblem(t, err, "PORT_LABEL_CAPACITY_REACHED")
	got, err := writePortLabel(ctx, tx, known, "after", `"`+doc.view(known).Revision+`"`)
	if err != nil || got.Label != "after" {
		t.Fatal("editing an existing assignment at capacity should succeed", err)
	}
}
