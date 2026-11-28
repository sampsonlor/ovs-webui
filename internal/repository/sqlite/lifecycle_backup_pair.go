package sqlite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
)

// BackupPairIdentity identifies a pair and exact component metadata that were
// verified at VerifiedAt. It carries no source authentication, native OVS
// checkpoint, live generation binding, or proof of recoverability.
type BackupPairIdentity struct {
	PairID, ManifestSHA256 string
	VerifiedAt             time.Time
}

// VerifyBackupPairIdentity is an offline evidence collection operation. It
// verifies both archives and their exact canonical manifest under outputRoot.
func VerifyBackupPairIdentity(ctx context.Context, outputRoot, id string) (BackupPairIdentity, error) {
	manifest, err := VerifyBackupPair(ctx, outputRoot, id)
	if err != nil {
		return BackupPairIdentity{}, err
	}
	if ctx.Err() != nil {
		return BackupPairIdentity{}, repository.ErrCanceled
	}
	return backupPairIdentity(manifest, time.Now().UTC())
}

func backupPairIdentity(manifest BackupPairManifest, at time.Time) (BackupPairIdentity, error) {
	// VerifyBackupPair already requires this encoding to be byte-for-byte
	// equal to the on-disk declaration, including the terminal newline.
	data, err := boundedPairJSON(manifest)
	if err != nil {
		return BackupPairIdentity{}, err
	}
	sum := sha256.Sum256(data)
	return BackupPairIdentity{
		PairID: manifest.ID, ManifestSHA256: hex.EncodeToString(sum[:]), VerifiedAt: at,
	}, nil
}
