//go:build linux

package backupop

import (
	"errors"
	"strings"
	"testing"
)

func fixture() Images {
	return Images{
		Before:   Pair{Manager: strings.Repeat("a", 64), Web: strings.Repeat("b", 64)},
		Prepared: Pair{Manager: strings.Repeat("c", 64), Web: strings.Repeat("d", 64)},
	}
}

func TestEveryCrashVisiblePairConvergesToThePersistedDecision(t *testing.T) {
	images := fixture()
	for _, decision := range []Decision{Install, Rollback} {
		for _, manager := range []string{images.Before.Manager, images.Prepared.Manager} {
			for _, web := range []string{images.Before.Web, images.Prepared.Web} {
				t.Run(string(decision)+"/"+manager[:1]+web[:1], func(t *testing.T) {
					current := Pair{manager, web}
					desired := images.Prepared
					if decision == Rollback {
						desired = images.Before
					}
					for count := 0; count <= 2; count++ {
						before := current
						step, err := Next(decision, images, current)
						if err != nil || current != before {
							t.Fatalf("planning altered the pair or failed: %+v %v", current, err)
						}
						if step.Complete {
							if current != desired || step.Slot != "" {
								t.Fatal("completed a mixed or wrong pair", current, step)
							}
							return
						}
						if count == 2 {
							t.Fatal("failed to converge in at most two replacements")
						}
						// Crash before the replacement must repeat the same intent.
						repeated, err := Next(decision, images, current)
						if err != nil || repeated != step {
							t.Fatal("restarting before rename changed the intent", repeated, step, err)
						}
						switch step.Slot {
						case "manager":
							if step.ExpectedSHA256 != current.Manager {
								t.Fatal("manager compare-and-swap proof was lost")
							}
							current.Manager = step.DesiredSHA256
						case "web":
							if step.ExpectedSHA256 != current.Web {
								t.Fatal("web compare-and-swap proof was lost")
							}
							current.Web = step.DesiredSHA256
						default:
							t.Fatal("returned an unknown owner slot", step)
						}
						// Restart after rename, before a progress record, re-observes
						// the actual pair and never repeats the completed effect.
						if current == before {
							t.Fatal("requested a replacement with no content change")
						}
					}
				})
			}
		}
	}
}

func TestForeignOrMissingMemberBlocksBothSlots(t *testing.T) {
	images := fixture()
	for _, decision := range []Decision{Install, Rollback} {
		for _, foreign := range []Pair{
			{Manager: "", Web: images.Before.Web},
			{Manager: images.Before.Manager, Web: ""},
			{Manager: strings.Repeat("e", 64), Web: images.Prepared.Web},
			{Manager: images.Prepared.Manager, Web: strings.Repeat("e", 64)},
			{Manager: images.Before.Web, Web: images.Before.Manager},
		} {
			step, err := Next(decision, images, foreign)
			if !errors.Is(err, ErrConflict) || step != (Step{}) {
				t.Fatal("foreign pair yielded a replacement or completion", decision, step, err)
			}
		}
	}
}

func TestPlanRequiresAllRecordedDigestsAndAnExactDecision(t *testing.T) {
	for _, index := range []int{0, 1, 2, 3} {
		for _, invalid := range []string{"", strings.Repeat("A", 64), strings.Repeat("a", 63), strings.Repeat("z", 64)} {
			images := fixture()
			fields := []*string{&images.Before.Manager, &images.Before.Web, &images.Prepared.Manager, &images.Prepared.Web}
			*fields[index] = invalid
			if step, err := Next(Install, images, images.Before); !errors.Is(err, ErrInvalid) || step != (Step{}) {
				t.Fatal("invalid durable plan yielded an action", index, step, err)
			}
		}
	}
	for _, decision := range []Decision{"", "automatic", "INSTALL", "install-then-rollback"} {
		if step, err := Next(decision, fixture(), fixture().Before); !errors.Is(err, ErrInvalid) || step != (Step{}) {
			t.Fatal("ambiguous decision yielded an action", decision, step, err)
		}
	}
}

func TestIdenticalRecordedMemberNeedsNoReplacement(t *testing.T) {
	images := fixture()
	images.Prepared.Manager = images.Before.Manager
	step, err := Next(Install, images, images.Before)
	if err != nil || step.Slot != "web" {
		t.Fatal("unchanged manager image prevented web planning", step, err)
	}
	images.Prepared.Web = images.Before.Web
	for _, decision := range []Decision{Install, Rollback} {
		if step, err := Next(decision, images, images.Before); err != nil || !step.Complete {
			t.Fatal("identical verified pair was not complete", step, err)
		}
	}
}
