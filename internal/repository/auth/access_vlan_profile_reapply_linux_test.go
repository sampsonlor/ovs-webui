package auth

import (
	"encoding/json"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	plan "github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/executions"
	"github.com/sampsonlor/ovs-webui/internal/safety"
)

func verifyPinnedProfileReapply(t *testing.T, r *Repository, owner authn.LoginResult, staged plan.Envelope,
	snapshot plan.Snapshot, proof executions.AccessVLANProfileApplication, bindingRevision string) (authn.Command, apitypes.Result) {
	t.Helper()
	portID := proof.Port.ManagementID
	port := snapshot.Ports[portID]
	mutate := func(envelope plan.Envelope, path string, payload map[string]any, tag int) (plan.Envelope, error) {
		cmd := request(t, r, "PATCH", path, payload, `"`+envelope.Candidate.Revision+`"`)
		cmd.Epoch = envelope.Epoch
		return r.PrepareCandidate(testContext, owner.Grant, plan.PrepareRequest{Envelope: envelope, Command: cmd, ProfileVLANTag: tag})
	}
	empty, err := mutate(staged, "/candidate", map[string]any{"operation": "discard"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	drifted := port
	drifted.VLAN.Tag = planPointer(proof.AppliedTag + 1)
	snapshot.Ports[portID] = drifted
	target, ok := plan.AccessVLANProfileTargetFor(drifted, snapshot.Schema)
	if !ok {
		t.Fatal("fixture lost its native reapply target")
	}
	profilePath := "/ports/" + portID + "/access-vlan-profile-draft"
	payload := map[string]any{"profile_id": proof.Origin.ProfileID, "profile_revision": proof.Origin.ProfileRevision,
		"target_revision": target.Revision, "binding_revision": bindingRevision}
	payload["profile_revision"] = repository.NewID()
	_, err = mutate(empty, profilePath, payload, proof.AppliedTag)
	wantCode(t, err, "PROFILE_REAPPLY_BINDING_CHANGED")
	payload["profile_revision"] = proof.Origin.ProfileRevision
	payload["target_revision"] = proof.Origin.TargetRevision
	_, err = mutate(empty, profilePath, payload, proof.AppliedTag)
	wantCode(t, err, "PROFILE_TARGET_CHANGED")
	payload["target_revision"] = target.Revision
	_, err = mutate(empty, profilePath, payload, proof.AppliedTag+2)
	wantCode(t, err, "PROFILE_REAPPLY_BINDING_CHANGED")
	reapply, err := mutate(empty, profilePath, payload, proof.AppliedTag)
	if err != nil || len(reapply.Candidate.Intents) != 1 {
		t.Fatal("staging pinned reapply failed", reapply, err)
	}
	intent := reapply.Candidate.Intents[0]
	if intent.AccessVLANProfile == nil || intent.AccessVLANProfile.BindingRevision != bindingRevision ||
		intent.AccessVLANProfile.ProfileRevision != proof.Origin.ProfileRevision || intent.Object != proof.Port ||
		intent.Value.Tag == nil || *intent.Value.Tag != proof.AppliedTag {
		t.Fatal("staging did not retain exact pinned provenance", intent)
	}
	ordinary := plan.Intent{ID: repository.NewID(), Operation: intent.Operation, Object: intent.Object, Value: intent.Value}
	_, err = mutate(reapply, "/candidate", map[string]any{"operation": "stage", "intents": []plan.Intent{ordinary}}, 0)
	wantCode(t, err, "PROFILE_REAPPLY_RESTAGE_REQUIRED")
	valid, err := r.ValidateCandidate(testContext, owner.Grant, validationRequest(reapply, owner.Claims.RequestEpoch))
	if err != nil {
		t.Fatal(err)
	}
	if result := readPlanValidation(t, r, owner.Grant, reapply, valid.Receipt.Resource.ID); !result.Usable {
		t.Fatal("current reapply could not be validated", result)
	}
	bindingPath := "/ports/" + portID + "/access-vlan-profile-binding"
	if _, err = r.ExecuteAuth(testContext, owner.Grant, request(t, r, "PATCH", bindingPath, map[string]any{}, `"`+bindingRevision+`"`)); err != nil {
		t.Fatal(err)
	}
	v := readPlanValidation(t, r, owner.Grant, reapply, valid.Receipt.Resource.ID)
	if v.Usable || len(v.Invalidations) == 0 || v.Invalidations[0].Code != "PROFILE_REAPPLY_BINDING_CHANGED" {
		t.Fatal("detachment did not invalidate the validation", v)
	}
	id := planRequestID()
	body, _ := json.Marshal(map[string]any{"request_id": id, "candidate_id": reapply.Candidate.ID, "candidate_revision": reapply.Candidate.Revision,
		"validation_id": v.ID, "mode": "safe-apply", "reason": "Detach must invalidate the reviewed reapply"})
	_, err = r.AdmitSafeApply(testContext, owner.Grant, safety.Request{Envelope: reapply, Reservation: repository.NewID(),
		Command: authn.Command{Method: "POST", URI: "/api/v1/transactions", RequestID: id, Epoch: owner.Claims.RequestEpoch, Payload: body}})
	wantCode(t, err, "PROFILE_REAPPLY_BINDING_CHANGED")

	snapshot.Ports[portID] = port
	target, ok = plan.AccessVLANProfileTargetFor(port, snapshot.Schema)
	if !ok {
		t.Fatal("fixture could not restore the original access observation")
	}
	attach := request(t, r, "POST", bindingPath, map[string]any{
		"object": proof.Port, "profile_id": proof.Origin.ProfileID, "profile_revision": proof.Origin.ProfileRevision,
		"transaction_id": proof.TransactionID, "target_revision": target.Revision,
	}, "")
	result, err := r.ExecuteAuth(testContext, owner.Grant, attach)
	if err != nil || result.Receipt.Resource == nil || result.Receipt.Resource.ID == bindingRevision {
		t.Fatal("new attachment did not get a distinct revision", result, err)
	}
	return attach, result
}
