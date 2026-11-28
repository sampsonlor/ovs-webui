//go:build linux

package lifecyclebackup

import (
	"context"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

func reviewedUse(ctx context.Context, path, pin string) (lifecycle.ReviewedBackupPair, bool) {
	raw, ok := runtimehost.ReadApprovedOVSLifecycleReview(ctx, path, pin)
	if !ok {
		return lifecycle.ReviewedBackupPair{}, false
	}
	review, err := lifecycle.ParseReviewedBackupPair(raw, pin)
	return review, err == nil
}

// Open independently verifies one archived backup pair. Callers must run it
// outside request handling. The returned reader performs only bounded checks.
func Open(ctx context.Context, root, reviewPath, reviewPin string) (lifecycle.RecoveryEvidenceReader, error) {
	review, ok := reviewedUse(ctx, reviewPath, reviewPin)
	if !ok {
		return nil, repository.ErrUnavailable
	}
	pair, err := sqlite.VerifyLifecycleBackupOrigin(ctx, root, review.PairID())
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, repository.ErrCanceled
	}
	return func(ctx context.Context, scope lifecycle.RecoveryEvidenceScope) lifecycle.RecoveryEvidence {
		return read(ctx, pair, reviewPath, reviewPin, scope)
	}, nil
}

func read(ctx context.Context, pair *sqlite.VerifiedLifecycleBackupPair, reviewPath, reviewPin string, scope lifecycle.RecoveryEvidenceScope) lifecycle.RecoveryEvidence {
	archive, origin, err := pair.Current(ctx)
	if err != nil || origin.GenerationID != scope.GenerationID || origin.SchemaSHA256 != scope.SchemaSHA256 || origin.RootUUID != scope.RootUUID {
		return lifecycle.RecoveryEvidence{}
	}
	archiveProof := lifecycle.Proof{State: lifecycle.ProofVerified, ObservedAt: time.Now().UTC()}
	identity := lifecycle.DurablePairIdentity{PairID: archive.PairID, ManifestSHA256: archive.ManifestSHA256}
	review, ok := reviewedUse(ctx, reviewPath, reviewPin)
	if !ok || !review.Matches(scope, identity) || ctx.Err() != nil {
		return lifecycle.RecoveryEvidence{}
	}
	useProof := lifecycle.Proof{State: lifecycle.ProofVerified, ObservedAt: time.Now().UTC()}
	return lifecycle.RecoveryEvidence{
		PairIntegrity: lifecycle.PairIntegrityObservation{Proof: archiveProof, DurablePairIdentity: identity},
		PairUse: lifecycle.PairUseObservation{
			Proof: useProof, DurablePairIdentity: identity, GenerationID: scope.GenerationID, SchemaSHA256: scope.SchemaSHA256, RootUUID: scope.RootUUID,
		},
	}
}
