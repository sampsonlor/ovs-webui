//go:build linux

package backupop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"golang.org/x/sys/unix"
)

const (
	RestoreInstallReview  = "review"
	RestoreInstallAdvance = "advance"
	RestoreInstallApply   = "install"
	RestoreInstallAbort   = "abort"
	RestoreInstallVerify  = "verify"
)

type RestoreInstallRequest struct {
	ID, Action, ReviewSHA256 string
	Prepared                 *VerifyFreshRestoreRequest
}

type RestoreInstallReport struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	ReviewSHA256  string `json:"review_sha256"`
	StageID       string `json:"stage_id"`
	BackupPairID  string `json:"backup_pair_id"`
	ManagerBefore string `json:"manager_before_sha256"`
	WebBefore     string `json:"web_before_sha256"`
	ManagerAfter  string `json:"manager_prepared_sha256"`
	WebAfter      string `json:"web_prepared_sha256"`
}

func ValidRestoreInstallRequest(req RestoreInstallRequest) bool {
	if !apitypes.ManagementID(req.ID) {
		return false
	}
	switch req.Action {
	case RestoreInstallReview:
		p := req.Prepared
		return req.ReviewSHA256 == "" && p != nil && apitypes.ManagementID(p.StageID) &&
			cleanPath(p.StageRoot) && cleanPath(p.DestinationRoot) &&
			validRestoreDigest(p.ManagerExecutableSHA256) && validRestoreDigest(p.WebExecutableSHA256)
	case RestoreInstallAdvance, RestoreInstallApply, RestoreInstallAbort, RestoreInstallVerify:
		return req.Prepared == nil && validRestoreDigest(req.ReviewSHA256)
	default:
		return false
	}
}

// RunOfflineRestoreInstall operates only on the packaged state layout while
// both management services are persistently masked. It never unblocks systemd
// or edits OVS. The prepared Manager image still requires OVS reconciliation.
func RunOfflineRestoreInstall(ctx context.Context, req RestoreInstallRequest) (RestoreInstallReport, error) {
	if os.Geteuid() != 0 || !ValidRestoreInstallRequest(req) {
		return RestoreInstallReport{}, repository.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	fence, err := openOfflineRestoreFence(ctx)
	if err != nil {
		return RestoreInstallReport{}, err
	}
	defer fence.root.Close()
	owner, err := freshRestoreWebOwner()
	if err != nil || owner.uid == ^uint32(0) || owner.gid == ^uint32(0) {
		return RestoreInstallReport{}, repository.ErrUnavailable
	}
	session := restoreInstallSession{root: fence.root, owner: owner, id: req.ID, recheck: fence.recheck,
		verifyPrepared: VerifyFreshRestore, verifyExecutables: verifyRestoreInstallExecutables}
	return session.run(ctx, req)
}

type restoreInstallSession struct {
	root              *os.File
	owner             restoreOwner
	id                string
	recheck           func(context.Context) error
	verifyPrepared    func(context.Context, VerifyFreshRestoreRequest) (FreshRestoreManifest, error)
	verifyExecutables func(context.Context, FreshRestoreManifest) error
}

func (s restoreInstallSession) run(ctx context.Context, req RestoreInstallRequest) (RestoreInstallReport, error) {
	rootFD := int(s.root.Fd())
	records := privateRestoreRecords{parent: rootFD, owner: 0}
	pending, err := readCustodyRecord(records, pairedInstallPending, s.id, s.owner)
	if err != nil {
		return RestoreInstallReport{}, err
	}
	store, err := openRestoreInstallDirectory(rootFD, restoreInstallDirectory(s.id))
	if err != nil {
		return RestoreInstallReport{}, err
	}
	if store == nil {
		if req.Action != RestoreInstallReview || pending == nil {
			return RestoreInstallReport{}, repository.ErrNotFound
		}
		return s.prepare(ctx, *req.Prepared, *pending)
	}
	defer store.Close()
	journal := privateRestoreRecords{parent: int(store.Fd()), owner: 0}
	plan, wire, err := readRestoreInstallRecord[restoreInstallPlan](journal, installPlanName)
	if err != nil || plan == nil || !s.validPlan(store, plan) {
		return RestoreInstallReport{}, repository.ErrConflict
	}
	review := restoreInstallDigest(wire)
	report := plan.report(review)
	if req.Action == RestoreInstallReview {
		manifest, err := s.verifyPrepared(ctx, *req.Prepared)
		if err != nil {
			return report, err
		}
		if manifest != plan.Manifest {
			return report, repository.ErrConflict
		}
	} else if req.ReviewSHA256 != review {
		return report, repository.ErrConflict
	}
	installed, err := readRestoreInstallDecision(records, restoreInstallComplete(s.id), s.id, review, "installed", "aborted")
	if err != nil {
		return report, err
	}
	ready, err := readRestoreInstallDecision(journal, installReadyName, s.id, review, "installed", "aborted")
	if err != nil || installed != nil && (ready == nil || *installed != *ready) {
		return report, repository.ErrConflict
	}
	if pending == nil {
		if installed == nil || !restoreInstallActionMatches(req.Action, installed.Status) {
			return report, repository.ErrConflict
		}
		if s.root.Sync() != nil {
			return report, repository.ErrCommitUnknown
		}
		report.Status = installed.Status
		return report, nil
	}
	if *pending != plan.Custody {
		return report, repository.ErrConflict
	}
	intent, err := readRestoreInstallDecision(journal, installIntentName, s.id, review, "installing")
	if err != nil {
		return report, err
	}
	abort, err := readRestoreInstallDecision(journal, installAbortName, s.id, review, "aborting")
	if err != nil || ready != nil && (ready.Status == "installed" && (abort != nil || intent == nil) ||
		ready.Status == "aborted" && abort == nil) {
		return report, repository.ErrConflict
	}
	if ready != nil && !restoreInstallActionMatches(req.Action, ready.Status) ||
		abort != nil && (req.Action == RestoreInstallAdvance || req.Action == RestoreInstallApply) {
		return report, repository.ErrConflict
	}
	if ready == nil && (req.Action == RestoreInstallAdvance || req.Action == RestoreInstallApply) {
		if err := s.verifyExecutables(ctx, plan.Manifest); err != nil {
			return report, err
		}
	}
	state := restoreInstallProgress{store: store, plan: plan, report: report, intent: intent, abort: abort, ready: ready, installed: installed}
	// At most two exchanges and one terminal step can be necessary.
	for step := 0; step < 3; step++ {
		next, err := s.step(ctx, req.Action, &state)
		if err != nil || !next || req.Action == RestoreInstallAdvance {
			return state.report, err
		}
	}
	return state.report, repository.ErrCommitUnknown
}

type restoreInstallProgress struct {
	store                           *os.File
	plan                            *restoreInstallPlan
	report                          RestoreInstallReport
	intent, abort, ready, installed *restoreInstallDecision
}

func (s restoreInstallSession) step(ctx context.Context, action string, p *restoreInstallProgress) (bool, error) {
	images, err := openRestoreInstallCanonicalPair(ctx, s.root, s.owner)
	if err != nil {
		return false, err
	}
	defer images.close()
	if err := images.openSpares(ctx, p.store); err != nil {
		return false, err
	}
	if err := s.checkProgress(ctx, p); err != nil {
		return false, err
	}
	swapped, held, err := images.observe(s.root, p.store, s.owner, p.plan)
	if err != nil {
		return false, err
	}
	if !held && p.ready == nil || !swapped[0] && swapped[1] ||
		p.intent == nil && (swapped[0] || swapped[1]) ||
		p.ready != nil && swapped != [2]bool{p.ready.Status == "installed", p.ready.Status == "installed"} {
		return false, repository.ErrConflict
	}
	p.report.Status = p.status()
	if action == RestoreInstallReview || action == RestoreInstallVerify {
		return false, nil
	}
	journal := privateRestoreRecords{parent: int(p.store.Fd()), owner: 0}
	if p.ready != nil {
		return false, s.finish(ctx, p, images, held)
	}
	aborting := action == RestoreInstallAbort
	if aborting && p.abort == nil {
		p.abort, err = p.publish(journal, installAbortName, "aborting")
	} else if !aborting && p.intent == nil {
		p.intent, err = p.publish(journal, installIntentName, "installing")
	}
	if err != nil {
		return false, err
	}
	p.report.Status = p.status()
	if err := s.checkProgress(ctx, p); err != nil {
		return false, err
	}
	if s.root.Sync() != nil || p.store.Sync() != nil {
		return false, repository.ErrCommitUnknown
	}
	if verified, owned, err := images.observe(s.root, p.store, s.owner, p.plan); err != nil || verified != swapped || !owned {
		return false, repository.ErrConflict
	}
	if index := nextRestoreInstallSlot(swapped, aborting); index >= 0 {
		return true, images.exchange(index, p.store)
	}
	if err := syncCustodyImages(images.slots[0], images.slots[1]); err != nil {
		return false, err
	}
	final := "installed"
	if aborting {
		final = "aborted"
	}
	p.ready, err = p.publish(journal, installReadyName, final)
	if err != nil {
		return false, err
	}
	return false, s.finish(ctx, p, images, true)
}

func nextRestoreInstallSlot(swapped [2]bool, aborting bool) int {
	if aborting {
		for index := len(swapped) - 1; index >= 0; index-- {
			if swapped[index] {
				return index
			}
		}
	} else {
		for index, exchanged := range swapped {
			if !exchanged {
				return index
			}
		}
	}
	return -1
}

func (s restoreInstallSession) finish(ctx context.Context, p *restoreInstallProgress, images *restoreInstallImages, held bool) error {
	if err := s.checkProgress(ctx, p); err != nil {
		return err
	}
	if p.store.Sync() != nil || s.root.Sync() != nil {
		return repository.ErrCommitUnknown
	}
	wantInstalled := p.ready.Status == "installed"
	desired := [2]bool{wantInstalled, wantInstalled}
	if swapped, observedHeld, err := images.observe(s.root, p.store, s.owner, p.plan); err != nil ||
		observedHeld != held || swapped != desired {
		return repository.ErrConflict
	}
	dir := images.slots[1].directory
	if held && unix.Fchown(int(dir.Fd()), int(s.owner.uid), int(s.owner.gid)) != nil {
		return repository.ErrUnavailable
	}
	if dir.Sync() != nil || s.checkProgress(ctx, p) != nil {
		return repository.ErrCommitUnknown
	}
	swapped, stillHeld, err := images.observe(s.root, p.store, s.owner, p.plan)
	if err != nil || stillHeld || swapped != desired {
		return repository.ErrCommitUnknown
	}
	root := int(s.root.Fd())
	records := privateRestoreRecords{parent: root, owner: 0}
	if p.installed == nil {
		if err := publishRestoreInstallRecord(records, restoreInstallComplete(s.id), *p.ready); err != nil {
			return repository.ErrCommitUnknown
		}
	}
	if s.root.Sync() != nil || unix.Unlinkat(root, pairedInstallPending, 0) != nil || s.root.Sync() != nil {
		return repository.ErrCommitUnknown
	}
	p.report.Status = p.ready.Status
	return nil
}

func (s restoreInstallSession) checkProgress(ctx context.Context, p *restoreInstallProgress) error {
	if err := s.recheck(ctx); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return repository.ErrCanceled
	}
	root := int(s.root.Fd())
	records := privateRestoreRecords{parent: root, owner: 0}
	pending, err := readCustodyRecord(records, pairedInstallPending, s.id, s.owner)
	if err != nil || pending == nil || *pending != p.plan.Custody || !s.validPlan(p.store, p.plan) {
		return repository.ErrConflict
	}
	journal := privateRestoreRecords{parent: int(p.store.Fd()), owner: 0}
	plan, wire, err := readRestoreInstallRecord[restoreInstallPlan](journal, installPlanName)
	if err != nil || plan == nil || *plan != *p.plan || restoreInstallDigest(wire) != p.report.ReviewSHA256 {
		return repository.ErrConflict
	}
	for _, entry := range []struct {
		name   string
		wanted *restoreInstallDecision
	}{{installIntentName, p.intent}, {installAbortName, p.abort}, {installReadyName, p.ready}} {
		got, _, err := readRestoreInstallRecord[restoreInstallDecision](journal, entry.name)
		if err != nil || (got == nil) != (entry.wanted == nil) || got != nil && *got != *entry.wanted {
			return repository.ErrConflict
		}
	}
	return nil
}

func (p *restoreInstallProgress) status() string {
	if p.abort != nil {
		return "aborting"
	}
	if p.intent != nil {
		return "installing"
	}
	return "reviewed"
}

func (p *restoreInstallProgress) publish(records privateRestoreRecords, name, status string) (*restoreInstallDecision, error) {
	decision := restoreInstallDecision{1, p.plan.Custody.ID, p.report.ReviewSHA256, status}
	if err := publishRestoreInstallRecord(records, name, decision); err != nil {
		return nil, err
	}
	return &decision, nil
}

func restoreInstallActionMatches(action, status string) bool {
	return action == RestoreInstallVerify || action == RestoreInstallReview ||
		action == RestoreInstallAbort && status == "aborted" ||
		(action == RestoreInstallAdvance || action == RestoreInstallApply) && status == "installed"
}

func (plan *restoreInstallPlan) report(review string) RestoreInstallReport {
	return RestoreInstallReport{ID: plan.Custody.ID, ReviewSHA256: review, StageID: plan.Manifest.StageID,
		BackupPairID: plan.Manifest.BackupPairID, ManagerBefore: plan.Original.Manager.ImageHash, WebBefore: plan.Original.Web.ImageHash,
		ManagerAfter: plan.Prepared[0].SHA256, WebAfter: plan.Prepared[1].SHA256}
}

func (s restoreInstallSession) validPlan(store *os.File, plan *restoreInstallPlan) bool {
	identity, err := restoreInstallDirectoryState(int(s.root.Fd()), restoreInstallDirectory(s.id), store)
	digest, digestErr := plan.Original.digest()
	if err != nil || digestErr != nil || plan.Format != 1 || plan.Store != identity ||
		plan.Custody != (custodyRecord{custodyFormat, s.id, s.owner.uid, s.owner.gid, digest}) ||
		plan.Manifest.Format != 1 || plan.Manifest.State != "offline-prepared" || !plan.Manifest.OVSReconciliationRequired {
		return false
	}
	for i, expected := range [...]PreparedRestoreSlot{plan.Manifest.Manager, plan.Manifest.Web} {
		if !validRestoreDigest(expected.SHA256) || plan.Prepared[i].SHA256 != expected.SHA256 {
			return false
		}
	}
	return true
}

func verifyRestoreInstallExecutables(ctx context.Context, manifest FreshRestoreManifest) error {
	manager, err := openRestoreExecutable(ctx, dedicatedManagerBinary, manifest.Manager.ExecutableSHA256)
	if err != nil {
		return err
	}
	defer manager.Close()
	web, err := openRestoreExecutable(ctx, DedicatedWebBinary, manifest.Web.ExecutableSHA256)
	if err != nil {
		return err
	}
	return web.Close()
}

func (s restoreInstallSession) prepare(ctx context.Context, request VerifyFreshRestoreRequest, pending custodyRecord) (RestoreInstallReport, error) {
	root := int(s.root.Fd())
	records := privateRestoreRecords{parent: root, owner: 0}
	release, err := readCustodyRecord(records, "restore-custody-release-"+s.id, s.id, s.owner)
	if err != nil || release != nil {
		return RestoreInstallReport{}, repository.ErrConflict
	}
	manifest, err := s.verifyPrepared(ctx, request)
	if err != nil {
		return RestoreInstallReport{}, err
	}
	if err := s.verifyExecutables(ctx, manifest); err != nil {
		return RestoreInstallReport{}, err
	}
	images, err := openRestoreInstallCanonicalPair(ctx, s.root, s.owner)
	if err != nil {
		return RestoreInstallReport{}, err
	}
	defer images.close()
	original, held, err := observeCustodyLayout(s.root, images.slots[0], images.slots[1], s.owner)
	if err != nil {
		return RestoreInstallReport{}, err
	}
	digest, err := original.digest()
	if err != nil || !held || digest != pending.Layout {
		return RestoreInstallReport{}, repository.ErrConflict
	}
	name := ".restore-install-preparing-" + repository.NewID()
	if unix.Mkdirat(root, name, 0700) != nil {
		return RestoreInstallReport{}, repository.ErrUnavailable
	}
	store, err := openRestoreInstallDirectory(root, name)
	if err != nil || store == nil {
		return RestoreInstallReport{}, repository.ErrUnavailable
	}
	defer store.Close()
	fd := int(store.Fd())
	published := false
	defer func() {
		if published {
			return
		}
		// Only remove the unpublished temporary directory. If publication
		// may have moved this descriptor, preserve all of its durable data.
		if _, err := restoreInstallDirectoryState(root, name, store); err != nil {
			return
		}
		for _, kind := range restoreInstallKinds {
			_ = unix.Unlinkat(fd, string(kind)+".db", 0)
		}
		_ = unix.Unlinkat(fd, installPlanName, 0)
		_ = unix.Unlinkat(root, name, unix.AT_REMOVEDIR)
	}()
	source := filepath.Join(request.DestinationRoot, freshRestorePrefix+manifest.StageID)
	for index, slot := range [...]PreparedRestoreSlot{manifest.Manager, manifest.Web} {
		if err := copyPreparedInstallImage(ctx, store, source, images.slots[index], slot); err != nil {
			return RestoreInstallReport{}, err
		}
	}
	if err := images.openSpares(ctx, store); err != nil {
		return RestoreInstallReport{}, err
	}
	storeIdentity, err := restoreInstallDirectoryState(root, name, store)
	if err != nil {
		return RestoreInstallReport{}, err
	}
	plan := restoreInstallPlan{Format: 1, Custody: pending, Original: original, Store: storeIdentity, Manifest: manifest}
	for i, slot := range [...]custodySlotEvidence{original.Manager, original.Web} {
		plan.Prepared[i] = images.spare[i].evidence
		want := [...]string{manifest.Manager.SHA256, manifest.Web.SHA256}[i]
		if plan.Prepared[i].SHA256 != want || plan.Prepared[i].SHA256 == slot.ImageHash ||
			plan.Prepared[i].Identity.Attributes != slot.Image.Attributes {
			return RestoreInstallReport{}, repository.ErrConflict
		}
	}
	wire, err := restoreInstallWire(plan)
	if err != nil {
		return RestoreInstallReport{}, err
	}
	if err := publishRestoreInstallRecord(privateRestoreRecords{parent: fd, owner: 0}, installPlanName, plan); err != nil {
		return RestoreInstallReport{}, err
	}
	if err := s.recheck(ctx); err != nil {
		return RestoreInstallReport{}, err
	}
	current, err := readCustodyRecord(records, pairedInstallPending, s.id, s.owner)
	dir, checkErr := restoreInstallDirectoryState(root, name, store)
	swapped, held, observeErr := images.observe(s.root, store, s.owner, &plan)
	if err != nil || checkErr != nil || observeErr != nil || current == nil || *current != pending || dir != plan.Store ||
		swapped != [2]bool{} || !held {
		return RestoreInstallReport{}, repository.ErrConflict
	}
	if ctx.Err() != nil {
		return RestoreInstallReport{}, repository.ErrCanceled
	}
	report := plan.report(restoreInstallDigest(wire))
	report.Status = "reviewed"
	if err := unix.Renameat2(root, name, root, restoreInstallDirectory(s.id), unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return RestoreInstallReport{}, repository.ErrConflict
		}
		return report, repository.ErrCommitUnknown
	}
	published = true
	if s.root.Sync() != nil {
		return report, repository.ErrCommitUnknown
	}
	return report, nil
}
