package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/execution"
	"github.com/sampsonlor/ovs-webui/internal/migrations"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

// ReadCurrentVLANCheckpoint reads one owning principal's rolling record in an
// already-open Manager read view. It never treats a retired generation as
// current or substitutes an older checkpoint for the actual singleton.
func ReadCurrentVLANCheckpoint(ctx context.Context, q checkpointQuery, owner, id string) (VLANCheckpoint, string, error) {
	if !apitypes.ManagementID(owner) || id != "" && !apitypes.ManagementID(id) {
		return VLANCheckpoint{}, "", repository.ErrInvalid
	}
	source := vlanCheckpointSource{manifest: VLANCheckpointManifest{
		Format: checkpointFormat, EvidenceScope: checkpointScope, SourceSchema: len(migrations.For(repository.Manager)),
	}}
	var confirmedAt, sequence int64
	var executionPlan, journal []byte
	err := q.QueryRowContext(ctx, `
		SELECT l.transaction_id,l.generation,l.confirmed_at_ms,j.sequence,m.database_id,m.software_version,
		       json_extract(CAST(i.evidence AS TEXT),'$.root'),json_extract(CAST(i.evidence AS TEXT),'$.schema'),
		       l.document,
		       CASE WHEN json_valid(CAST(f.document AS TEXT))
		            THEN json_extract(CAST(f.document AS TEXT),'$.plan') END,
		       CASE WHEN length(j.document) BETWEEN 1 AND 327680 THEN j.document END
		FROM last_known_good l
		JOIN field_executions f ON f.id=l.transaction_id AND f.state='succeeded' AND f.updated_at_ms=l.confirmed_at_ms
		JOIN safe_applies s ON s.id=l.transaction_id AND s.state='confirmed' AND s.owner_id=f.owner_id
		JOIN transaction_journal j ON j.transaction_id=l.transaction_id AND j.state='confirmed'
		JOIN inventory_state i ON i.singleton=1 AND i.generation=l.generation AND i.state='confirmed'
		    AND i.restore_required=0 AND i.pending_digest=''
		JOIN database_meta m ON m.singleton=1 AND m.kind='manager'
		WHERE l.singleton=1 AND f.owner_id=? AND (?='' OR l.transaction_id=?)`, owner, id, id).Scan(
		&source.manifest.TransactionID, &source.manifest.InstanceGeneration, &confirmedAt, &sequence,
		&source.manifest.SourceDatabaseID, &source.manifest.SourceSoftware, &source.root, &source.schema,
		&source.document, &executionPlan, &journal)
	if errors.Is(err, sql.ErrNoRows) {
		return VLANCheckpoint{}, "", repository.ErrNotFound
	}
	if err != nil {
		return VLANCheckpoint{}, "", repository.ErrUnavailable
	}
	var recorded execution.Record
	revision := strconv.FormatInt(sequence, 10)
	if confirmedAt <= 0 || sequence <= 0 || json.Unmarshal(journal, &recorded) != nil ||
		recorded.ID != source.manifest.TransactionID || recorded.Owner != owner ||
		recorded.Generation != source.manifest.InstanceGeneration || recorded.Sequence != revision ||
		recorded.State != "succeeded" || recorded.Updated.UnixMilli() != confirmedAt ||
		recorded.Outcome.Commit != "committed" || recorded.Outcome.Applied != "applied" ||
		len(executionPlan) == 0 || sha256.Sum256(executionPlan) != sha256.Sum256(source.document) {
		return VLANCheckpoint{}, "", repository.ErrUnavailable
	}
	source.manifest.ConfirmedAt = time.UnixMilli(confirmedAt).UTC()
	checkpoint, err := source.projectActive(ctx, q)
	return checkpoint, revision, err
}
