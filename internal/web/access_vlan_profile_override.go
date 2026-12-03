package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
)

const (
	profileOverrideOperation = "changeAccessVLANProfileOverride"
	profileOverrideEventKind = "access-vlan-profile-override-event"
	profileOverrideMaxEvents = 16384
)

type profileOverrideView struct {
	Object          candidate.Binding                  `json:"object"`
	BindingRevision string                             `json:"binding_revision"`
	Revision        string                             `json:"revision"`
	PinnedTag       int                                `json:"pinned_vlan_tag"`
	OverrideTag     *int                               `json:"override_vlan_tag"`
	EventID         *string                            `json:"event_id"`
	Target          *candidate.AccessVLANProfileTarget `json:"target"`
}

type profileOverrideCommand struct {
	RequestID       string            `json:"request_id"`
	Object          candidate.Binding `json:"object"`
	BindingRevision string            `json:"binding_revision"`
	Action          string            `json:"action"`
	TargetRevision  *string           `json:"target_revision"`
	ObservedTag     *int              `json:"observed_vlan_tag"`
}

type profileOverrideEvent struct {
	ID              string            `json:"id"`
	OwnerID         string            `json:"owner_id"`
	BindingRevision string            `json:"binding_revision"`
	Object          candidate.Binding `json:"object"`
	RequestID       string            `json:"request_id"`
	RequestEpoch    string            `json:"request_epoch"`
	Action          string            `json:"action"`
	PriorTag        *int              `json:"prior_vlan_tag"`
	Tag             *int              `json:"override_vlan_tag"`
	TargetRevision  *string           `json:"target_revision"`
	CreatedAt       time.Time         `json:"created_at"`
}

const profileOverrideEventFields = `e.id,e.owner_id,e.binding_revision,e.port_id,e.generation,e.ovs_uuid,e.request_id,
	e.request_epoch,e.action,e.prior_tag,e.tag,e.target_revision,e.created_at_ms`

func validProfileOverridePort(port candidate.Binding) bool {
	return port.Table == "Port" && apitypes.ManagementID(port.ManagementID) &&
		apitypes.ManagementID(port.Generation) && apitypes.UUID(port.OVSUUID)
}

func validProfileOverrideTag(tag int) bool { return tag >= 1 && tag <= 4094 }

func scanProfileOverrideEvent(row *sql.Row) (event profileOverrideEvent, err error) {
	var created int64
	event.Object.Table = "Port"
	err = row.Scan(&event.ID, &event.OwnerID, &event.BindingRevision, &event.Object.ManagementID,
		&event.Object.Generation, &event.Object.OVSUUID, &event.RequestID, &event.RequestEpoch, &event.Action,
		&event.PriorTag, &event.Tag, &event.TargetRevision, &created)
	if err != nil {
		return event, err
	}
	_, validRequest := apitypes.RequestTime(event.RequestID)
	accept := event.Action == "accept-current" && event.Tag != nil && validProfileOverrideTag(*event.Tag) &&
		event.TargetRevision != nil && len(*event.TargetRevision) == 64
	clear := event.Action == "clear" && event.PriorTag != nil && event.Tag == nil && event.TargetRevision == nil
	if !validRequest || !apitypes.ManagementID(event.ID) || !apitypes.ManagementID(event.OwnerID) ||
		!apitypes.ManagementID(event.RequestEpoch) || !apitypes.ManagementID(event.BindingRevision) ||
		!validProfileOverridePort(event.Object) || created <= 0 || (!accept && !clear) ||
		(event.PriorTag != nil && !validProfileOverrideTag(*event.PriorTag)) {
		return profileOverrideEvent{}, apitypes.Fail(503, "PROFILE_OVERRIDE_STORAGE_INVALID")
	}
	event.CreatedAt = time.UnixMilli(created).UTC()
	return event, nil
}

func loadProfileOverride(ctx context.Context, q accessVLANProfileQuery, owner string, binding workspaceProfileBinding) (profileOverrideView, error) {
	out := profileOverrideView{Object: binding.Object, BindingRevision: binding.Revision, Revision: binding.Revision, PinnedTag: binding.Tag}
	event, err := scanProfileOverrideEvent(q.QueryRowContext(ctx, `SELECT `+profileOverrideEventFields+`
		FROM access_vlan_profile_overrides o JOIN access_vlan_profile_override_events e ON e.id=o.event_id
		WHERE o.owner_id=? AND o.binding_revision=?`, owner, binding.Revision))
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if event.OwnerID != owner || event.BindingRevision != binding.Revision || event.Object != binding.Object {
		return out, apitypes.Fail(503, "PROFILE_OVERRIDE_STORAGE_INVALID")
	}
	out.Revision, out.EventID, out.OverrideTag = event.ID, &event.ID, event.Tag
	return out, nil
}

func requireNoProfileOverride(ctx context.Context, q accessVLANProfileQuery, owner string, binding workspaceProfileBinding) error {
	view, err := loadProfileOverride(ctx, q, owner, binding)
	if err == nil && view.OverrideTag != nil {
		return apitypes.Fail(409, "PROFILE_OVERRIDE_CLEAR_REQUIRED")
	}
	return err
}

func requireNoStagedReapply(ctx context.Context, tx *sql.Tx, owner, revision string) error {
	envelope, err := loadWorkspace(ctx, tx, owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, intent := range envelope.Candidate.Intents {
		if origin := intent.AccessVLANProfile; origin != nil && origin.BindingRevision == revision {
			return apitypes.Fail(409, "PROFILE_OVERRIDE_REAPPLY_IN_PROGRESS")
		}
	}
	return nil
}

// Both override writes and reapply Candidate commits use Web's single writer.
// A cleared override retains a revised pointer, including for stale empty-state checks.
func writeProfileOverride(ctx context.Context, tx *sql.Tx, c requests.Command, binding workspaceProfileBinding,
	command profileOverrideCommand) (profileOverrideView, error) {
	current, err := loadProfileOverride(ctx, tx, c.Principal, binding)
	if err != nil {
		return current, err
	}
	if c.Precondition != `"`+current.Revision+`"` {
		return current, apitypes.Fail(412, "PROFILE_OVERRIDE_REVISION_CHANGED")
	}
	if err = requireNoStagedReapply(ctx, tx, c.Principal, binding.Revision); err != nil {
		return current, err
	}
	if command.Action == "clear" && current.OverrideTag == nil {
		return current, apitypes.Fail(409, "PROFILE_OVERRIDE_ALREADY_CLEARED")
	}
	if command.Action == "accept-current" && current.OverrideTag != nil && *current.OverrideTag == *command.ObservedTag {
		return current, apitypes.Fail(409, "PROFILE_OVERRIDE_ALREADY_ACCEPTED")
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM access_vlan_profile_override_events").Scan(&count); err != nil {
		return current, err
	}
	if count >= profileOverrideMaxEvents {
		return current, apitypes.Fail(429, "PROFILE_OVERRIDE_CAPACITY_REACHED")
	}
	id := repository.NewID()
	if _, err = tx.ExecContext(ctx, `INSERT INTO access_vlan_profile_override_events
		(id,owner_id,binding_revision,port_id,generation,ovs_uuid,request_epoch,request_id,action,prior_tag,tag,target_revision,created_at_ms)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, c.Principal, binding.Revision, binding.Object.ManagementID, binding.Object.Generation,
		binding.Object.OVSUUID, c.Epoch, c.ID, command.Action, current.OverrideTag, command.ObservedTag, command.TargetRevision, time.Now().UnixMilli()); err != nil {
		return current, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO access_vlan_profile_overrides(owner_id,binding_revision,event_id) VALUES(?,?,?)
		ON CONFLICT(owner_id,binding_revision) DO UPDATE SET event_id=excluded.event_id`, c.Principal, binding.Revision, id); err != nil {
		return current, err
	}
	current.Revision, current.EventID, current.OverrideTag = id, &id, command.ObservedTag
	return current, nil
}

func (w *Workspace) overrideBinding(ctx context.Context, s publicapi.Subject, portID, revision string) (workspaceProfileBinding, error) {
	binding, err := w.readWorkspaceProfileBinding(ctx, s, portID)
	if workspaceProfileBindingMissing(err) || (err == nil && binding.Revision != revision) {
		return workspaceProfileBinding{}, apitypes.Fail(409, "PROFILE_OVERRIDE_BINDING_CHANGED")
	}
	return binding, err
}

func overrideReplayError(err error) error {
	var problem *apitypes.Problem
	if errors.As(err, &problem) && problem.Code == "PROFILE_OVERRIDE_BINDING_CHANGED" {
		return apitypes.Fail(409, "PROFILE_OVERRIDE_RECEIPT_HISTORICAL")
	}
	return err
}

func (w *Workspace) readProfileOverride(ctx context.Context, s publicapi.Subject, q publicapi.Query) (publicapi.Response, error) {
	var out publicapi.Response
	if err := w.authorize(ctx, s, "workspace.read", "state.read"); err != nil {
		return out, err
	}
	portID, revision := q.Path["port_id"], q.Values.Get("binding_revision")
	binding, err := w.overrideBinding(ctx, s, portID, revision)
	if err != nil {
		return out, err
	}
	if q.Operation.ID == "readAccessVLANProfileOverrideEvent" {
		if err = w.authorize(ctx, s, "audit.read"); err != nil {
			return out, err
		}
		var event profileOverrideEvent
		err = w.store.Read(ctx, func(ctx context.Context, db *sql.Conn) error {
			event, err = scanProfileOverrideEvent(db.QueryRowContext(ctx, `SELECT `+profileOverrideEventFields+`
				FROM access_vlan_profile_override_events e WHERE e.id=? AND e.owner_id=? AND e.binding_revision=?`,
				q.Path["event_id"], s.ID, binding.Revision))
			return err
		})
		if errors.Is(err, repository.ErrNotFound) {
			return out, apitypes.Fail(404, "NOT_FOUND")
		}
		if err != nil {
			return out, err
		}
		if event.Object != binding.Object {
			return out, apitypes.Fail(503, "PROFILE_OVERRIDE_STORAGE_INVALID")
		}
		if _, err = w.overrideBinding(ctx, s, portID, revision); err != nil {
			return out, err
		}
		out.Body, err = json.Marshal(event)
		out.Status = 200
		return out, err
	}
	var view profileOverrideView
	err = w.store.Read(ctx, func(ctx context.Context, db *sql.Conn) error {
		view, err = loadProfileOverride(ctx, db, s.ID, binding)
		return err
	})
	if err != nil {
		return out, err
	}
	target, err := w.readProfileDraftTarget(ctx, s, portID)
	if err != nil {
		var problem *apitypes.Problem
		if !errors.As(authError(err), &problem) || (problem.Code != "PROFILE_TARGET_NOT_ELIGIBLE" && problem.Code != "PROFILE_TARGET_UNAVAILABLE") {
			return out, err
		}
	}
	if target != nil && target.Object == binding.Object {
		view.Target = target
	}
	if _, err = w.overrideBinding(ctx, s, portID, revision); err != nil {
		return out, err
	}
	out.Body, err = json.Marshal(view)
	out.Status, out.ETag = 200, `"`+view.Revision+`"`
	return out, err
}

func (w *Workspace) changeProfileOverride(ctx context.Context, s publicapi.Subject, portID string, c requests.Command) (apitypes.Result, error) {
	var out apitypes.Result
	var command profileOverrideCommand
	if c.Principal != s.ID || c.Domain != "workspace" || c.Operation != profileOverrideOperation {
		return out, apitypes.Fail(403, "OPERATION_DENIED")
	}
	if json.Unmarshal(c.Payload, &command) != nil || command.RequestID != c.ID || !validProfileOverridePort(command.Object) ||
		command.Object.ManagementID != portID || !apitypes.ManagementID(command.BindingRevision) {
		return out, profileCommandRejection(422, "INVALID_PROFILE_OVERRIDE")
	}
	accept := command.Action == "accept-current" && command.TargetRevision != nil && len(*command.TargetRevision) == 64 &&
		command.ObservedTag != nil && validProfileOverrideTag(*command.ObservedTag)
	clear := command.Action == "clear" && command.TargetRevision == nil && command.ObservedTag == nil
	if !accept && !clear {
		return out, profileCommandRejection(422, "INVALID_PROFILE_OVERRIDE")
	}
	authorize := func(ctx context.Context) error {
		return w.authorize(ctx, s, workspaceDraftCapabilities("stageAccessVLANProfileDraft")...)
	}
	prior, replayed, err := w.receipts.Replay(ctx, c, authorize)
	if err != nil {
		return out, err
	}
	if replayed {
		_, err = w.overrideBinding(ctx, s, portID, command.BindingRevision)
		if err != nil {
			return out, overrideReplayError(err)
		}
		return prior, nil
	}
	checkReview := func(ctx context.Context) (workspaceProfileBinding, error) {
		ctx, cancel := context.WithTimeout(ctx, sqlite.ReadTimeout)
		defer cancel()
		current, err := w.overrideBinding(ctx, s, portID, command.BindingRevision)
		if err != nil {
			return current, err
		}
		if current.Object != command.Object {
			return current, apitypes.Fail(409, "PROFILE_OVERRIDE_BINDING_CHANGED")
		}
		if accept {
			target, err := w.readProfileDraftTarget(ctx, s, portID)
			if err != nil {
				var problem *apitypes.Problem
				if errors.As(authError(err), &problem) &&
					(problem.Code == "PROFILE_TARGET_NOT_ELIGIBLE" || problem.Code == "PROFILE_TARGET_UNAVAILABLE") {
					return current, apitypes.Fail(409, "PROFILE_OVERRIDE_TARGET_CHANGED")
				}
				return current, err
			}
			if target.Object != current.Object || target.Revision != *command.TargetRevision ||
				target.CurrentTag != *command.ObservedTag || target.CurrentTag == current.Tag {
				return current, apitypes.Fail(409, "PROFILE_OVERRIDE_TARGET_CHANGED")
			}
			current, err = w.overrideBinding(ctx, s, portID, command.BindingRevision)
			if err != nil {
				return current, err
			}
			if current.Object != target.Object {
				return current, apitypes.Fail(409, "PROFILE_OVERRIDE_BINDING_CHANGED")
			}
		}
		return current, authorize(ctx)
	}
	out, err = w.receipts.Execute(ctx, c, authorize, func(ctx context.Context, tx *sql.Tx) (requests.Mutation, error) {
		// Fresh binding and target checks run after the receipt lookup. This
		// admission does read-only Manager calls, then writes only web.db.
		binding, err := checkReview(ctx)
		if err != nil {
			return requests.Mutation{}, err
		}
		view, err := writeProfileOverride(ctx, tx, c, binding, command)
		if err != nil {
			return requests.Mutation{}, err
		}
		if view.EventID == nil {
			return requests.Mutation{}, apitypes.Fail(503, "PROFILE_OVERRIDE_STORAGE_INVALID")
		}
		body, err := json.Marshal(view)
		return requests.Mutation{Status: 200, Body: body, Resource: &apitypes.Ref{Kind: profileOverrideEventKind, ID: *view.EventID}, Terminal: true}, err
	})
	if err == nil && out.Replayed {
		_, err = w.overrideBinding(ctx, s, portID, command.BindingRevision)
		if err != nil {
			return apitypes.Result{}, overrideReplayError(err)
		}
	}
	return out, err
}

func (w *Workspace) authorizeProfileOverrideReceipt(ctx context.Context, s publicapi.Subject, epoch, requestID string, ref *apitypes.Ref) (bool, error) {
	if ref == nil || ref.Kind != profileOverrideEventKind || !apitypes.ManagementID(ref.ID) {
		return false, apitypes.Fail(403, "RESOURCE_DENIED")
	}
	if err := w.authorize(ctx, s, "workspace.read", "state.read"); err != nil {
		return false, err
	}
	var event profileOverrideEvent
	err := w.store.Read(ctx, func(ctx context.Context, db *sql.Conn) error {
		var err error
		event, err = scanProfileOverrideEvent(db.QueryRowContext(ctx, `SELECT `+profileOverrideEventFields+`
			FROM access_vlan_profile_override_events e WHERE e.id=? AND e.owner_id=? AND e.request_epoch=? AND e.request_id=?`,
			ref.ID, s.ID, epoch, requestID))
		return err
	})
	if err != nil {
		return false, err
	}
	current, err := w.readWorkspaceProfileBinding(ctx, s, event.Object.ManagementID)
	if workspaceProfileBindingMissing(err) {
		return true, nil
	}
	return err == nil && (current.Revision != event.BindingRevision || current.Object != event.Object), err
}
