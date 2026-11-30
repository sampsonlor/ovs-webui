//go:build linux

package backupop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"golang.org/x/sys/unix"
)

const (
	RestoreCustodyHold    = "hold"
	RestoreCustodyVerify  = "verify"
	RestoreCustodyRelease = "release"

	custodyFormat = "paired-directory-custody-v1"
	custodyLimit  = 1024
)

type RestoreCustodyReport struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type custodyRecord struct {
	Format string `json:"format"`
	ID     string `json:"id"`
	WebUID uint32 `json:"web_uid"`
	WebGID uint32 `json:"web_gid"`
	Layout string `json:"layout_sha256"`
}

func ValidRestoreCustodyAction(action string) bool {
	return action == RestoreCustodyHold || action == RestoreCustodyVerify || action == RestoreCustodyRelease
}

// RunOfflineRestoreCustody manages the packaged Web directory's ownership.
// Each call reacquires service exclusion and the startup and database guards.
// Durable records allow a later invocation to continue after process loss.
func RunOfflineRestoreCustody(ctx context.Context, action, id string) (RestoreCustodyReport, error) {
	if os.Geteuid() != 0 || !ValidRestoreCustodyAction(action) || !apitypes.ManagementID(id) {
		return RestoreCustodyReport{}, repository.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	fence, err := openOfflineRestoreFence(ctx)
	if err != nil {
		return RestoreCustodyReport{}, err
	}
	defer fence.root.Close()
	web, err := freshRestoreWebOwner()
	if err != nil || web.uid == ^uint32(0) || web.gid == ^uint32(0) {
		return RestoreCustodyReport{}, repository.ErrUnavailable
	}
	return reconcileRestoreCustody(ctx, fence.root, web, action, id, fence.recheck)
}

func reconcileRestoreCustody(ctx context.Context, root *os.File, owner restoreOwner, action, id string, recheck func(context.Context) error) (RestoreCustodyReport, error) {
	report := RestoreCustodyReport{ID: id}
	fd := int(root.Fd())
	records := privateRestoreRecords{parent: fd, owner: 0}
	install, err := hasRestoreInstallDirectory(fd, id)
	if err != nil || install {
		return report, repository.ErrConflict
	}
	pending, err := readCustodyRecord(records, pairedInstallPending, id, owner)
	if err != nil {
		return report, err
	}
	releaseName := "restore-custody-release-" + id
	release, err := readCustodyRecord(records, releaseName, id, owner)
	if err != nil {
		return report, err
	}
	if release != nil && (action == RestoreCustodyHold || pending != nil && *release != *pending) {
		return report, repository.ErrConflict
	}
	if pending == nil && action != RestoreCustodyHold {
		if release == nil {
			return report, repository.ErrNotFound
		}
		if action == RestoreCustodyRelease && root.Sync() != nil {
			return report, repository.ErrCommitUnknown
		}
		report.Status = "released"
		return report, nil
	}

	manager, err := openCustodySlot(ctx, fd, repository.Manager, owner)
	if err != nil {
		return report, err
	}
	defer manager.close()
	web, err := openCustodySlot(ctx, fd, repository.Web, owner)
	if err != nil {
		return report, err
	}
	defer web.close()
	if err := recheck(ctx); err != nil {
		return report, err
	}
	layout, held, err := inspectCustodyLayout(root, manager, web, owner)
	if err != nil {
		return report, err
	}
	if pending != nil && layout != pending.Layout || pending == nil && held {
		return report, repository.ErrConflict
	}
	if action == RestoreCustodyVerify {
		switch {
		case release != nil:
			report.Status = "releasing"
		case held:
			report.Status = "held"
		default:
			report.Status = "acquiring"
		}
		return report, nil
	}
	if ctx.Err() != nil {
		return report, repository.ErrCanceled
	}
	if pending == nil {
		if err := syncCustodyImages(manager, web); err != nil {
			return report, err
		}
		pending = &custodyRecord{custodyFormat, id, owner.uid, owner.gid, layout}
		if err := publishCustodyRecord(records, pairedInstallPending, *pending); err != nil {
			return report, err
		}
	}
	if action == RestoreCustodyRelease && release == nil {
		if err := publishCustodyRecord(records, releaseName, *pending); err != nil {
			return report, err
		}
	}

	if root.Sync() != nil {
		return report, repository.ErrCommitUnknown
	}
	wantHeld := action == RestoreCustodyHold
	confirm := func(expectedHeld bool) error {
		if err := recheck(ctx); err != nil {
			return err
		}
		current, err := readCustodyRecord(records, pairedInstallPending, id, owner)
		if err != nil || current == nil || *current != *pending {
			return repository.ErrConflict
		}
		currentRelease, err := readCustodyRecord(records, releaseName, id, owner)
		if err != nil || wantHeld && currentRelease != nil || !wantHeld && (currentRelease == nil || *currentRelease != *pending) {
			return repository.ErrConflict
		}
		layout, held, err := inspectCustodyLayout(root, manager, web, owner)
		if err != nil {
			return err
		}
		if layout != pending.Layout || held != expectedHeld {
			return repository.ErrConflict
		}
		return nil
	}
	if err := confirm(held); err != nil {
		return report, err
	}
	if ctx.Err() != nil {
		return report, repository.ErrCanceled
	}
	if held != wantHeld {
		destination := owner
		if wantHeld {
			destination = restoreOwner{}
		}
		if unix.Fchown(int(web.directory.Fd()), int(destination.uid), int(destination.gid)) != nil {
			return report, repository.ErrUnavailable
		}
	}
	// Also synchronize an already-correct owner after an interrupted attempt.
	if web.directory.Sync() != nil {
		return report, repository.ErrCommitUnknown
	}
	if err := confirm(wantHeld); err != nil {
		return report, repository.ErrCommitUnknown
	}
	if wantHeld {
		report.Status = "held"
		return report, nil
	}
	if unix.Unlinkat(fd, pairedInstallPending, 0) != nil || root.Sync() != nil {
		return report, repository.ErrCommitUnknown
	}
	report.Status = "released"
	return report, nil
}

func syncCustodyImages(manager, web *custodySlot) error {
	for _, slot := range []*custodySlot{manager, web} {
		if slot.image.Sync() != nil || slot.guard.Sync() != nil || slot.directory.Sync() != nil || !slot.filesUnchanged() {
			return repository.ErrUnavailable
		}
	}
	return nil
}

func readCustodyRecord(records privateRestoreRecords, name, id string, owner restoreOwner) (*custodyRecord, error) {
	wire, err := records.read(name, custodyLimit)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	var record custodyRecord
	if err != nil || json.Unmarshal(wire, &record) != nil || record.Format != custodyFormat ||
		record.ID != id || record.WebUID != owner.uid || record.WebGID != owner.gid || !validRestoreDigest(record.Layout) {
		return nil, repository.ErrConflict
	}
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(append(canonical, '\n'), wire) {
		return nil, repository.ErrConflict
	}
	return &record, nil
}

func publishCustodyRecord(records privateRestoreRecords, name string, record custodyRecord) error {
	wire, err := json.Marshal(record)
	if err != nil || len(wire) >= custodyLimit {
		return repository.ErrUnavailable
	}
	err = records.publish(name, append(wire, '\n'))
	switch {
	case errors.Is(err, unix.EEXIST):
		return repository.ErrConflict
	case err != nil && !errors.Is(err, repository.ErrCommitUnknown):
		return repository.ErrUnavailable
	default:
		return err
	}
}
