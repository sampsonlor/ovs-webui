//go:build linux

package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net/url"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	plan "github.com/sampsonlor/ovs-webui/internal/candidate"
	plannerInventory "github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/executions"
	"github.com/sampsonlor/ovs-webui/internal/safety"
	"github.com/sampsonlor/ovs-webui/internal/tlscontrol"
)

type confirmedProfilePortCapture struct {
	*planProvider
	selection plannerInventory.ConfirmedProfilePortSelection
}

func (p *confirmedProfilePortCapture) ReadConfirmedProfilePorts(_ context.Context, _ url.Values, _ authn.Claims, _ *authn.PortLabelSelection, selection plannerInventory.ConfirmedProfilePortSelection) (any, error) {
	p.selection = selection
	return nil, apitypes.Fail(422, "PROFILE_PORT_SELECTION_CAPTURED")
}

func TestFormalValidationProfileApplicationRequiresOwnerConfirmationAndExactPort(t *testing.T) {
	r, _ := fixture(t)
	root := login(t, r, "admin", true)
	createUser(t, r, root, "profile-reader", roleID(t, r, root, "Reader"))
	createUser(t, r, root, "profile-owner", roleID(t, r, root, "NetworkAdmin"))
	admin := login(t, r, "profile-owner", true)
	other := login(t, r, "profile-reader", false)
	empty, inventory, intent := planSetup(t, r, admin)
	p := inventory.snapshot.Ports[intent.Object.ManagementID]
	p.Members, p.MemberKindsSupported = []string{repository.NewID()}, true
	inventory.snapshot.Ports[intent.Object.ManagementID] = p
	if err := r.store.Write(testContext, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO generations VALUES(?,?,?)", p.Binding.Generation, []byte("{}"), 1); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO inventory_state(singleton,generation,state,reason,evidence) VALUES(1,?,'confirmed','fixture',?)",
			p.Binding.Generation, []byte("{}")); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO identities VALUES(?,?,?,?,?)",
			p.Binding.ManagementID, p.Binding.Generation, "Port", p.Binding.OVSUUID, "active")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	target, ok := plan.AccessVLANProfileTargetFor(p, inventory.snapshot.Schema)
	if !ok {
		t.Fatal("missing eligible target")
	}
	origin := plan.AccessVLANProfileOrigin{
		ProfileID: repository.NewID(), ProfileRevision: repository.NewID(), TargetRevision: target.Revision,
	}
	stageID := planRequestID()
	body, _ := json.Marshal(map[string]any{
		"request_id": stageID, "profile_id": origin.ProfileID, "profile_revision": origin.ProfileRevision, "target_revision": origin.TargetRevision,
	})
	staged, err := r.PrepareCandidate(testContext, admin.Grant, plan.PrepareRequest{
		Envelope: empty, ProfileVLANTag: 20, Command: authn.Command{
			Method: "PATCH", URI: "/api/v1/ports/" + p.Binding.ManagementID + "/access-vlan-profile-draft",
			RequestID: stageID, Epoch: empty.Epoch, Precondition: `"` + empty.Candidate.Revision + `"`, Payload: body,
		},
	})
	if err != nil || staged.Verify(r.key, admin.Claims.PrincipalID) != nil || len(staged.Candidate.Intents) != 1 ||
		staged.Candidate.Intents[0].AccessVLANProfile == nil || *staged.Candidate.Intents[0].AccessVLANProfile != origin {
		t.Fatal("Manager did not seal exact Profile provenance", err)
	}
	untrusted := staged
	untrusted.Candidate.Intents = append([]plan.StoredIntent{}, staged.Candidate.Intents...)
	tampered := origin
	tampered.ProfileRevision = repository.NewID()
	untrusted.Candidate.Intents[0].AccessVLANProfile = &tampered
	if _, err := r.ValidateCandidate(testContext, admin.Grant, validationRequest(untrusted, admin.Claims.RequestEpoch)); err == nil {
		t.Fatal("altered recipe revision preserved Manager authority")
	}

	validated, err := r.ValidateCandidate(testContext, admin.Grant, validationRequest(staged, admin.Claims.RequestEpoch))
	if err != nil {
		t.Fatal(err)
	}
	id := planRequestID()
	body, _ = json.Marshal(map[string]any{
		"request_id": id, "candidate_id": staged.Candidate.ID, "candidate_revision": staged.Candidate.Revision,
		"validation_id": validated.Receipt.Resource.ID, "mode": "safe-apply", "reason": "synthetic profile regression",
	})
	provider := &safeTestProvider{}
	provider.applied.Store(true)
	clock := tlscontrol.Now()
	engine := safeConfigure(t, r, provider, &safeTestProbe{}, &clock)
	transaction := safeAdmit(t, r, engine, admin, safety.Request{
		Envelope: staged, Reservation: repository.NewID(), Command: authn.Command{
			Method: "POST", URI: "/api/v1/transactions", Epoch: admin.Claims.RequestEpoch, RequestID: id, Payload: body,
		},
	})
	query := authn.Query{Method: "GET", URI: "/api/v1/transactions/" + transaction + "/access-vlan-profile-evidence"}
	_, err = r.ReadAuth(testContext, admin.Grant, query)
	wantCode(t, err, "PROFILE_APPLICATION_NOT_FOUND")
	picker := &confirmedProfilePortCapture{planProvider: inventory}
	r.inventory = picker
	filter := "/api/v1/ports?confirmed_profile_id=" + origin.ProfileID + "&confirmed_profile_revision="
	readProfileSelection := func(grant, revision string, want map[string]string) {
		t.Helper()
		picker.selection = plannerInventory.ConfirmedProfilePortSelection{}
		_, err := r.ReadAuth(testContext, grant, authn.Query{Method: "GET", URI: filter + revision})
		wantCode(t, err, "PROFILE_PORT_SELECTION_CAPTURED")
		if picker.selection.Generation != p.Binding.Generation || picker.selection.Profile != origin.ProfileID ||
			picker.selection.Revision != revision || !maps.Equal(picker.selection.Ports, want) {
			t.Fatal("unexpected private Profile selection", picker.selection)
		}
	}
	readProfileSelection(admin.Grant, origin.ProfileRevision, nil)
	state, err := engine.Read(testContext, transaction)
	if err != nil {
		t.Fatal(err)
	}
	cmd := request(t, r, "POST", "/transactions/"+transaction+"/decisions", map[string]any{"decision": "confirm", "expected_sequence": state.Sequence}, "")
	if _, err = r.ExecuteAuth(testContext, admin.Grant, cmd); err != nil {
		t.Fatal(err)
	}
	_, err = r.ReadAuth(testContext, other.Grant, query)
	wantCode(t, err, "NOT_FOUND")
	matched := map[string]string{p.Binding.ManagementID: p.Binding.OVSUUID}
	readProfileSelection(admin.Grant, origin.ProfileRevision, matched)
	readProfileSelection(admin.Grant, repository.NewID(), nil)
	readProfileSelection(other.Grant, origin.ProfileRevision, nil)

	readApplied := func(expectedState string, expectedTag *int) executions.AccessVLANProfileApplication {
		t.Helper()
		result, err := r.ReadAuth(testContext, admin.Grant, query)
		if err != nil {
			t.Fatal(err)
		}
		var evidence struct {
			Proof      executions.AccessVLANProfileApplication `json:"proof"`
			Comparison plan.AccessVLANProfileTagComparison     `json:"comparison"`
		}
		if err := json.Unmarshal(result.Body, &evidence); err != nil {
			t.Fatal(err)
		}
		got := evidence.Comparison.ObservedTag
		if evidence.Proof.Origin != origin || evidence.Proof.Port != p.Binding || evidence.Proof.TransactionID != transaction ||
			evidence.Proof.ValidationID != validated.Receipt.Resource.ID || evidence.Proof.AppliedTag != 20 ||
			evidence.Comparison.State != expectedState || (got == nil) != (expectedTag == nil) || (got != nil && *got != *expectedTag) {
			t.Fatal("incorrect immutable or current Profile evidence", string(result.Body))
		}
		return evidence.Proof
	}
	first := readApplied("drifted", planPointer(10))
	readProfileSelection(admin.Grant, origin.ProfileRevision, matched)
	current := p
	current.VLAN.Tag = planPointer(20)
	inventory.snapshot.Ports[p.Binding.ManagementID] = current
	if readApplied("matches", planPointer(20)) != first {
		t.Fatal("a later observation changed historical evidence")
	}
	bindingCommand, attachedBinding := verifyAccessVLANProfileBindingCommands(t, r, root, admin, other, first, inventory.snapshot)
	if readApplied("matches", planPointer(20)) != first {
		t.Fatal("explicit attachment and detachment rewrote the confirmed application")
	}
	bindingCommand, attachedBinding = verifyPinnedProfileReapply(t, r, admin, staged, inventory.snapshot, first, attachedBinding.Receipt.Resource.ID)
	current.Authority = "externally-controlled"
	inventory.snapshot.Ports[p.Binding.ManagementID] = current
	readApplied("unsupported", nil)
	current = p
	current.Binding.OVSUUID = repository.NewID()
	inventory.snapshot.Ports[p.Binding.ManagementID] = current
	readApplied("unknown", nil)
	inventory.snapshot.Ports[p.Binding.ManagementID] = p
	if err = r.store.Write(testContext, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE identities SET state='retired' WHERE management_id=?", p.Binding.ManagementID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	bindingPath := "/ports/" + p.Binding.ManagementID + "/access-vlan-profile-binding"
	_, err = r.ReadAuth(testContext, admin.Grant, authn.Query{Method: "GET", URI: "/api/v1" + bindingPath})
	wantCode(t, err, "NOT_FOUND")
	replay, err := r.ExecuteAuth(testContext, admin.Grant, bindingCommand)
	if err != nil || !replay.Replayed || replay.Receipt.CorrelationID != attachedBinding.Receipt.CorrelationID {
		t.Fatal("retirement hid the actor's immutable completed receipt", err)
	}
	requireProfileBindingReceipt(t, r, admin, attachedBinding.Receipt, "historical-resource")
	_, err = r.ExecuteAuth(testContext, admin.Grant, request(t, r, "PATCH", bindingPath, map[string]any{}, `"`+attachedBinding.Receipt.Resource.ID+`"`))
	wantCode(t, err, "PROFILE_BINDING_TARGET_UNAVAILABLE")
	readProfileSelection(admin.Grant, origin.ProfileRevision, nil)
	if err = r.store.Write(testContext, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE inventory_state SET restore_required=1 WHERE singleton=1")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	readApplied("unknown", nil)
}
