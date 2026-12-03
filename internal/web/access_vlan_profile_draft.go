package web

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
)

type profileDraftSelection struct {
	ProfileID       string `json:"profile_id"`
	ProfileRevision string `json:"profile_revision"`
}

func currentDraftProfile(ctx context.Context, q accessVLANProfileQuery, owner string, request profileDraftSelection) (accessVLANProfile, error) {
	p, err := accessVLANProfileBy(ctx, q, owner, request.ProfileID, "")
	if err != nil {
		return p, err
	}
	if p.Revision != request.ProfileRevision {
		return p, apitypes.Fail(409, "PROFILE_REVISION_CHANGED")
	}
	return p, nil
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

func (w *Workspace) readAccessVLANProfileDraft(ctx context.Context, s publicapi.Subject, q publicapi.Query) (publicapi.Response, error) {
	var out publicapi.Response
	capabilities := workspaceDraftCapabilities("stageAccessVLANProfileDraft")
	if err := w.authorize(ctx, s, capabilities...); err != nil {
		return out, err
	}
	portID := q.Path["port_id"]
	reply, err := w.readWorkspaceInventory(ctx, s, "/api/v1/ports/"+portID, nil)
	if err != nil {
		return out, err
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
		return out, apitypes.Fail(503, "PROFILE_TARGET_UNAVAILABLE")
	}
	if port.Target == nil || port.Target.Object != (candidate.Binding{
		Table: "Port", ManagementID: portID, OVSUUID: port.Native, Generation: port.Generation,
	}) {
		return out, apitypes.Fail(409, "PROFILE_TARGET_NOT_ELIGIBLE")
	}
	if err = w.authorize(ctx, s, capabilities...); err != nil {
		return out, err
	}
	p, err := w.loadDraftProfile(ctx, s.ID, profileDraftSelection{
		ProfileID: q.Values.Get("profile_id"), ProfileRevision: q.Values.Get("profile_revision"),
	})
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
	if e.Candidate.Generation != nil && *e.Candidate.Generation != port.Generation {
		return out, apitypes.Fail(409, "GENERATION_RECONCILIATION_REQUIRED")
	}
	if port.Target.CurrentTag == p.Tag {
		return out, apitypes.Fail(409, "PROFILE_ALREADY_MATCHES")
	}
	out.Status = 200
	out.Body, err = json.Marshal(struct {
		Profile   accessVLANProfile                  `json:"profile"`
		Target    *candidate.AccessVLANProfileTarget `json:"target"`
		Candidate string                             `json:"candidate_id"`
		Revision  string                             `json:"candidate_revision"`
	}{p, port.Target, e.Candidate.ID, e.Candidate.Revision})
	return out, err
}
