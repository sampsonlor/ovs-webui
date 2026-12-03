package candidate

import (
	"errors"
	"testing"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestAccessVLANProfileDraftKeepsNativeScopeAndBeforeImage(t *testing.T) {
	e, s, i := planFixture()
	p := s.Ports[i.Object.ManagementID]
	p.MemberKindsSupported = true
	p.Members = []string{repository.NewID()}
	s.Ports[i.Object.ManagementID] = p
	review, ok := AccessVLANProfileTargetFor(p, s.Schema)
	if !ok || review.Object != i.Object || review.CurrentTag != 10 {
		t.Fatal("review did not return the authorized access Port")
	}
	build := func() (Command, error) {
		return BuildAccessVLANProfileDraft(e.Candidate, s, i.Object.ManagementID, review.Revision, 20, "fixture")
	}
	cmd, err := build()
	if err != nil {
		t.Fatal(err)
	}
	out, err := Prepare(e, cmd, s)
	if err != nil {
		t.Fatal(err)
	}
	intent := out.Candidate.Intents[0]
	if intent.Object != i.Object || intent.Operation != "port.vlan.set" ||
		*intent.Before.Tag != 10 || *intent.Value.Tag != 20 || *intent.Value.Mode != "access" ||
		len(intent.Value.Trunks) != 0 || len(intent.Value.CVLANs) != 0 {
		t.Fatal("draft changed another field or widened native scope")
	}
	for name, change := range map[string]func(*Port){
		"same name replacement": func(p *Port) { p.Binding.OVSUUID = repository.NewID() },
		"generation changed":    func(p *Port) { p.Binding.Generation = repository.NewID() },
		"tag changed":           func(p *Port) { p.VLAN.Tag = ptr(30) },
		"native member changed": func(p *Port) { p.Dependency = "different-member" },
		"no field authority":    func(p *Port) { p.Authority = "externally-controlled" },
		"unknown state":         func(p *Port) { p.Known = false },
		"wrong mode":            func(p *Port) { p.VLAN.Mode = ptr("native-tagged") },
		"local bridge Port":     func(p *Port) { p.LocalPort = true },
		"bond Port":             func(p *Port) { p.Members = []string{repository.NewID(), repository.NewID()} },
	} {
		t.Run(name, func(t *testing.T) {
			mutated := p
			change(&mutated)
			s.Ports[i.Object.ManagementID] = mutated
			defer func() { s.Ports[i.Object.ManagementID] = p }()
			_, err := build()
			var problem *apitypes.Problem
			if !errors.As(err, &problem) || problem.Code != "PROFILE_TARGET_CHANGED" {
				t.Fatal("stale or ineligible review accepted", err)
			}
		})
	}
}

func TestGenericVLANEditAndRebaseDoNotInheritProfileOrigin(t *testing.T) {
	e, s, i := planFixture()
	i.Value.Mode = ptr("access")
	e = staged(t, e, s, i)
	origin := &AccessVLANProfileOrigin{ProfileID: repository.NewID(), ProfileRevision: repository.NewID(), TargetRevision: Digest("review")}
	e.Candidate.Intents[0].AccessVLANProfile = origin
	edited := i
	edited.Value.Tag = ptr(30)
	editedEnvelope := staged(t, e, s, edited)
	if editedEnvelope.Candidate.Intents[0].AccessVLANProfile != nil {
		t.Fatal("ordinary VLAN edit retained Profile attribution")
	}

	p := s.Ports[i.Object.ManagementID]
	p.VLAN.Tag = ptr(15)
	s.Ports[i.Object.ManagementID] = p
	s.Revision = "new-observation"
	review := Compare(e.Candidate, s)
	if review.State != "conflict" || review.ConflictSnapshot == nil {
		t.Fatal("fixture did not have an ordinary VLAN conflict")
	}
	rebased, err := Prepare(e, Command{Operation: "rebase", Generation: s.Generation, ConfigRevision: s.Revision,
		ConflictSnapshot: review.ConflictSnapshot, Resolutions: []Resolution{{IntentID: i.ID, Choice: "keep-mine"}}}, s)
	if err != nil {
		t.Fatal(err)
	}
	if rebased.Candidate.Intents[0].AccessVLANProfile != nil || e.Candidate.Intents[0].AccessVLANProfile != origin {
		t.Fatal("rebase retained Profile attribution or modified archived proof")
	}
}
