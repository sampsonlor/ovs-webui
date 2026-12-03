package executions

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
)

const accessVLANManagedField = "Port.tag"

type AccessVLANProfileReference struct {
	Owner, ID, Revision string
}

type AccessVLANProfileBinding struct {
	Port          candidate.Binding
	Profile       AccessVLANProfileReference
	Revision      string
	ManagedField  string
	Tag           int
	TransactionID string
	BoundAt       time.Time
}

type AccessVLANProfileBindingReview struct {
	Port                          candidate.Binding
	ProfileID, ProfileRevision    string
	TransactionID, TargetRevision string
}

type AccessVLANProfileBindingComparison struct {
	Native   candidate.AccessVLANProfileTagComparison
	Revision string
}

// Compare keeps current native evidence independent from the latest recipe
// reference, which must come from the same owner's current Web catalog.
func (binding AccessVLANProfileBinding) Compare(view candidate.Snapshot, latest *AccessVLANProfileReference) AccessVLANProfileBindingComparison {
	out := AccessVLANProfileBindingComparison{
		Native:   candidate.CompareAccessVLANProfileTag(binding.Port, binding.Tag, view),
		Revision: "unknown",
	}
	if out.Native.State == "matches" {
		out.Native.State = "in-sync"
	}
	if latest != nil && latest.Owner == binding.Profile.Owner && latest.ID == binding.Profile.ID &&
		apitypes.ManagementID(latest.Revision) {
		out.Revision = "outdated"
		if latest.Revision == binding.Profile.Revision {
			out.Revision = "current"
		}
	}
	return out
}

// ReadAccessVLANProfileBinding queries explicit associations for the exact
// active Port. A caller still needs current capabilities and live evidence.
func ReadAccessVLANProfileBinding(ctx context.Context, q evidence.Query, owner, portID string, key []byte) (AccessVLANProfileBinding, error) {
	if !apitypes.ManagementID(owner) || !apitypes.ManagementID(portID) {
		return AccessVLANProfileBinding{}, apitypes.Fail(422, "INVALID_PROFILE_BINDING")
	}
	out := AccessVLANProfileBinding{Port: candidate.Binding{Table: "Port", ManagementID: portID}}
	var boundAt int64
	var active int
	err := q.QueryRowContext(ctx, `
		SELECT b.generation,b.ovs_uuid,b.owner_id,b.revision,b.profile_id,b.profile_revision,
		       b.managed_field,b.vlan_tag,b.transaction_id,b.bound_at_ms,coalesce(s.singleton,0)
		FROM access_vlan_profile_bindings b
		LEFT JOIN identities i ON i.management_id=b.port_id AND i.generation=b.generation AND i.ovs_uuid=b.ovs_uuid
		     AND i.table_name='Port' AND i.state='active'
		LEFT JOIN inventory_state s ON s.generation=i.generation AND s.state='confirmed' AND s.restore_required=0
		WHERE b.port_id=? AND b.owner_id=?
	`, portID, owner).Scan(&out.Port.Generation, &out.Port.OVSUUID, &out.Profile.Owner,
		&out.Revision, &out.Profile.ID, &out.Profile.Revision,
		&out.ManagedField, &out.Tag, &out.TransactionID, &boundAt, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessVLANProfileBinding{}, apitypes.Fail(404, "PROFILE_BINDING_NOT_FOUND")
	}
	if err != nil {
		return AccessVLANProfileBinding{}, err
	}
	if !validAccessVLANProfileBinding(out) || boundAt <= 0 {
		return AccessVLANProfileBinding{}, apitypes.Fail(503, "PROFILE_BINDING_STORAGE_INVALID")
	}
	if active != 1 {
		return AccessVLANProfileBinding{}, apitypes.Fail(503, "PROFILE_BINDING_TARGET_UNAVAILABLE")
	}
	proof, err := ReadAccessVLANProfileApplication(ctx, q, owner, out.TransactionID, key)
	if err != nil {
		return AccessVLANProfileBinding{}, err
	}
	if proof.Port != out.Port || proof.Origin.ProfileID != out.Profile.ID ||
		proof.Origin.ProfileRevision != out.Profile.Revision || proof.AppliedTag != out.Tag ||
		boundAt < proof.ConfirmedAt.UnixMilli() {
		return AccessVLANProfileBinding{}, apitypes.Fail(503, "PROFILE_BINDING_STORAGE_INVALID")
	}
	out.BoundAt = time.UnixMilli(boundAt).UTC()
	return out, nil
}

func validAccessVLANProfileBinding(binding AccessVLANProfileBinding) bool {
	return binding.Port.Table == "Port" && apitypes.ManagementID(binding.Port.ManagementID) &&
		apitypes.ManagementID(binding.Port.Generation) && apitypes.UUID(binding.Port.OVSUUID) &&
		apitypes.ManagementID(binding.Profile.Owner) && apitypes.ManagementID(binding.Profile.ID) &&
		apitypes.ManagementID(binding.Profile.Revision) && apitypes.ManagementID(binding.Revision) &&
		apitypes.ManagementID(binding.TransactionID) && binding.ManagedField == accessVLANManagedField &&
		binding.Tag >= 1 && binding.Tag <= 4094
}

// CreateAccessVLANProfileBinding is separate from confirmation. The explicit
// owner command authorizes the actor and commits its audit and receipt together
// with this row. Initial activation pins a current native match.
func CreateAccessVLANProfileBinding(ctx context.Context, tx *sql.Tx, owner string, review AccessVLANProfileBindingReview,
	view candidate.Snapshot, key []byte, now time.Time) (AccessVLANProfileBinding, error) {
	if !apitypes.ManagementID(owner) || !apitypes.ManagementID(review.TransactionID) ||
		!apitypes.ManagementID(review.ProfileID) || !apitypes.ManagementID(review.ProfileRevision) {
		return AccessVLANProfileBinding{}, apitypes.Fail(422, "INVALID_PROFILE_BINDING")
	}
	proof, err := ReadAccessVLANProfileApplication(ctx, tx, owner, review.TransactionID, key)
	if err != nil {
		return AccessVLANProfileBinding{}, err
	}
	if proof.Port != review.Port || proof.Origin.ProfileID != review.ProfileID ||
		proof.Origin.ProfileRevision != review.ProfileRevision {
		return AccessVLANProfileBinding{}, apitypes.Fail(409, "PROFILE_BINDING_REVIEW_CHANGED")
	}
	target, eligible := candidate.AccessVLANProfileTargetFor(view.Ports[review.Port.ManagementID], view.Schema)
	if !eligible || view.Generation != review.Port.Generation || target.Object != review.Port ||
		target.Revision != review.TargetRevision || target.CurrentTag != proof.AppliedTag {
		return AccessVLANProfileBinding{}, apitypes.Fail(409, "PROFILE_BINDING_TARGET_CHANGED")
	}
	boundAt := now.UnixMilli()
	binding := AccessVLANProfileBinding{
		Port: proof.Port, Profile: AccessVLANProfileReference{Owner: owner, ID: proof.Origin.ProfileID, Revision: proof.Origin.ProfileRevision},
		Revision: repository.NewID(), ManagedField: accessVLANManagedField, Tag: proof.AppliedTag,
		TransactionID: proof.TransactionID, BoundAt: time.UnixMilli(boundAt).UTC(),
	}
	if !validAccessVLANProfileBinding(binding) || boundAt <= 0 || now.Before(proof.ConfirmedAt) {
		return AccessVLANProfileBinding{}, apitypes.Fail(503, "PROFILE_BINDING_STORAGE_INVALID")
	}
	var active int
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM identities i JOIN inventory_state s ON s.generation=i.generation
		WHERE i.management_id=? AND i.generation=? AND i.ovs_uuid=? AND i.table_name='Port'
		AND i.state='active' AND s.state='confirmed' AND s.restore_required=0
	`, binding.Port.ManagementID, binding.Port.Generation, binding.Port.OVSUUID).Scan(&active); err != nil {
		return AccessVLANProfileBinding{}, err
	}
	if active != 1 {
		return AccessVLANProfileBinding{}, apitypes.Fail(409, "PROFILE_BINDING_TARGET_CHANGED")
	}
	if err := requireProfileBindingUnprotected(ctx, tx, binding.Port.ManagementID); err != nil {
		return AccessVLANProfileBinding{}, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO access_vlan_profile_bindings(port_id,generation,ovs_uuid,owner_id,revision,profile_id,
		       profile_revision,managed_field,vlan_tag,transaction_id,bound_at_ms)
		VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(port_id) DO NOTHING
	`, binding.Port.ManagementID, binding.Port.Generation, binding.Port.OVSUUID, owner, binding.Revision, binding.Profile.ID,
		binding.Profile.Revision, binding.ManagedField, binding.Tag, binding.TransactionID, boundAt)
	if err != nil {
		return AccessVLANProfileBinding{}, err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return AccessVLANProfileBinding{}, err
	}
	if inserted != 1 {
		return AccessVLANProfileBinding{}, apitypes.Fail(409, "PROFILE_BINDING_EXISTS")
	}
	return binding, nil
}

func DetachAccessVLANProfileBinding(ctx context.Context, tx *sql.Tx, owner, portID, revision string, key []byte) (AccessVLANProfileBinding, error) {
	binding, err := ReadAccessVLANProfileBinding(ctx, tx, owner, portID, key)
	if err != nil {
		return AccessVLANProfileBinding{}, err
	}
	if revision != binding.Revision {
		return AccessVLANProfileBinding{}, apitypes.Fail(412, "PROFILE_BINDING_REVISION_CHANGED")
	}
	// The Safe Apply writer holds this protection from admission through
	// settlement. A bound reapply must not lose its authority mid-dispatch.
	if err := requireProfileBindingUnprotected(ctx, tx, portID); err != nil {
		return AccessVLANProfileBinding{}, err
	}
	result, err := tx.ExecContext(ctx, `
		DELETE FROM access_vlan_profile_bindings WHERE port_id=? AND owner_id=? AND revision=?
	`, portID, owner, revision)
	if err != nil {
		return AccessVLANProfileBinding{}, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return AccessVLANProfileBinding{}, err
	}
	if count != 1 {
		return AccessVLANProfileBinding{}, apitypes.Fail(412, "PROFILE_BINDING_REVISION_CHANGED")
	}
	return binding, nil
}

func requireProfileBindingUnprotected(ctx context.Context, q evidence.Query, portID string) error {
	var protected int
	if err := q.QueryRowContext(ctx, `
		SELECT count(*) FROM operation_protections
		WHERE resource_id=? AND field_path IN ('port.vlan','port.bond','object.lifecycle')
	`, portID).Scan(&protected); err != nil {
		return err
	}
	if protected != 0 {
		return apitypes.Fail(409, "FIELD_PROTECTED")
	}
	return nil
}

// AccessVLANProfileBindingIsCurrent scopes a retained receipt without reading
// native configuration or allowing a retired identity back into inventory.
func AccessVLANProfileBindingIsCurrent(ctx context.Context, q evidence.Query, owner, revision string) (bool, error) {
	var current int
	err := q.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM access_vlan_profile_bindings b
			JOIN identities i ON i.management_id=b.port_id AND i.generation=b.generation AND i.ovs_uuid=b.ovs_uuid
			JOIN inventory_state s ON s.generation=i.generation
			WHERE b.owner_id=? AND b.revision=? AND i.table_name='Port' AND i.state='active'
			AND s.state='confirmed' AND s.restore_required=0)
	`, owner, revision).Scan(&current)
	return current == 1, err
}
