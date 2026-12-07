//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/ipc"
	"github.com/sampsonlor/ovs-webui/internal/repository/auth"
	"github.com/sampsonlor/ovs-webui/internal/repository/secrets"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
	"github.com/sampsonlor/ovs-webui/internal/tacacstrustpreview"
)

const (
	inspectTACACSReadinessFlag = "inspect-tacacs-cutover-readiness"
	tacacsReadinessPinFlag     = "tacacs-cutover-readiness-sha256"
	tacacsReadinessFormat      = "ovs-webui.tacacs-cutover-readiness.v1"
)

type approvedTACACSReadiness struct {
	Format  string             `json:"format"`
	Binding approvedTACACSFile `json:"principal_binding"`
	Trial   approvedTACACSFile `json:"login_trial"`
}

func requestedTACACSReadiness(flags *flag.FlagSet) bool {
	requested := false
	flags.Visit(func(f *flag.Flag) {
		requested = requested || f.Name == inspectTACACSReadinessFlag || f.Name == tacacsReadinessPinFlag
	})
	return requested
}

func runTACACSReadiness(flags *flag.FlagSet, manifest, pin, database, authKey, keyDirectory string, output, failure io.Writer) int {
	valid := flags.NArg() == 0 && os.Geteuid() == 0 && manifest != "" && pin != "" && database != ""
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case inspectTACACSReadinessFlag, tacacsReadinessPinFlag, "database":
		case "auth-key-file":
			valid = valid && authKey != ""
		case "secret-key-directory":
			valid = valid && keyDirectory != ""
		default:
			valid = false
		}
	})
	if !valid || !requestedTACACSReadiness(flags) {
		fmt.Fprintln(failure, "TACACS_CUTOVER_CONFIGURATION_INVALID")
		return 2
	}
	if authKey == "" {
		authKey = filepath.Join(filepath.Dir(database), "auth.key")
	}
	if keyDirectory == "" {
		keyDirectory = filepath.Join(filepath.Dir(database), "secret-keys")
	}
	syscall.Umask(0077)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	report := struct {
		Scope  string `json:"scope"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	}{"tacacs-offline-cutover-readiness", "withheld", "TACACS_CUTOVER_REVIEW_INVALID"}
	if raw, ok := runtimehost.ReadApprovedHostFile(ctx, manifest, pin, 16<<10); ok {
		binding, transport, err := loadTACACSReadiness(ctx, raw, runtimehost.ReadApprovedHostFile)
		if err == nil {
			err = verifyTACACSReadiness(ctx, database, authKey, keyDirectory, binding, transport)
		}
		var problem *apitypes.Problem
		var trustError tacacstrustpreview.ClientAdmissionError
		switch {
		case err == nil:
			report.Status, report.Reason = "inputs-verified", "TACACS_CUTOVER_INPUTS_VERIFIED"
		case errors.As(err, &problem):
			report.Reason = problem.Code
		case errors.As(err, &trustError):
			report.Reason = trustError.Error()
		case errors.Is(err, secrets.ErrTACACSClientRequestMissing):
			report.Reason = secrets.ErrTACACSClientRequestMissing.Error()
		default:
			report.Reason = "TACACS_CUTOVER_REVIEW_UNAVAILABLE"
		}
	}
	if json.NewEncoder(output).Encode(report) != nil {
		fmt.Fprintln(failure, "TACACS_CUTOVER_REPORT_UNAVAILABLE")
		return 1
	}
	if report.Status != "inputs-verified" {
		return 1
	}
	return 0
}

func loadTACACSReadiness(ctx context.Context, raw []byte, read func(context.Context, string, string, int64) ([]byte, bool)) (auth.TACACSPrincipalReview, tacacsLiveReview, error) {
	var manifest approvedTACACSReadiness
	var empty auth.TACACSPrincipalReview
	if ipc.DecodeStrict(raw, &manifest) != nil || manifest.Format != tacacsReadinessFormat {
		return empty, tacacsLiveReview{}, apitypes.Fail(422, "TACACS_CUTOVER_REVIEW_INVALID")
	}
	bindingRaw, ok := read(ctx, manifest.Binding.Path, manifest.Binding.SHA256, 16<<10)
	if !ok {
		return empty, tacacsLiveReview{}, apitypes.Fail(422, "TACACS_BINDING_REVIEW_INVALID")
	}
	binding, transport, err := loadTACACSBindingReview(ctx, bindingRaw, manifest.Binding.SHA256, read)
	if err != nil {
		return empty, tacacsLiveReview{}, err
	}
	trialRaw, ok := read(ctx, manifest.Trial.Path, manifest.Trial.SHA256, 16<<10)
	if !ok {
		return empty, tacacsLiveReview{}, apitypes.Fail(422, "TACACS_CUTOVER_TRIAL_UNPROVEN")
	}
	trial, err := loadTACACSLiveReview(ctx, trialRaw, true, read)
	if err != nil {
		return empty, tacacsLiveReview{}, err
	}
	if trial.destination != transport.destination || trial.serverSHA256 != transport.serverSHA256 ||
		trial.client.ManifestSHA256 != transport.client.ManifestSHA256 {
		return empty, tacacsLiveReview{}, apitypes.Fail(409, "TACACS_CUTOVER_TRIAL_TRANSPORT_MISMATCH")
	}
	if strings.EqualFold(trial.principal, binding.Subject) {
		return empty, tacacsLiveReview{}, apitypes.Fail(409, "TACACS_CUTOVER_TRIAL_IDENTITY_OVERLAP")
	}
	return binding, transport, nil
}

func verifyTACACSReadiness(ctx context.Context, database, authKey, keyDirectory string, binding auth.TACACSPrincipalReview, transport tacacsLiveReview) error {
	return withTACACSClientStore(ctx, database, keyDirectory, func(store *secrets.Store) error {
		key, err := authn.KeyFile(authKey, false)
		if err != nil {
			return err
		}
		defer clear(key)
		repo, err := auth.New(store.DB, key)
		if err != nil {
			return err
		}
		if _, err := repo.ReviewTACACSPrincipalBinding(ctx, binding, false); err != nil {
			return err
		}
		if err := store.ReviewTACACSClientTrust(ctx, transport.server, transport.client); err != nil {
			return err
		}
		return ctx.Err()
	})
}
