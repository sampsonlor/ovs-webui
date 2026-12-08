package secrets

import (
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestTACACSReceiptRequiresExactAttemptAndCurrentManagerEpoch(t *testing.T) {
	now := time.Date(2026, time.December, 8, 9, 0, 0, 0, time.UTC)
	pin, epoch := strings.Repeat("a", 64), repository.NewID()
	accepted := tacacsTrialReceipt{
		AttemptID: repository.NewID(), ManifestSHA256: pin, AuthEpoch: epoch,
		StartedAt: now.Add(-time.Minute), AcceptedAt: now.Add(-time.Second),
	}
	since := now.Add(-2 * time.Minute)
	if !accepted.provesAcceptance(pin, epoch, since, now) {
		t.Fatal("a completed exact trial in the reviewed interval was withheld")
	}
	for _, tc := range []struct {
		name     string
		change   func(*tacacsTrialReceipt)
		earliest time.Time
	}{
		{"changed manifest", func(r *tacacsTrialReceipt) { r.ManifestSHA256 = strings.Repeat("b", 64) }, since},
		{"restored epoch", func(r *tacacsTrialReceipt) { r.AuthEpoch = repository.NewID() }, since},
		{"unidentified attempt", func(r *tacacsTrialReceipt) { r.AttemptID = "" }, since},
		{"interrupted attempt", func(r *tacacsTrialReceipt) { r.AcceptedAt = time.Time{} }, since},
		{"clock moved backward", func(r *tacacsTrialReceipt) { r.AcceptedAt = now.Add(time.Second) }, since},
		{"result before starting", func(r *tacacsTrialReceipt) { r.AcceptedAt = r.StartedAt.Add(-time.Second) }, since},
		{"trial predates review", func(*tacacsTrialReceipt) {}, now.Add(-30 * time.Second)},
		{"missing time bound", func(*tacacsTrialReceipt) {}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt := accepted
			tc.change(&receipt)
			if receipt.provesAcceptance(pin, epoch, tc.earliest, now) {
				t.Fatal("stale or incomplete trial satisfied cutover review")
			}
		})
	}
}
