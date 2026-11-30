package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"path/filepath"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/backupop"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/runtimecontrol"
)

const (
	checkRestoreIsolationFlag = "check-offline-restore-isolation"
	restoreCustodyFlag        = "offline-restore-custody"
	restoreCustodyIDFlag      = "restore-custody-id"
	restoreInstallFlag        = "offline-restore-install"
	restoreInstallReviewFlag  = "restore-install-review-sha256"
	stageRestoreFlag          = "stage-offline-restore-pair"
	verifyRestoreFlag         = "verify-offline-restore-stage"
	restoreRootFlag           = "restore-stage-root"
	prepareRestoreFlag        = "prepare-fresh-restore-stage"
	verifyFreshRestoreFlag    = "verify-fresh-restore-stage"
	restoreDestinationFlag    = "restore-destination-root"
)

type offlineRestoreFlags struct {
	flags                          *flag.FlagSet
	checkIsolation                 bool
	custodyAction, custodyID       string
	installAction, installReview   string
	backupID, stageID, stagingRoot string
	prepareID, verifyFreshID       string
	fresh                          backupop.FreshRestoreRequest
}

type offlineRestoreCommand struct {
	checkIsolation       bool
	custodyAction        string
	custodyID            string
	install              *backupop.RestoreInstallRequest
	backupID, backupRoot string
	stageID, stagingRoot string
	fresh                *backupop.FreshRestoreRequest
	verifyFresh          *backupop.VerifyFreshRestoreRequest
}

func registerOfflineRestoreFlags(flags *flag.FlagSet) *offlineRestoreFlags {
	o := &offlineRestoreFlags{flags: flags}
	flags.BoolVar(&o.checkIsolation, checkRestoreIsolationFlag, false, "Check persistent service exclusion and the canonical offline restore gate")
	flags.StringVar(&o.custodyAction, restoreCustodyFlag, "", "Hold, verify, or release custody of the offline packaged Web state directory")
	flags.StringVar(&o.custodyID, restoreCustodyIDFlag, "", "Exact offline directory custody operation UUID")
	flags.StringVar(&o.installAction, restoreInstallFlag, "", "Review, advance, install, abort, or verify the offline prepared pair")
	flags.StringVar(&o.installReview, restoreInstallReviewFlag, "", "Reviewed SHA-256 of the durable exact installation plan")
	flags.StringVar(&o.backupID, stageRestoreFlag, "", "Copy an exact backup pair into a private offline restore stage")
	flags.StringVar(&o.stageID, verifyRestoreFlag, "", "Verify an exact sealed offline restore stage")
	flags.StringVar(&o.stagingRoot, restoreRootFlag, "", "Existing root-owned private directory for sealed restore stages")
	flags.StringVar(&o.prepareID, prepareRestoreFlag, "", "Prepare a distinct fresh offline destination from this sealed stage")
	flags.StringVar(&o.verifyFreshID, verifyFreshRestoreFlag, "", "Verify the existing fresh offline destination for this sealed stage")
	flags.StringVar(&o.fresh.DestinationRoot, restoreDestinationFlag, "", "Existing dedicated trusted parent for fresh restore destinations")
	flags.StringVar(&o.fresh.ManagerExecutableSHA256, "restore-manager-sha256", "", "Reviewed SHA-256 of installed ovs-mgrd")
	flags.StringVar(&o.fresh.WebExecutableSHA256, "restore-web-sha256", "", "Reviewed SHA-256 of installed ovs-webd")
	flags.StringVar(&o.fresh.ManagerAuthKey, "restore-manager-auth-key", "", "Reviewed Manager auth key file")
	flags.StringVar(&o.fresh.ManagerSecretKeys, "restore-manager-secret-keys", "", "Reviewed Manager SecretStore key directory")
	flags.StringVar(&o.fresh.WebSessionKey, "restore-web-session-key", "", "Reviewed Web legacy session key file")
	flags.StringVar(&o.fresh.WebSessionKeys, "restore-web-session-keys", "", "Reviewed Web session key directory")
	flags.StringVar(&o.fresh.WebTLSKeys, "restore-web-tls-keys", "", "Reviewed Web TLS key directory")
	flags.StringVar(&o.fresh.WebTrustAnchors, "restore-web-trust-file", "", "Reviewed Web private certificate trust file")
	flags.StringVar(&o.fresh.PublicOrigin, "restore-public-origin", "", "Approved HTTPS origin for retained Web TLS identity")
	return o
}

func (o *offlineRestoreFlags) command(backupRoot string) (offlineRestoreCommand, bool, error) {
	var checkIsolation, custody, install, stage, verify, prepare, verifyFresh, stagingRoot, sourceRoot, extra, targetOptions, preparationOptions bool
	o.flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case checkRestoreIsolationFlag:
			checkIsolation = true
		case restoreCustodyFlag, restoreCustodyIDFlag:
			custody = true
		case restoreInstallFlag, restoreInstallReviewFlag:
			install = true
		case stageRestoreFlag:
			stage = true
		case verifyRestoreFlag:
			verify = true
		case prepareRestoreFlag:
			prepare = true
		case verifyFreshRestoreFlag:
			verifyFresh = true
		case restoreRootFlag:
			stagingRoot = true
		case "backup-pair-root":
			sourceRoot = true
		case restoreDestinationFlag, "restore-manager-sha256", "restore-web-sha256":
			targetOptions = true
		case "restore-manager-auth-key",
			"restore-manager-secret-keys", "restore-web-session-key", "restore-web-session-keys", "restore-web-tls-keys",
			"restore-web-trust-file", "restore-public-origin":
			preparationOptions = true
		default:
			extra = true
		}
	})
	if install {
		request := backupop.RestoreInstallRequest{ID: o.custodyID, Action: o.installAction, ReviewSHA256: o.installReview}
		want := 3
		if o.installAction == backupop.RestoreInstallReview {
			want = 7
			request.Prepared = &backupop.VerifyFreshRestoreRequest{
				StageRoot: o.stagingRoot, StageID: o.verifyFreshID, DestinationRoot: o.fresh.DestinationRoot,
				ManagerExecutableSHA256: o.fresh.ManagerExecutableSHA256, WebExecutableSHA256: o.fresh.WebExecutableSHA256,
			}
		}
		if o.flags.NFlag() != want || o.flags.NArg() != 0 || !backupop.ValidRestoreInstallRequest(request) {
			return offlineRestoreCommand{}, true, repository.ErrInvalid
		}
		return offlineRestoreCommand{install: &request}, true, nil
	}
	if custody {
		if o.flags.NFlag() != 2 || o.flags.NArg() != 0 ||
			!backupop.ValidRestoreCustodyAction(o.custodyAction) || !apitypes.ManagementID(o.custodyID) {
			return offlineRestoreCommand{}, true, repository.ErrInvalid
		}
		return offlineRestoreCommand{custodyAction: o.custodyAction, custodyID: o.custodyID}, true, nil
	}
	if checkIsolation {
		if !o.checkIsolation || o.flags.NFlag() != 1 || o.flags.NArg() != 0 {
			return offlineRestoreCommand{}, true, repository.ErrInvalid
		}
		return offlineRestoreCommand{checkIsolation: true}, true, nil
	}
	if !stage && !verify && !prepare && !verifyFresh && !stagingRoot && !targetOptions && !preparationOptions {
		return offlineRestoreCommand{}, false, nil
	}
	if !stagingRoot || !absoluteMaintenanceRoot(o.stagingRoot) || extra || o.flags.NArg() != 0 {
		return offlineRestoreCommand{}, true, repository.ErrInvalid
	}
	if verifyFresh {
		if stage || verify || prepare || sourceRoot || preparationOptions || !apitypes.ManagementID(o.verifyFreshID) ||
			!absoluteMaintenanceRoot(o.fresh.DestinationRoot) || o.fresh.ManagerExecutableSHA256 == "" || o.fresh.WebExecutableSHA256 == "" {
			return offlineRestoreCommand{}, true, repository.ErrInvalid
		}
		return offlineRestoreCommand{verifyFresh: &backupop.VerifyFreshRestoreRequest{
			StageRoot: o.stagingRoot, StageID: o.verifyFreshID, DestinationRoot: o.fresh.DestinationRoot,
			ManagerExecutableSHA256: o.fresh.ManagerExecutableSHA256, WebExecutableSHA256: o.fresh.WebExecutableSHA256,
		}}, true, nil
	}
	if prepare {
		if stage || verify || sourceRoot || !apitypes.ManagementID(o.prepareID) || !absoluteMaintenanceRoot(o.fresh.DestinationRoot) {
			return offlineRestoreCommand{}, true, repository.ErrInvalid
		}
		fresh := o.fresh
		fresh.StageRoot, fresh.StageID = o.stagingRoot, o.prepareID
		return offlineRestoreCommand{fresh: &fresh}, true, nil
	}
	if stage == verify || targetOptions || preparationOptions {
		return offlineRestoreCommand{}, true, repository.ErrInvalid
	}
	if stage && sourceRoot && absoluteMaintenanceRoot(backupRoot) && apitypes.ManagementID(o.backupID) {
		return offlineRestoreCommand{backupID: o.backupID, backupRoot: backupRoot, stagingRoot: o.stagingRoot}, true, nil
	}
	if verify && !sourceRoot && apitypes.ManagementID(o.stageID) {
		return offlineRestoreCommand{stageID: o.stageID, stagingRoot: o.stagingRoot}, true, nil
	}
	return offlineRestoreCommand{}, true, repository.ErrInvalid
}

func absoluteMaintenanceRoot(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path
}

func runOfflineRestore(ctx context.Context, logger *slog.Logger, output io.Writer, command offlineRestoreCommand) int {
	if command.install != nil {
		report, err := backupop.RunOfflineRestoreInstall(ctx, *command.install)
		return reportOfflineRestoreInstall(logger, output, report, err)
	}
	if command.custodyAction != "" {
		report, err := backupop.RunOfflineRestoreCustody(ctx, command.custodyAction, command.custodyID)
		return reportOfflineRestoreCustody(logger, output, report, err)
	}
	if command.checkIsolation {
		result, err := backupop.CheckOfflineRestoreIsolation(ctx)
		if err != nil {
			var check *runtimecontrol.RestoreIsolationError
			if errors.As(err, &check) {
				logger.Error("restore_isolation_check_failed", "code", err.Error(), "scope", check.Scope)
			} else {
				logger.Error("restore_isolation_check_failed", "code", err.Error())
			}
			return 1
		}
		if err := json.NewEncoder(output).Encode(result); err != nil {
			logger.Error("restore_isolation_check_failed", "code", "RESTORE_ISOLATION_REPORT_UNAVAILABLE")
			return 1
		}
		return 0
	}
	if command.verifyFresh != nil {
		result, err := backupop.VerifyFreshRestore(ctx, *command.verifyFresh)
		return reportOfflineRestore(logger, output, result, err)
	}
	if command.fresh != nil {
		result, err := backupop.PrepareFreshRestore(ctx, *command.fresh)
		return reportOfflineRestore(logger, output, result, err)
	}
	var result sqlite.RestoreStageManifest
	var err error
	if command.backupID != "" {
		result, err = sqlite.StageRestorePair(ctx, command.backupRoot, command.backupID, command.stagingRoot)
	} else {
		result, err = sqlite.VerifyStagedRestorePair(ctx, command.stagingRoot, command.stageID)
	}
	return reportOfflineRestore(logger, output, result, err)
}

func reportOfflineRestoreInstall(logger *slog.Logger, output io.Writer, report backupop.RestoreInstallReport, err error) int {
	if err != nil {
		var check *runtimecontrol.RestoreIsolationError
		code, scope := "RESTORE_INSTALL_UNAVAILABLE", "install"
		switch {
		case errors.As(err, &check):
			code, scope = check.Error(), check.Scope
		case errors.Is(err, repository.ErrConflict):
			code = "RESTORE_INSTALL_CONFLICT"
		case errors.Is(err, repository.ErrNotFound):
			code = "RESTORE_INSTALL_NOT_FOUND"
		case errors.Is(err, repository.ErrCanceled):
			code = "RESTORE_INSTALL_CANCELED"
		case errors.Is(err, repository.ErrCommitUnknown):
			code = "STORAGE_COMMIT_UNKNOWN"
		}
		logger.Error("restore_install_failed", "code", code, "scope", scope)
		return 1
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		logger.Error("restore_install_failed", "code", "RESTORE_INSTALL_REPORT_UNAVAILABLE")
		return 1
	}
	return 0
}

func reportOfflineRestoreCustody(logger *slog.Logger, output io.Writer, report backupop.RestoreCustodyReport, err error) int {
	if err != nil {
		var check *runtimecontrol.RestoreIsolationError
		code, scope := "RESTORE_CUSTODY_UNAVAILABLE", "custody"
		switch {
		case errors.As(err, &check):
			code, scope = check.Error(), check.Scope
		case errors.Is(err, repository.ErrConflict):
			code = "RESTORE_CUSTODY_CONFLICT"
		case errors.Is(err, repository.ErrNotFound):
			code = "RESTORE_CUSTODY_NOT_FOUND"
		case errors.Is(err, repository.ErrCanceled):
			code = "RESTORE_CUSTODY_CANCELED"
		case errors.Is(err, repository.ErrCommitUnknown):
			code = "STORAGE_COMMIT_UNKNOWN"
		}
		logger.Error("restore_custody_failed", "code", code, "scope", scope)
		return 1
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		logger.Error("restore_custody_failed", "code", "RESTORE_CUSTODY_REPORT_UNAVAILABLE")
		return 1
	}
	return 0
}

func reportOfflineRestore(logger *slog.Logger, output io.Writer, result any, err error) int {
	if err != nil && !errors.Is(err, repository.ErrCommitUnknown) {
		code := "RESTORE_STAGE_UNAVAILABLE"
		if errors.Is(err, repository.ErrCanceled) {
			code = "RESTORE_STAGE_CANCELED"
		}
		logger.Error("restore_stage_failed", "code", code)
		return 1
	}
	if err := json.NewEncoder(output).Encode(result); err != nil {
		logger.Error("restore_stage_report_unavailable", "code", "RESTORE_STAGE_REPORT_UNAVAILABLE")
		return 1
	}
	if err != nil {
		logger.Error("restore_stage_publication_unproven", "code", "STORAGE_COMMIT_UNKNOWN")
		return 1
	}
	return 0
}
