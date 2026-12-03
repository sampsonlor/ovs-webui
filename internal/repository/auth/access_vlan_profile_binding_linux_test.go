//go:build linux

package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	plan "github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/executions"
)

func bindingReceiptURI(receipt apitypes.Receipt) string {
	return "/api/v1/requests/" + receipt.RequestID + "?" + url.Values{"domain": {"management"}, "epoch": {receipt.Epoch}}.Encode()
}

func requireProfileBindingReceipt(t *testing.T, r *Repository, owner authn.LoginResult, stored apitypes.Receipt, effect string) {
	t.Helper()
	resp, err := r.ReadAuth(testContext, owner.Grant, authn.Query{Method: "GET", URI: bindingReceiptURI(stored)})
	if err != nil {
		t.Fatal(err)
	}
	var got apitypes.Receipt
	if resp.Status != 200 || json.Unmarshal(resp.Body, &got) != nil || got.RequestID != stored.RequestID || got.State != "completed" ||
		got.CorrelationID != stored.CorrelationID || got.Effect != effect {
		t.Fatal("incorrect management receipt", string(resp.Body))
	}
	if effect == "historical-resource" && got.Resource != nil ||
		effect == "linked-resource" && (got.Resource == nil || *got.Resource != *stored.Resource) {
		t.Fatal("incorrect receipt resource scope", got.Resource)
	}
}

func verifyAccessVLANProfileBindingCommands(t *testing.T, r *Repository, root, owner, other authn.LoginResult,
	proof executions.AccessVLANProfileApplication, snapshot plan.Snapshot) (authn.Command, apitypes.Result) {
	t.Helper()
	path := "/ports/" + proof.Port.ManagementID + "/access-vlan-profile-binding"
	query := authn.Query{Method: "GET", URI: "/api/v1" + path}
	target, eligible := plan.AccessVLANProfileTargetFor(snapshot.Ports[proof.Port.ManagementID], snapshot.Schema)
	if !eligible || target.CurrentTag != proof.AppliedTag {
		t.Fatal("fixture did not supply the exact confirmed live target")
	}
	payload := map[string]any{"object": proof.Port, "profile_id": proof.Origin.ProfileID, "profile_revision": proof.Origin.ProfileRevision,
		"transaction_id": proof.TransactionID, "target_revision": target.Revision}
	attachedRequest := request(t, r, "POST", path, payload, "")
	_, err := r.ReadAuth(testContext, owner.Grant, query)
	wantCode(t, err, "PROFILE_BINDING_NOT_FOUND")
	_, err = r.ExecuteAuth(testContext, other.Grant, attachedRequest)
	wantCode(t, err, "CAPABILITY_DENIED")
	_, err = r.ExecuteAuth(testContext, root.Grant, attachedRequest)
	wantCode(t, err, "NOT_FOUND")
	if err = r.store.Write(testContext, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			CREATE TRIGGER fixture_reject_profile_audit BEFORE INSERT ON evidence_records
			WHEN new.operation='attachAccessVLANProfileBinding'
			BEGIN SELECT raise(ABORT,'fixture rejected attach audit'); END
		`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = r.ExecuteAuth(testContext, owner.Grant, attachedRequest); err == nil {
		t.Fatal("attach succeeded when its Audit could not commit")
	}
	_, err = r.ReadAuth(testContext, owner.Grant, query)
	wantCode(t, err, "PROFILE_BINDING_NOT_FOUND")
	uncommitted := apitypes.Receipt{RequestID: attachedRequest.RequestID, Epoch: attachedRequest.Epoch}
	_, err = r.ReadAuth(testContext, owner.Grant, authn.Query{Method: "GET", URI: bindingReceiptURI(uncommitted)})
	wantCode(t, err, "NOT_FOUND")
	if err = r.store.Write(testContext, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DROP TRIGGER fixture_reject_profile_audit")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	attached, err := r.ExecuteAuth(testContext, owner.Grant, attachedRequest)
	if err != nil || attached.Status != 201 || attached.Receipt.State != "completed" || attached.Receipt.Job != nil ||
		attached.Receipt.Resource == nil || attached.Receipt.Resource.Kind != accessVLANProfileBindingKind {
		t.Fatal("explicit attach did not atomically return a durable result", attached, err)
	}
	requireProfileBindingReceipt(t, r, owner, attached.Receipt, "linked-resource")
	_, err = r.ReadAuth(testContext, root.Grant, query)
	wantCode(t, err, "PROFILE_BINDING_NOT_FOUND")
	_, err = r.ReadAuth(testContext, root.Grant, authn.Query{Method: "GET", URI: bindingReceiptURI(attached.Receipt)})
	wantCode(t, err, "NOT_FOUND")
	binding, err := r.ReadAuth(testContext, owner.Grant, query)
	var view accessVLANProfileBindingView
	if err != nil || json.Unmarshal(binding.Body, &view) != nil || view.State != "attached" || view.Object != proof.Port ||
		view.ProfileRevision != proof.Origin.ProfileRevision || view.Tag != proof.AppliedTag ||
		view.Revision != attached.Receipt.Resource.ID || binding.ETag != `"`+view.Revision+`"` {
		t.Fatal("binding lost its pinned scope or ETag", string(binding.Body), err)
	}
	assertNative := func(comparison *plan.AccessVLANProfileTagComparison, state string, tag *int) {
		t.Helper()
		if comparison == nil || comparison.State != state ||
			(tag == nil) != (comparison.ObservedTag == nil) ||
			tag != nil && *comparison.ObservedTag != *tag {
			t.Fatalf("unexpected binding comparison: got %+v, want %s with tag %v", comparison, state, tag)
		}
	}
	statusQuery := authn.Query{Method: "GET", URI: query.URI + "-status"}
	verifyNative := func(port plan.Port, state string, tag *int) {
		t.Helper()
		id := proof.Port.ManagementID
		original := snapshot.Ports[id]
		snapshot.Ports[id] = port
		defer func() { snapshot.Ports[id] = original }()
		response, err := r.ReadAuth(testContext, owner.Grant, statusQuery)
		var current accessVLANProfileBindingStatus
		if err != nil || json.Unmarshal(response.Body, &current) != nil || current.Binding != view || response.ETag != "" {
			t.Fatal("native observation changed binding identity", string(response.Body), err)
		}
		assertNative(&current.NativeComparison, state, tag)
	}
	drift := snapshot.Ports[proof.Port.ManagementID]
	verifyNative(drift, "in-sync", &proof.AppliedTag)
	otherTag := proof.AppliedTag%4094 + 1
	drift.VLAN.Tag = &otherTag
	verifyNative(drift, "drifted", &otherTag)
	unsupported := drift
	unsupported.Authority = "externally-controlled"
	verifyNative(unsupported, "unsupported", nil)
	unknown := drift
	unknown.Known = false
	verifyNative(unknown, "unknown", nil)

	_, err = r.ExecuteAuth(testContext, owner.Grant, request(t, r, "POST", path, payload, ""))
	wantCode(t, err, "PROFILE_BINDING_EXISTS")
	_, err = r.ExecuteAuth(testContext, owner.Grant, request(t, r, "PATCH", path, map[string]any{}, `"`+repository.NewID()+`"`))
	wantCode(t, err, "PROFILE_BINDING_REVISION_CHANGED")
	_, err = r.ExecuteAuth(testContext, root.Grant, request(t, r, "PATCH", path, map[string]any{}, binding.ETag))
	wantCode(t, err, "PROFILE_BINDING_NOT_FOUND")

	ownerUser := "/users/" + owner.Claims.PrincipalID
	readRevision := func() string { return read(t, r, root, ownerUser)["revision"].(string) }
	replace := func(role string) {
		execute(t, r, root, "PATCH", ownerUser, map[string]any{"disabled": false, "role_ids": []string{roleID(t, r, root, role)}},
			`"`+readRevision()+`"`)
	}
	replace("Reader")
	_, err = r.ExecuteAuth(testContext, owner.Grant, attachedRequest)
	wantCode(t, err, "CAPABILITY_DENIED")
	_, err = r.ExecuteAuth(testContext, owner.Grant, request(t, r, "PATCH", path, map[string]any{}, binding.ETag))
	wantCode(t, err, "CAPABILITY_DENIED")
	_, err = r.ReadAuth(testContext, owner.Grant, authn.Query{Method: "GET", URI: bindingReceiptURI(attached.Receipt)})
	wantCode(t, err, "CAPABILITY_DENIED")
	replace("NetworkAdmin")
	detach := request(t, r, "PATCH", path, map[string]any{}, binding.ETag)
	detached, err := r.ExecuteAuth(testContext, owner.Grant, detach)
	if err != nil || detached.Status != 200 || detached.Receipt.Resource == nil || *detached.Receipt.Resource != *attached.Receipt.Resource {
		t.Fatal("detach lost the exact binding receipt", detached, err)
	}
	requireProfileBindingReceipt(t, r, owner, detached.Receipt, "historical-resource")
	requireProfileBindingReceipt(t, r, owner, attached.Receipt, "historical-resource")
	replayed, err := r.ExecuteAuth(testContext, owner.Grant, detach)
	if err != nil || !replayed.Replayed || replayed.Receipt.CorrelationID != detached.Receipt.CorrelationID {
		t.Fatal("detach replay executed a second mutation", replayed, err)
	}
	_, err = r.ReadAuth(testContext, owner.Grant, query)
	wantCode(t, err, "PROFILE_BINDING_NOT_FOUND")
	for _, receipt := range []apitypes.Receipt{attached.Receipt, detached.Receipt} {
		if err = r.store.Read(testContext, func(ctx context.Context, q *sql.Conn) error {
			var count int
			if err := q.QueryRowContext(ctx, `
				SELECT count(*) FROM evidence_records WHERE collection='audit' AND request_id=? AND correlation_id=?
				AND object_id=? AND transaction_id=? AND operation IN (?,?)
			`, receipt.RequestID, receipt.CorrelationID, proof.Port.ManagementID, proof.TransactionID,
				attachAccessVLANProfileBinding, detachAccessVLANProfileBinding).Scan(&count); err != nil {
				return err
			}
			if count != 1 {
				t.Fatalf("expected one correlated audit row, got %d", count)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	reattach := request(t, r, "POST", path, payload, "")
	current, err := r.ExecuteAuth(testContext, owner.Grant, reattach)
	if err != nil || current.Status != 201 || current.Receipt.Resource == nil || current.Receipt.Resource.ID == view.Revision {
		t.Fatal("reattachment did not establish a new immutable binding revision", current, err)
	}
	verifyProfileBindingOrphanRecovery(t, r, owner, proof, current, replace)
	reattach = request(t, r, "POST", path, payload, "")
	current, err = r.ExecuteAuth(testContext, owner.Grant, reattach)
	if err != nil || current.Status != 201 || current.Receipt.Resource == nil {
		t.Fatal("orphan release did not allow a new explicit attach after permissions returned", current, err)
	}
	return reattach, current
}
