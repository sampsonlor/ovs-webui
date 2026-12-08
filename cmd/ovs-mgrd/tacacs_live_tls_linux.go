//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/ipc"
	"github.com/sampsonlor/ovs-webui/internal/repository/secrets"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
	"github.com/sampsonlor/ovs-webui/internal/tacacstrustpreview"
)

const (
	inspectTACACSLiveTLSFlag = "inspect-tacacs-live-tls"
	qualifyTACACSPAPFlag     = "qualify-tacacs-login"
	tacacsLiveTLSPinFlag     = "tacacs-live-tls-sha256"
	tacacsLiveTLSFormat      = "ovs-webui.tacacs-live-tls.v1"
	tacacsPAPTrialFormat     = "ovs-webui.tacacs-pap-trial.v1"
)

type approvedTACACSLiveTLS struct {
	Format          string             `json:"format"`
	Destination     string             `json:"destination"`
	ServerTrust     approvedTACACSFile `json:"server_trust"`
	ClientAdmission approvedTACACSFile `json:"client_admission"`
	TrialPrincipal  string             `json:"trial_principal,omitempty"`
}

type tacacsLiveReview struct {
	destination  netip.AddrPort
	server       tacacstrustpreview.LiveServerTrust
	serverSHA256 string
	client       tacacstrustpreview.ClientTrust
	principal    string
}

func requestedTACACSLiveTLS(flags *flag.FlagSet) bool {
	requested := false
	flags.Visit(func(f *flag.Flag) {
		requested = requested || f.Name == inspectTACACSLiveTLSFlag || f.Name == qualifyTACACSPAPFlag || f.Name == tacacsLiveTLSPinFlag
	})
	return requested
}

func runTACACSLiveTLS(flags *flag.FlagSet, manifest, trialManifest, pin, database, keyDirectory string, input *os.File, output, failure io.Writer) int {
	valid := flags.NArg() == 0 && os.Geteuid() == 0 && pin != "" && database != ""
	selected := 0
	trial := trialManifest != ""
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case inspectTACACSLiveTLSFlag, qualifyTACACSPAPFlag:
			selected++
		case tacacsLiveTLSPinFlag, "database":
		case "secret-key-directory":
			valid = valid && keyDirectory != ""
		default:
			valid = false
		}
	})
	if trial {
		manifest = trialManifest
	}
	if !valid || selected != 1 || manifest == "" {
		fmt.Fprintln(failure, "TACACS_LIVE_TLS_CONFIGURATION_INVALID")
		return 2
	}
	if keyDirectory == "" {
		keyDirectory = filepath.Join(filepath.Dir(database), "secret-keys")
	}
	syscall.Umask(0077)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var err error = tacacstrustpreview.LiveDestinationUnproven
	var outcome tacacstrustpreview.PAPTrialOutcome
	if raw, ok := runtimehost.ReadApprovedHostFile(ctx, manifest, pin, 16<<10); ok {
		var review tacacsLiveReview
		review, err = loadTACACSLiveReview(ctx, raw, trial, runtimehost.ReadApprovedHostFile)
		if err == nil {
			err = withTACACSClientStore(ctx, database, keyDirectory, func(store *secrets.Store) error {
				if trial {
					readContext, cancel := context.WithTimeout(ctx, 10*time.Second)
					defer cancel()
					password, err := readTACACSTrialPassword(readContext, input)
					if err != nil {
						return err
					}
					defer clear(password)
					outcome, err = store.TestTACACSClientLogin(ctx, review.destination, review.server, review.client, review.principal, pin, password)
					return err
				}
				return store.ProbeTACACSClientTLS(ctx, review.destination, review.server, review.client)
			})
		}
	}
	report := struct {
		Scope  string `json:"scope"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	}{"tacacs-live-tls-transport", "withheld", "TACACS_LIVE_TLS_UNAVAILABLE"}
	if trial {
		report.Scope, report.Reason = "tacacs-provider-login-trial", "TACACS_PAP_TRIAL_UNAVAILABLE"
	}
	var approvedError tacacstrustpreview.ClientAdmissionError
	switch {
	case err == nil && trial:
		report.Status = string(outcome)
		switch outcome {
		case tacacstrustpreview.PAPTrialAccepted:
			report.Reason = "TACACS_PAP_TRIAL_ACCEPTED"
		case tacacstrustpreview.PAPTrialRejected:
			report.Reason = "TACACS_PAP_TRIAL_REJECTED"
		case tacacstrustpreview.PAPTrialError:
			report.Reason = "TACACS_PAP_TRIAL_PROVIDER_ERROR"
		}
	case err == nil:
		report.Status, report.Reason = "observed", "TACACS_LIVE_TLS_BOUND_HANDSHAKES_OBSERVED"
	case errors.As(err, &approvedError):
		report.Reason = approvedError.Error()
	case errors.Is(err, secrets.ErrTACACSClientRequestMissing):
		report.Reason = secrets.ErrTACACSClientRequestMissing.Error()
	}
	if json.NewEncoder(output).Encode(report) != nil {
		fmt.Fprintln(failure, "TACACS_LIVE_TLS_REPORT_UNAVAILABLE")
		return 1
	}
	if err != nil || trial && outcome != tacacstrustpreview.PAPTrialAccepted {
		return 1
	}
	return 0
}

func loadTACACSLiveReview(ctx context.Context, raw []byte, trial bool, read func(context.Context, string, string, int64) ([]byte, bool)) (tacacsLiveReview, error) {
	var manifest approvedTACACSLiveTLS
	if ipc.DecodeStrict(raw, &manifest) != nil {
		return tacacsLiveReview{}, tacacstrustpreview.LiveDestinationUnproven
	}
	if trial {
		if manifest.Format != tacacsPAPTrialFormat || !tacacstrustpreview.ValidPAPTrialPrincipal(manifest.TrialPrincipal) {
			return tacacsLiveReview{}, tacacstrustpreview.PAPTrialInvalidInput
		}
	} else if manifest.Format != tacacsLiveTLSFormat || manifest.TrialPrincipal != "" {
		return tacacsLiveReview{}, tacacstrustpreview.LiveDestinationUnproven
	}
	destination, err := netip.ParseAddrPort(manifest.Destination)
	if err != nil || destination.String() != manifest.Destination || !tacacstrustpreview.ValidProbeDestination(destination) {
		return tacacsLiveReview{}, tacacstrustpreview.LiveDestinationUnproven
	}
	serverRaw, ok := read(ctx, manifest.ServerTrust.Path, manifest.ServerTrust.SHA256, 16<<10)
	if !ok {
		return tacacsLiveReview{}, tacacstrustpreview.LiveServerUnproven
	}
	server, reason := loadTACACSServerTrust(ctx, serverRaw, read)
	if reason != "" {
		return tacacsLiveReview{}, tacacstrustpreview.LiveServerUnproven
	}
	clientRaw, ok := read(ctx, manifest.ClientAdmission.Path, manifest.ClientAdmission.SHA256, 16<<10)
	if !ok {
		return tacacsLiveReview{}, tacacstrustpreview.ClientTrustUnavailable
	}
	client, err := loadTACACSClientAdmission(ctx, clientRaw, manifest.ClientAdmission.SHA256, read)
	if err != nil {
		return tacacsLiveReview{}, err
	}
	return tacacsLiveReview{destination: destination, server: server, serverSHA256: manifest.ServerTrust.SHA256,
		client: client, principal: manifest.TrialPrincipal}, nil
}
