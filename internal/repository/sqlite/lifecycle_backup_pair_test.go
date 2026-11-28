package sqlite

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLifecycleBackupPairIdentityUsesExactCanonicalBytes(t *testing.T) {
	manifest := exampleBackupPair()
	at := time.Now().UTC()
	identity, err := backupPairIdentity(manifest, at)
	raw, canonicalErr := boundedPairJSON(manifest)
	if err != nil || canonicalErr != nil || identity.PairID != manifest.ID || identity.VerifiedAt != at ||
		identity.ManifestSHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) {
		t.Fatalf("identity did not use verified canonical bytes: %+v, %v", identity, err)
	}
	manifest.Web.BackupManifest.SHA256 = strings.Repeat("1", 64)
	changed, err := backupPairIdentity(manifest, at.Add(time.Second))
	if err != nil || changed.PairID != identity.PairID || changed.ManifestSHA256 == identity.ManifestSHA256 || changed.VerifiedAt == at {
		t.Fatalf("replaced component did not change archive identity: %+v, %v", changed, err)
	}
}
