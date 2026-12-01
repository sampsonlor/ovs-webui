package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/sampsonlor/ovs-webui/internal/ipc"
)

// ReviewedTransition binds one validated root declaration to an exact target
// and expected current instance. It describes a plan for observation only.
type ReviewedTransition struct {
	policy *Policy
	intent Intent
	plan   Declaration
}

// Binding returns the independently pinned before and target declaration for
// a provider's local evidence checks.
func (r *ReviewedTransition) Binding() (Declaration, Intent) {
	return r.plan, r.intent
}

type reviewedTransitionDocument struct {
	Format             string              `json:"format"`
	ExpectedGeneration string              `json:"expected_generation_id"`
	ExplicitMajor      *bool               `json:"explicit_major"`
	Platform           Platform            `json:"platform"`
	From               Build               `json:"from"`
	To                 Build               `json:"to"`
	Rollback           RollbackDeclaration `json:"rollback"`
}

// ParseReviewedTransition expects bytes already read from a trusted root file.
// It independently checks the provisioned pin and rejects ambiguous JSON.
func ParseReviewedTransition(data []byte, approvedSHA256 string) (*ReviewedTransition, error) {
	if len(data) > 16<<10 {
		return nil, ErrInvalidReview
	}
	var document reviewedTransitionDocument
	digestBytes := sha256.Sum256(data)
	if hex.EncodeToString(digestBytes[:]) != approvedSHA256 ||
		ipc.DecodeStrict(data, &document) != nil || document.Format != "ovs-webui.lifecycle-review.v1" ||
		!generationID.MatchString(document.ExpectedGeneration) || document.ExplicitMajor == nil {
		return nil, ErrInvalidReview
	}
	declaration := Declaration{
		Platform: document.Platform, From: document.From, To: document.To, ReviewSHA256: approvedSHA256,
		AllowsExplicitMajor: *document.ExplicitMajor, Rollback: document.Rollback,
	}
	policy, err := NewPolicy([]Declaration{declaration})
	if err != nil {
		return nil, err
	}
	return &ReviewedTransition{
		policy: policy, plan: declaration,
		intent: Intent{TargetManifestSHA256: declaration.To.ManifestSHA256,
			ExpectedGenerationID: document.ExpectedGeneration, ExplicitMajor: *document.ExplicitMajor},
	}, nil
}
