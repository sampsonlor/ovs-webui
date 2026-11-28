package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/ipc"
)

// ReviewedBackupPair authorizes a verified archive for one preflight's exact
// before-instance and target. It carries no archive integrity or origin proof.
type ReviewedBackupPair struct {
	identity DurablePairIdentity
	scope    RecoveryEvidenceScope
}

func ParseReviewedBackupPair(data []byte, approvedSHA256 string) (ReviewedBackupPair, error) {
	if len(data) > 16<<10 {
		return ReviewedBackupPair{}, ErrInvalidReview
	}
	var document struct {
		Format               string `json:"format"`
		PairID               string `json:"pair_id"`
		PairManifestSHA256   string `json:"pair_manifest_sha256"`
		GenerationID         string `json:"expected_generation_id"`
		SchemaSHA256         string `json:"expected_schema_sha256"`
		RootUUID             string `json:"expected_ovsdb_root_uuid"`
		TargetManifestSHA256 string `json:"target_manifest_sha256"`
	}
	checksum := sha256.Sum256(data)
	if hex.EncodeToString(checksum[:]) != approvedSHA256 || ipc.DecodeStrict(data, &document) != nil ||
		document.Format != "ovs-webui.lifecycle-pair-use.v1" || !generationID.MatchString(document.PairID) ||
		!digest(document.PairManifestSHA256) || !generationID.MatchString(document.GenerationID) ||
		!digest(document.SchemaSHA256) || !apitypes.UUID(document.RootUUID) || !digest(document.TargetManifestSHA256) {
		return ReviewedBackupPair{}, ErrInvalidReview
	}
	return ReviewedBackupPair{
		identity: DurablePairIdentity{PairID: document.PairID, ManifestSHA256: document.PairManifestSHA256},
		scope: RecoveryEvidenceScope{
			GenerationID: document.GenerationID, SchemaSHA256: document.SchemaSHA256,
			RootUUID: document.RootUUID, TargetManifestSHA256: document.TargetManifestSHA256,
		},
	}, nil
}

func (review ReviewedBackupPair) PairID() string { return review.identity.PairID }

func (review ReviewedBackupPair) Matches(scope RecoveryEvidenceScope, pair DurablePairIdentity) bool {
	return review.identity.PairID != "" && review.identity == pair && review.scope == scope
}
