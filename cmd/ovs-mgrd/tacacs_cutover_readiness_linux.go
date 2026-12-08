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
	inspectTACACSReadinessFlag  = "inspect-tacacs-cutover-readiness"
	tacacsReadinessPinFlag      = "tacacs-cutover-readiness-sha256"
	tacacsReadinessFormat       = "ovs-webui.tacacs-cutover-readiness.v1"
	tacacsReadinessWindowFormat = "ovs-webui.tacacs-cutover-readiness.v2"
	tacacsReadinessTrialFormat  = "ovs-webui.tacacs-cutover-readiness.v3"
)

type approvedTACACSReadiness struct {
	Format       string             `json:"format"`
	Binding      approvedTACACSFile `json:"principal_binding"`
	Trial        approvedTACACSFile `json:"login_trial"`
	ValidThrough json.RawMessage    `json:"valid_through,omitempty"`
	TrialSince   json.RawMessage    `json:"trial_observed_since,omitempty"`
}

type tacacsReadinessReview struct {
	binding   auth.TACACSPrincipalReview
	transport tacacsLiveReview
	through   time.Time
	trialPin  string
	since     time.Time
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
		review, err := loadTACACSReadiness(ctx, raw, runtimehost.ReadApprovedHostFile)
		if err == nil {
			err = verifyTACACSReadiness(ctx, database, authKey, keyDirectory, review)
		}
		var problem *apitypes.Problem
		var trustError tacacstrustpreview.ClientAdmissionError
		switch {
		case err == nil && !review.since.IsZero():
			report.Status, report.Reason = "trial-window-verified", "TACACS_CUTOVER_PAP_TRIAL_VERIFIED"
		case err == nil && !review.through.IsZero():
			report.Status, report.Reason = "window-verified", "TACACS_CUTOVER_WINDOW_VERIFIED"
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
	if report.Status == "withheld" {
		return 1
	}
	return 0
}

func loadTACACSReadiness(ctx context.Context, raw []byte, read func(context.Context, string, string, int64) ([]byte, bool)) (tacacsReadinessReview, error) {
	var manifest approvedTACACSReadiness
	var empty tacacsReadinessReview
	if ipc.DecodeStrict(raw, &manifest) != nil {
		return empty, apitypes.Fail(422, "TACACS_CUTOVER_REVIEW_INVALID")
	}
	var through, since time.Time
	now := time.Now()
	if manifest.Format != tacacsReadinessTrialFormat && len(manifest.TrialSince) != 0 {
		return empty, apitypes.Fail(422, "TACACS_CUTOVER_REVIEW_INVALID")
	}
	switch manifest.Format {
	case tacacsReadinessFormat:
		if len(manifest.ValidThrough) != 0 {
			return empty, tacacstrustpreview.CutoverWindowInvalid
		}
	case tacacsReadinessWindowFormat, tacacsReadinessTrialFormat:
		through = parseTACACSReviewTime(manifest.ValidThrough)
		if !through.After(now) {
			return empty, tacacstrustpreview.CutoverWindowInvalid
		}
	default:
		return empty, apitypes.Fail(422, "TACACS_CUTOVER_REVIEW_INVALID")
	}
	if manifest.Format == tacacsReadinessTrialFormat {
		since = parseTACACSReviewTime(manifest.TrialSince)
		if since.IsZero() || since.After(now) {
			return empty, tacacstrustpreview.PAPTrialEvidenceUnproven
		}
	}
	bindingRaw, ok := read(ctx, manifest.Binding.Path, manifest.Binding.SHA256, 16<<10)
	if !ok {
		return empty, apitypes.Fail(422, "TACACS_BINDING_REVIEW_INVALID")
	}
	binding, transport, err := loadTACACSBindingReview(ctx, bindingRaw, manifest.Binding.SHA256, read)
	if err != nil {
		return empty, err
	}
	trialRaw, ok := read(ctx, manifest.Trial.Path, manifest.Trial.SHA256, 16<<10)
	if !ok {
		return empty, apitypes.Fail(422, "TACACS_CUTOVER_TRIAL_UNPROVEN")
	}
	trial, err := loadTACACSLiveReview(ctx, trialRaw, true, read)
	if err != nil {
		return empty, err
	}
	if trial.destination != transport.destination || trial.serverSHA256 != transport.serverSHA256 ||
		trial.client.ManifestSHA256 != transport.client.ManifestSHA256 {
		return empty, apitypes.Fail(409, "TACACS_CUTOVER_TRIAL_TRANSPORT_MISMATCH")
	}
	if strings.EqualFold(trial.principal, binding.Subject) {
		return empty, apitypes.Fail(409, "TACACS_CUTOVER_TRIAL_IDENTITY_OVERLAP")
	}
	return tacacsReadinessReview{binding: binding, transport: transport, through: through,
		trialPin: manifest.Trial.SHA256, since: since}, nil
}

func parseTACACSReviewTime(raw json.RawMessage) time.Time {
	var value string
	if json.Unmarshal(raw, &value) == nil {
		parsed, err := time.Parse(time.RFC3339, value)
		if err == nil && parsed.UTC().Format(time.RFC3339) == value {
			return parsed
		}
	}
	return time.Time{}
}

func verifyTACACSReadiness(ctx context.Context, database, authKey, keyDirectory string, review tacacsReadinessReview) error {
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
		if _, err := repo.ReviewTACACSPrincipalBinding(ctx, review.binding, false); err != nil {
			return err
		}
		if err := store.ReviewTACACSClientTrust(ctx, review.transport.server, review.transport.client, review.through); err != nil {
			return err
		}
		if !review.since.IsZero() {
			if err := store.VerifyTACACSTrialAcceptance(ctx, review.transport.client.Identity, review.trialPin, review.since); err != nil {
				return err
			}
		}
		if !review.through.IsZero() && !review.through.After(time.Now()) {
			return tacacstrustpreview.CutoverWindowInvalid
		}
		return ctx.Err()
	})
}
