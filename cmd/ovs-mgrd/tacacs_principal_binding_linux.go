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
	"syscall"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/backupop"
	"github.com/sampsonlor/ovs-webui/internal/buildinfo"
	"github.com/sampsonlor/ovs-webui/internal/ipc"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/auth"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

const (
	stageTACACSBindingFlag   = "stage-tacacs-principal-binding"
	inspectTACACSBindingFlag = "inspect-tacacs-principal-binding"
	tacacsBindingPinFlag     = "tacacs-principal-binding-sha256"
	tacacsBindingFormat      = "ovs-webui.tacacs-principal-binding.v1"
)

type approvedTACACSPrincipalBinding struct {
	Format            string             `json:"format"`
	ProviderManifest  approvedTACACSFile `json:"provider_manifest"`
	ExternalSubject   string             `json:"external_subject"`
	PrincipalID       string             `json:"principal_id"`
	PrincipalRevision string             `json:"principal_revision"`
	CapabilityCeiling []string           `json:"capability_ceiling"`
}

func requestedTACACSBinding(flags *flag.FlagSet) bool {
	requested := false
	flags.Visit(func(f *flag.Flag) {
		requested = requested || f.Name == stageTACACSBindingFlag ||
			f.Name == inspectTACACSBindingFlag || f.Name == tacacsBindingPinFlag
	})
	return requested
}

func runTACACSBinding(flags *flag.FlagSet, stageManifest, inspectManifest, pin, database, authKey string, output, failure io.Writer) int {
	valid := flags.NArg() == 0 && os.Geteuid() == 0 && database != "" && pin != ""
	selected := 0
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case stageTACACSBindingFlag, inspectTACACSBindingFlag:
			selected++
		case tacacsBindingPinFlag, "database":
		case "auth-key-file":
			valid = valid && authKey != ""
		default:
			valid = false
		}
	})
	stage := stageManifest != ""
	manifest := inspectManifest
	if stage {
		manifest = stageManifest
	}
	if !valid || selected != 1 || manifest == "" {
		fmt.Fprintln(failure, "TACACS_BINDING_CONFIGURATION_INVALID")
		return 2
	}
	if authKey == "" {
		authKey = filepath.Join(filepath.Dir(database), "auth.key")
	}
	syscall.Umask(0077)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	report := struct {
		Scope     string `json:"scope"`
		Status    string `json:"status"`
		Reason    string `json:"reason"`
		BindingID string `json:"binding_id,omitempty"`
	}{"staged-tacacs-principal-binding", "withheld", "TACACS_BINDING_REVIEW_INVALID", ""}
	if raw, ok := runtimehost.ReadApprovedHostFile(ctx, manifest, pin, 16<<10); ok {
		review, _, err := loadTACACSBindingReview(ctx, raw, pin, runtimehost.ReadApprovedHostFile)
		if err == nil {
			report.BindingID, err = reviewTACACSBinding(ctx, database, authKey, review, stage)
		}
		var reason *apitypes.Problem
		switch {
		case err == nil:
			report.Status, report.Reason = "staged", "TACACS_BINDING_STAGED"
		case errors.As(err, &reason):
			report.Reason = reason.Code
		default:
			report.Reason = "TACACS_BINDING_UNAVAILABLE"
		}
	}
	if json.NewEncoder(output).Encode(report) != nil {
		fmt.Fprintln(failure, "TACACS_BINDING_REPORT_UNAVAILABLE")
		return 1
	}
	if report.Status != "staged" {
		return 1
	}
	return 0
}

func loadTACACSBindingReview(ctx context.Context, raw []byte, pin string, read func(context.Context, string, string, int64) ([]byte, bool)) (auth.TACACSPrincipalReview, tacacsLiveReview, error) {
	var manifest approvedTACACSPrincipalBinding
	var empty auth.TACACSPrincipalReview
	if ipc.DecodeStrict(raw, &manifest) != nil || manifest.Format != tacacsBindingFormat {
		return empty, tacacsLiveReview{}, apitypes.Fail(422, "TACACS_BINDING_REVIEW_INVALID")
	}
	provider, ok := read(ctx, manifest.ProviderManifest.Path, manifest.ProviderManifest.SHA256, 16<<10)
	if !ok {
		return empty, tacacsLiveReview{}, apitypes.Fail(422, "TACACS_BINDING_PROVIDER_UNPROVEN")
	}
	// Load only the pinned transport profile and its approval files. This
	// command never connects or accepts the distinct PAP trial manifest.
	transport, err := loadTACACSLiveReview(ctx, provider, false, read)
	if err != nil {
		return empty, tacacsLiveReview{}, apitypes.Fail(422, "TACACS_BINDING_PROVIDER_UNPROVEN")
	}
	return auth.TACACSPrincipalReview{
		ProviderSHA256: manifest.ProviderManifest.SHA256, Subject: manifest.ExternalSubject,
		PrincipalID: manifest.PrincipalID, PrincipalRevision: manifest.PrincipalRevision,
		CapabilityCeiling: manifest.CapabilityCeiling, ReviewSHA256: pin,
	}, transport, nil
}

func reviewTACACSBinding(ctx context.Context, database, authKey string, review auth.TACACSPrincipalReview, stage bool) (string, error) {
	release, err := backupop.HoldPairedStartup(database)
	if err != nil {
		return "", err
	}
	defer release()
	store, err := sqlite.OpenCurrentSchema(ctx, sqlite.Options{
		Path: database, Kind: repository.Manager, SoftwareVersion: buildinfo.SoftwareVersion(),
	})
	defer store.Close()
	if err != nil {
		return "", err
	}
	key, err := authn.KeyFile(authKey, false)
	if err != nil {
		return "", err
	}
	defer clear(key)
	repo, err := auth.New(store, key)
	if err != nil {
		return "", err
	}
	return repo.ReviewTACACSPrincipalBinding(ctx, review, stage)
}
