package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
)

type profileDraftSelection struct {
	ProfileID       string `json:"profile_id"`
	ProfileRevision string `json:"profile_revision"`
	BindingRevision string `json:"binding_revision,omitempty"`
}

func currentDraftProfile(ctx context.Context, q accessVLANProfileQuery, owner string, request profileDraftSelection) (accessVLANProfile, error) {
	if request.BindingRevision != "" {
		return accessVLANProfileBy(ctx, q, owner, request.ProfileID, request.ProfileRevision)
	}
	p, err := accessVLANProfileBy(ctx, q, owner, request.ProfileID, "")
	if err != nil {
		return p, err
	}
	if p.Revision != request.ProfileRevision {
		return p, apitypes.Fail(409, "PROFILE_REVISION_CHANGED")
	}
	return p, nil
}

func (w *Workspace) checkBoundProfileDraft(ctx context.Context, s publicapi.Subject, target candidate.Binding,
	p accessVLANProfile, revision string) error {
	binding, err := w.readWorkspaceProfileBinding(ctx, s, target.ManagementID)
	if err != nil {
		if workspaceProfileBindingMissing(err) {
			return apitypes.Fail(409, "PROFILE_REAPPLY_BINDING_CHANGED")
		}
		return err
	}
	if binding.Object != target || binding.Revision != revision ||
		binding.ProfileID != p.ID || binding.ProfileRevision != p.Revision || binding.Tag != p.Tag {
		return apitypes.Fail(409, "PROFILE_REAPPLY_BINDING_CHANGED")
	}
	return w.store.Read(ctx, func(ctx context.Context, db *sql.Conn) error {
		return requireNoProfileOverride(ctx, db, s.ID, binding)
	})
}

type workspaceProfileBinding struct {
	State           string            `json:"state"`
	Object          candidate.Binding `json:"object"`
	Revision        string            `json:"revision"`
	ProfileID       string            `json:"profile_id"`
	ProfileRevision string            `json:"profile_revision"`
	Tag             int               `json:"vlan_tag"`
}

func workspaceProfileBindingMissing(err error) bool {
	var problem *apitypes.Problem
	if !errors.As(authError(err), &problem) {
		return false
	}
	return problem.Code == "PROFILE_BINDING_NOT_FOUND" || problem.Code == "PROFILE_BINDING_TARGET_UNAVAILABLE" ||
		(problem.Status == 404 && problem.Code == "NOT_FOUND")
}

func (w *Workspace) readWorkspaceProfileBinding(ctx context.Context, s publicapi.Subject, portID string) (binding workspaceProfileBinding, err error) {
	reply, err := w.auth.ReadAuth(ctx, s.Credential, authn.Query{Method: "GET",
		URI: "/api/v1/ports/" + portID + "/access-vlan-profile-binding"})
	if err != nil {
		return binding, err
	}
	if reply.Status != 200 || json.Unmarshal(reply.Body, &binding) != nil || binding.State != "attached" ||
		binding.Object.ManagementID != portID || !validProfileOverridePort(binding.Object) || !apitypes.ManagementID(binding.Revision) ||
		!apitypes.ManagementID(binding.ProfileID) || !apitypes.ManagementID(binding.ProfileRevision) || !validProfileOverrideTag(binding.Tag) {
		return workspaceProfileBinding{}, apitypes.Fail(503, "PROFILE_BINDING_RESPONSE_INVALID")
	}
	return binding, nil
}

func (w *Workspace) loadDraftProfile(ctx context.Context, owner string, request profileDraftSelection) (accessVLANProfile, error) {
	var p accessVLANProfile
	err := w.store.Read(ctx, func(ctx context.Context, db *sql.Conn) error {
		var err error
		p, err = currentDraftProfile(ctx, db, owner, request)
		return err
	})
	return p, err
}

func (w *Workspace) readProfileDraftTarget(ctx context.Context, s publicapi.Subject, portID string) (*candidate.AccessVLANProfileTarget, error) {
	reply, err := w.readWorkspaceInventory(ctx, s, "/api/v1/ports/"+portID, nil)
	if err != nil {
		return nil, err
	}
	var port struct {
		Target     *candidate.AccessVLANProfileTarget `json:"access_vlan_profile_target"`
		ID         string                             `json:"management_id"`
		Native     string                             `json:"ovs_uuid"`
		Generation string                             `json:"instance_generation"`
		Source     struct {
			Freshness string `json:"freshness"`
		} `json:"source"`
	}
	if reply.Status != 200 || json.Unmarshal(reply.Body, &port) != nil || port.ID != portID ||
		!apitypes.ManagementID(port.Generation) || !apitypes.UUID(port.Native) || port.Source.Freshness != "fresh" {
		return nil, apitypes.Fail(503, "PROFILE_TARGET_UNAVAILABLE")
	}
	if port.Target == nil || port.Target.Object != (candidate.Binding{
		Table: "Port", ManagementID: portID, OVSUUID: port.Native, Generation: port.Generation,
	}) {
		return nil, apitypes.Fail(409, "PROFILE_TARGET_NOT_ELIGIBLE")
	}
	return port.Target, nil
}

func (w *Workspace) readAccessVLANProfileDraft(ctx context.Context, s publicapi.Subject, q publicapi.Query) (publicapi.Response, error) {
	var out publicapi.Response
	capabilities := workspaceDraftCapabilities("stageAccessVLANProfileDraft")
	if err := w.authorize(ctx, s, capabilities...); err != nil {
		return out, err
	}
	target, err := w.readProfileDraftTarget(ctx, s, q.Path["port_id"])
	if err != nil {
		return out, err
	}
	if err = w.authorize(ctx, s, capabilities...); err != nil {
		return out, err
	}
	selection := profileDraftSelection{
		ProfileID: q.Values.Get("profile_id"), ProfileRevision: q.Values.Get("profile_revision"),
		BindingRevision: q.Values.Get("binding_revision"),
	}
	p, err := w.loadDraftProfile(ctx, s.ID, selection)
	if err != nil {
		return out, err
	}
	e, err := w.envelope(ctx, s.ID)
	if err != nil {
		return out, err
	}
	if !candidate.CanStageAccessVLANProfile(e.Candidate) {
		return out, apitypes.Fail(409, "PROFILE_CANDIDATE_NOT_EMPTY")
	}
	if e.Candidate.Generation != nil && *e.Candidate.Generation != target.Object.Generation {
		return out, apitypes.Fail(409, "GENERATION_RECONCILIATION_REQUIRED")
	}
	if selection.BindingRevision != "" {
		if err = w.checkBoundProfileDraft(ctx, s, target.Object, p, selection.BindingRevision); err != nil {
			return out, err
		}
	}
	if target.CurrentTag == p.Tag {
		return out, apitypes.Fail(409, "PROFILE_ALREADY_MATCHES")
	}
	out.Status = 200
	out.Body, err = json.Marshal(struct {
		Profile   accessVLANProfile                  `json:"profile"`
		Target    *candidate.AccessVLANProfileTarget `json:"target"`
		Candidate string                             `json:"candidate_id"`
		Revision  string                             `json:"candidate_revision"`
		Binding   string                             `json:"binding_revision,omitempty"`
	}{p, target, e.Candidate.ID, e.Candidate.Revision, selection.BindingRevision})
	return out, err
}
