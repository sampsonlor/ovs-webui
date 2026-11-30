//go:build linux

package backupop

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"golang.org/x/sys/unix"
)

const (
	installRecordLimit = 8192
	installPlanName    = "plan"
	installIntentName  = "install-intent"
	installAbortName   = "abort-intent"
	installReadyName   = "release-intent"
)

type restoreInstallImage struct {
	Identity custodyObject `json:"identity"`
	SHA256   string        `json:"sha256"`
}

type restoreInstallPlan struct {
	Format   int                    `json:"format"`
	Custody  custodyRecord          `json:"custody"`
	Original custodyLayout          `json:"original"`
	Store    custodyObject          `json:"store"`
	Manifest FreshRestoreManifest   `json:"prepared_manifest"`
	Prepared [2]restoreInstallImage `json:"prepared_images"`
}

type restoreInstallDecision struct {
	Format       int    `json:"format"`
	ID           string `json:"id"`
	ReviewSHA256 string `json:"review_sha256"`
	Status       string `json:"status"`
}

func restoreInstallDirectory(id string) string { return ".restore-install-" + id }
func restoreInstallComplete(id string) string  { return "restore-install-complete-" + id }

func hasRestoreInstallDirectory(root int, id string) (bool, error) {
	var status unix.Stat_t
	err := unix.Fstatat(root, restoreInstallDirectory(id), &status, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	if err != nil || status.Mode != unix.S_IFDIR|0700 || status.Uid != 0 || status.Gid != 0 {
		return false, repository.ErrConflict
	}
	return true, nil
}

func openRestoreInstallDirectory(root int, name string) (*os.File, error) {
	fd, err := unix.Openat(root, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, repository.ErrConflict
	}
	f := os.NewFile(uintptr(fd), name)
	if _, err := restoreInstallDirectoryState(root, name, f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func restoreInstallDirectoryState(root int, name string, store *os.File) (custodyObject, error) {
	var parent, pinned, linked unix.Stat_t
	fd := int(store.Fd())
	if unix.Fstat(root, &parent) != nil || unix.Fstat(fd, &pinned) != nil ||
		unix.Fstatat(root, name, &linked, unix.AT_SYMLINK_NOFOLLOW) != nil || !sameInstallImage(pinned, linked, false) ||
		pinned.Dev != parent.Dev || pinned.Mode != unix.S_IFDIR|0700 || pinned.Uid != 0 || pinned.Gid != 0 {
		return custodyObject{}, repository.ErrConflict
	}
	return inspectCustodyObject(store, pinned)
}

func readRestoreInstallRecord[T comparable](records privateRestoreRecords, name string) (*T, []byte, error) {
	wire, err := records.read(name, installRecordLimit)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil, nil
	}
	var result T
	if err != nil || json.Unmarshal(wire, &result) != nil {
		return nil, nil, repository.ErrConflict
	}
	encoded, err := restoreInstallWire(result)
	if err != nil || !bytes.Equal(wire, encoded) {
		return nil, nil, repository.ErrConflict
	}
	return &result, wire, nil
}

func restoreInstallWire(v any) ([]byte, error) {
	encoded, err := json.Marshal(v)
	if err != nil || len(encoded) >= installRecordLimit {
		return nil, repository.ErrUnavailable
	}
	return append(encoded, '\n'), nil
}

func publishRestoreInstallRecord(records privateRestoreRecords, name string, v any) error {
	wire, err := restoreInstallWire(v)
	if err != nil {
		return err
	}
	err = records.publish(name, wire)
	if errors.Is(err, unix.EEXIST) {
		return repository.ErrConflict
	}
	if err != nil && !errors.Is(err, repository.ErrCommitUnknown) {
		return repository.ErrUnavailable
	}
	return err
}

func readRestoreInstallDecision(records privateRestoreRecords, name, id, digest string, statuses ...string) (*restoreInstallDecision, error) {
	decision, _, err := readRestoreInstallRecord[restoreInstallDecision](records, name)
	if err != nil || decision == nil {
		return nil, err
	}
	if decision.Format == 1 && decision.ID == id && decision.ReviewSHA256 == digest {
		for _, status := range statuses {
			if decision.Status == status {
				return decision, nil
			}
		}
	}
	return nil, repository.ErrConflict
}

func restoreInstallDigest(wire []byte) string {
	digest := sha256.Sum256(wire)
	return hex.EncodeToString(digest[:])
}
