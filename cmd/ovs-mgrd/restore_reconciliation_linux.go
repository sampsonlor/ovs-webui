//go:build linux

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/backupop"
	"github.com/sampsonlor/ovs-webui/internal/buildinfo"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	ovsprovider "github.com/sampsonlor/ovs-webui/internal/provider/ovsdb"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/auth"
	registry "github.com/sampsonlor/ovs-webui/internal/repository/inventory"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/runtimecontrol"
)

type restoreReconciliationReport struct {
	Status             string `json:"status"`
	PreviousGeneration string `json:"previous_generation"`
	Generation         string `json:"generation"`
	ReviewSHA256       string `json:"review_sha256"`
	OVSDBRoot          string `json:"ovsdb_root"`
	OVSDBSchemaSHA256  string `json:"ovsdb_schema_sha256"`
}

func digestSHA256(value string) bool {
	_, err := hex.DecodeString(value)
	return len(value) == 64 && err == nil && strings.ToLower(value) == value
}

func restoreReconciliationFlags(flags *flag.FlagSet) (requested, valid bool) {
	valid = true
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "review-offline-restore-ovsdb", "accept-offline-restore-ovsdb":
			requested = true
		case "reconciliation-reason", "ovsdb-socket", "ovsdb-file":
		default:
			valid = false
		}
	})
	return
}

func runRestoreReconciliation(ctx context.Context, logger *slog.Logger, output io.Writer, options ovsprovider.Options, digest, reason string) int {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	provider, err := ovsprovider.New(options)
	if err != nil {
		logger.Error("reconciliation_failed", "code", "OVSDB_ENDPOINT_INVALID")
		return 2
	}
	var report restoreReconciliationReport
	err = backupop.WithOfflineRestoreReconciliation(ctx, func(recheck func() error) error {
		store, err := sqlite.OpenCurrentSchema(ctx, sqlite.Options{
			Path: backupop.CanonicalManagerDatabase, Kind: repository.Manager, SoftwareVersion: buildinfo.SoftwareVersion(),
		})
		defer store.Close()
		if err != nil {
			return err
		}
		identities, err := registry.New(store)
		if err != nil {
			return err
		}
		review, err := identities.ReviewRestored(ctx)
		if err != nil {
			return err
		}
		prior := review.Prior
		observation, err := provider.ObserveOnce(ctx, prior.Evidence)
		if err != nil {
			return apitypes.Fail(503, "OVSDB_NOT_OBSERVED")
		}
		evidence := observation.Evidence
		if !qualifiedRestoreEvidence(evidence) {
			return apitypes.Fail(503, "OVSDB_RECONCILIATION_EVIDENCE_UNAVAILABLE")
		}
		report = restoreReconciliationReport{
			Status: "review-required", PreviousGeneration: prior.Generation, Generation: prior.Generation,
			ReviewSHA256: review.Digest(observation),
			OVSDBRoot:    evidence.Root, OVSDBSchemaSHA256: evidence.Schema,
		}
		if err = recheck(); err != nil || digest == "" {
			return err
		}
		result, err := identities.AcceptRestored(ctx, observation, digest, reason)
		if err != nil {
			return err
		}
		report.Status, report.Generation = "reconciled", result.Generation
		return nil
	})
	if err != nil {
		var problem *apitypes.Problem
		var exclusion *runtimecontrol.RestoreIsolationError
		switch {
		case errors.As(err, &exclusion):
			logger.Error("reconciliation_failed", "code", exclusion.Error(), "scope", exclusion.Scope)
		case errors.As(err, &problem):
			logger.Error("reconciliation_failed", "code", auth.ErrorCode(err))
		case errors.Is(err, repository.ErrCommitUnknown):
			logger.Error("reconciliation_failed", "code", "STORAGE_COMMIT_UNKNOWN")
		default:
			logger.Error("reconciliation_failed", "code", "RESTORE_RECONCILIATION_UNAVAILABLE")
		}
		return 1
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		logger.Error("reconciliation_report_unavailable")
		return 1
	}
	return 0
}

func qualifiedRestoreEvidence(evidence inventory.Evidence) bool {
	return filepath.IsAbs(evidence.Endpoint) && evidence.Database == "Open_vSwitch" &&
		apitypes.UUID(evidence.Root) && apitypes.UUID(evidence.Boot) && digestSHA256(evidence.Schema) &&
		evidence.File.Available && evidence.File.ServerBinding == "observed-file-handle" && digestSHA256(evidence.File.Digest) &&
		evidence.File.Size > 0 && evidence.File.Length > 0
}
