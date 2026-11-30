package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	plan "github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/configtransfer"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
)

const restoreVLANCheckpointOperation = "restoreVLANCheckpointToCandidate"

type vlanCheckpointRestoreRequest struct {
	ID         string              `json:"checkpoint_id"`
	SHA256     string              `json:"checkpoint_sha256"`
	Generation string              `json:"expected_generation"`
	Mapping    vlanTransferMapping `json:"mapping"`
}

// Resolve the reviewed source and destination in the final Manager transaction.
// The signed result uses the same exact VLAN planner as a configuration import.
func (r *Repository) buildVLANCheckpointRestore(ctx context.Context, tx *sql.Tx, claims authn.Claims, e plan.Envelope, requestID string, reviewed vlanCheckpointRestoreRequest) (plan.Command, plan.Snapshot, error) {
	checkpoint, _, err := sqlite.ReadCurrentVLANCheckpoint(ctx, tx, claims.PrincipalID, reviewed.ID)
	if errors.Is(err, repository.ErrNotFound) || errors.Is(err, sqlite.ErrCheckpointScope) {
		return plan.Command{}, plan.Snapshot{}, apitypes.Fail(409, "CHECKPOINT_REVIEW_CHANGED")
	}
	if err != nil {
		return plan.Command{}, plan.Snapshot{}, apitypes.Fail(503, "CHECKPOINT_EVIDENCE_UNAVAILABLE")
	}
	port := checkpoint.Recovery.Ports[0]
	if checkpoint.Manifest.InstanceGeneration != reviewed.Generation || checkpoint.SHA256 != reviewed.SHA256 ||
		port.Binding.ManagementID != reviewed.Mapping.Source {
		return plan.Command{}, plan.Snapshot{}, apitypes.Fail(409, "CHECKPOINT_REVIEW_CHANGED")
	}
	if err := checkRefs(ctx, tx, claims, []apitypes.Ref{{Kind: "interface", ID: reviewed.Mapping.Member}}); err != nil {
		return plan.Command{}, plan.Snapshot{}, err
	}
	bindings, err := vlanTransferBindings(ctx, tx, claims, []string{reviewed.Mapping.Destination})
	if err != nil {
		return plan.Command{}, plan.Snapshot{}, err
	}
	document, err := json.Marshal(checkpoint.Recovery)
	if err != nil {
		return plan.Command{}, plan.Snapshot{}, apitypes.Fail(503, "CHECKPOINT_EVIDENCE_UNAVAILABLE")
	}
	mappings := []configtransfer.Mapping{{SourceID: reviewed.Mapping.Source, DestinationID: reviewed.Mapping.Destination,
		DestinationMemberID: reviewed.Mapping.Member}}
	cmd, snapshot, err := r.prepareVLANTransfer(ctx, e, requestID, document, reviewed.Generation, true, false, mappings, bindings)
	if err == nil && snapshot.Schema != checkpoint.Recovery.SchemaDigest {
		return plan.Command{}, plan.Snapshot{}, apitypes.Fail(409, "CHECKPOINT_REVIEW_CHANGED")
	}
	return cmd, snapshot, err
}

func readVLANCheckpointView(ctx context.Context, q querier, claims authn.Claims, id string, query url.Values) (any, error) {
	if err := require(claims, "inventory.read", false, 0); err != nil {
		return nil, err
	}
	if query.Get("cursor") != "" {
		return nil, apitypes.Fail(410, "CURSOR_EXPIRED")
	}
	checkpoint, sequence, err := sqlite.ReadCurrentVLANCheckpoint(ctx, q, claims.PrincipalID, id)
	page := map[string]any{"items": []any{}, "next_cursor": nil, "truncated": false, "instance_generation": nil}
	if errors.Is(err, repository.ErrNotFound) || errors.Is(err, sqlite.ErrCheckpointScope) {
		if id != "" {
			return nil, apitypes.Fail(404, "NOT_FOUND")
		}
		page["snapshot_id"] = repository.NewID()
		return page, nil
	}
	if err != nil {
		return nil, apitypes.Fail(503, "CHECKPOINT_EVIDENCE_UNAVAILABLE")
	}
	manifest, port := checkpoint.Manifest, checkpoint.Recovery.Ports[0]
	item := map[string]any{
		"id": manifest.TransactionID, "resource_kind": "checkpoint", "sequence": sequence,
		"state": "confirmed", "instance_generation": manifest.InstanceGeneration, "allowed_actions": []string{},
		"sha256": checkpoint.SHA256, "scope": port.Shape,
		"source": map[string]any{"provider_id": "mgrd", "authority": "durable-evidence", "observed_at": manifest.ConfirmedAt,
			"freshness": "fresh", "confidence": "proven"},
		"port_ref":      apitypes.Ref{Kind: "port", ID: port.Binding.ManagementID},
		"interface_ref": apitypes.Ref{Kind: "interface", ID: port.Member.ManagementID},
	}
	if id != "" {
		return item, nil
	}
	page["snapshot_id"], page["instance_generation"] = manifest.TransactionID, manifest.InstanceGeneration
	filter := strings.ToLower(query.Get("filter"))
	if strings.Contains(manifest.TransactionID, filter) || strings.Contains(string(port.Shape), filter) {
		page["items"] = []any{item}
	}
	return page, nil
}
