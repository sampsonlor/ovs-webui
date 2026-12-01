package auth

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/provider/ovsdb"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestOpenFlowObserveProviderCannotAdmitWrites(t *testing.T) {
	r, _ := fixture(t)
	admin := login(t, r, "admin", true)
	if _, err := r.CheckAuth(t.Context(), admin.Grant, authn.Check{Capability: "openflow.manage"}); err != nil {
		t.Fatal("test actor does not have the reserved OpenFlow capability", err)
	}
	r.WithOpenFlow(&ovsdb.OpenFlowObserver{})
	binding := map[string]any{
		"table": "Bridge", "management_id": repository.NewID(),
		"ovs_uuid": repository.NewID(), "instance_generation": repository.NewID(),
	}
	counts := func() [4]int {
		t.Helper()
		var rows [4]int
		if err := r.store.Read(t.Context(), func(ctx context.Context, q *sql.Conn) error {
			return q.QueryRowContext(ctx, `
				SELECT (SELECT count(*) FROM api_receipts), (SELECT count(*) FROM evidence_jobs),
				       (SELECT count(*) FROM evidence_records WHERE collection='event'),
				       (SELECT count(*) FROM evidence_records WHERE collection='audit')`).
				Scan(&rows[0], &rows[1], &rows[2], &rows[3])
		}); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	before := counts()
	for _, test := range []struct {
		path string
		body map[string]any
	}{
		{"/openflow/preflights", map[string]any{
			"object": binding, "operation": "flow.add", "specification_artifact_id": repository.NewID(),
		}},
		{"/openflow/commands", map[string]any{
			"object": binding, "validation_id": repository.NewID(), "expected_revision": "qualified-synthetic-revision",
		}},
	} {
		input := request(t, r, http.MethodPost, test.path, test.body, "")
		op, _, _, err := r.operation(input.Method, input.URI)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := op.Decode(input.Payload); err != nil {
			t.Fatalf("%s did not present a valid reserved command: %v", test.path, err)
		}
		out, err := r.ExecuteAuth(t.Context(), admin.Grant, input)
		wantCode(t, err, "DOMAIN_SERVICE_UNAVAILABLE")
		if out.Status != 0 || len(out.Body) != 0 {
			t.Fatalf("%s returned an admission response: %+v", test.path, out)
		}
	}
	if after := counts(); after != before {
		t.Fatalf("Observe-only OpenFlow changed receipt, job, event, or audit counts: %v to %v", before, after)
	}
}
