package lifecycle

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReviewedBackupPairRequiresIndependentExactUse(t *testing.T) {
	identity := DurablePairIdentity{PairID: fixturePair, ManifestSHA256: episodeDigest(77)}
	scope := RecoveryEvidenceScope{
		GenerationID: fixtureGeneration, SchemaSHA256: episodeDigest(78), RootUUID: lifecycleRoot,
		TargetManifestSHA256: episodeDigest(79),
	}
	blob, err := json.Marshal(map[string]string{
		"format": "ovs-webui.lifecycle-pair-use.v1", "pair_id": identity.PairID, "pair_manifest_sha256": identity.ManifestSHA256,
		"expected_generation_id": scope.GenerationID, "expected_schema_sha256": scope.SchemaSHA256,
		"expected_ovsdb_root_uuid": scope.RootUUID, "target_manifest_sha256": scope.TargetManifestSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	review, err := ParseReviewedBackupPair(blob, transitionPin(blob))
	if err != nil || review.PairID() != fixturePair || !review.Matches(scope, identity) {
		t.Fatalf("exact use review was not bound: %+v %v", review, err)
	}
	for _, changed := range []RecoveryEvidenceScope{
		{otherGeneration, scope.SchemaSHA256, scope.RootUUID, scope.TargetManifestSHA256},
		{scope.GenerationID, episodeDigest(80), scope.RootUUID, scope.TargetManifestSHA256},
		{scope.GenerationID, scope.SchemaSHA256, otherGeneration, scope.TargetManifestSHA256},
		{scope.GenerationID, scope.SchemaSHA256, scope.RootUUID, episodeDigest(81)},
	} {
		if review.Matches(changed, identity) {
			t.Fatal("an unrelated instance or target reused the pair approval")
		}
	}
	if review.Matches(scope, DurablePairIdentity{PairID: fixturePair, ManifestSHA256: episodeDigest(82)}) {
		t.Fatal("a replacement archive reused the pair approval")
	}
	if _, err = ParseReviewedBackupPair(blob, episodeDigest(83)); err == nil {
		t.Fatal("an unapproved review digest was accepted")
	}
	for _, altered := range []string{
		strings.Replace(string(blob), `"format":`, `"format":"unknown","format":`, 1),
		strings.Replace(string(blob), `"format":`, `"integrity":"verified","format":`, 1),
		strings.Replace(string(blob), `"pair_id":`, `"Pair_ID":`, 1),
		string(blob) + `{}`,
	} {
		if _, err = ParseReviewedBackupPair([]byte(altered), transitionPin([]byte(altered))); err == nil {
			t.Fatal("an ambiguous or integrity-claiming use declaration was accepted")
		}
	}
}
