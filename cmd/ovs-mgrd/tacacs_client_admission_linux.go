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

	"github.com/sampsonlor/ovs-webui/internal/ipc"
	"github.com/sampsonlor/ovs-webui/internal/repository/secrets"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
	"github.com/sampsonlor/ovs-webui/internal/tacacstrustpreview"
)

const (
	admitTACACSClientCertificateFlag = "admit-tacacs-client-certificate"
	refreshTACACSClientCRLFlag       = "refresh-tacacs-client-crls"
	tacacsClientCertificatePinFlag   = "tacacs-client-certificate-sha256"
	previousTACACSClientManifestFlag = "previous-tacacs-client-certificate"
	previousTACACSClientPinFlag      = "previous-tacacs-client-certificate-sha256"
	tacacsClientCertificateFormat    = "ovs-webui.tacacs-client-certificate.v1"
)

type approvedTACACSClientCertificate struct {
	Format     string               `json:"format"`
	ClientName string               `json:"client_name"`
	Anchor     approvedTACACSFile   `json:"anchor"`
	Chain      []approvedTACACSFile `json:"client_chain"`
	CRLs       []approvedTACACSFile `json:"issuer_crls"`
}

type tacacsClientAdmissionOptions struct {
	admit, refresh, pin, previous, previousPin string
}

func registerTACACSClientAdmissionFlags(flags *flag.FlagSet) *tacacsClientAdmissionOptions {
	options := new(tacacsClientAdmissionOptions)
	flags.StringVar(&options.admit, admitTACACSClientCertificateFlag, "", "Offline root action to admit a pinned issued TACACS+ client certificate")
	flags.StringVar(&options.refresh, refreshTACACSClientCRLFlag, "", "Offline root action to advance issuer CRLs for the exact staged TACACS+ client")
	flags.StringVar(&options.pin, tacacsClientCertificatePinFlag, "", "Independently approved SHA-256 for the TACACS+ client certificate manifest")
	flags.StringVar(&options.previous, previousTACACSClientManifestFlag, "", "Archived manifest for the currently admitted TACACS+ client CRLs")
	flags.StringVar(&options.previousPin, previousTACACSClientPinFlag, "", "Independently approved SHA-256 for the archived TACACS+ client certificate manifest")
	return options
}

func requestedTACACSClientAdmission(flags *flag.FlagSet) bool {
	requested := false
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case admitTACACSClientCertificateFlag, refreshTACACSClientCRLFlag, tacacsClientCertificatePinFlag,
			previousTACACSClientManifestFlag, previousTACACSClientPinFlag:
			requested = true
		}
	})
	return requested
}

func runTACACSClientAdmission(flags *flag.FlagSet, options *tacacsClientAdmissionOptions, database, keyDirectory string, output, failure io.Writer) int {
	refresh := options.refresh != ""
	valid := flags.NArg() == 0 && os.Geteuid() == 0 && options.pin != "" && database != ""
	manifest := options.admit
	if refresh {
		manifest = options.refresh
		valid = valid && options.previous != "" && options.previousPin != ""
	}
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case admitTACACSClientCertificateFlag:
			valid = valid && !refresh && manifest != ""
		case refreshTACACSClientCRLFlag, previousTACACSClientManifestFlag, previousTACACSClientPinFlag:
			valid = valid && refresh
		case tacacsClientCertificatePinFlag, "database":
		case "secret-key-directory":
			valid = valid && keyDirectory != ""
		default:
			valid = false
		}
	})
	if !valid || manifest == "" {
		fmt.Fprintln(failure, "TACACS_CLIENT_ADMISSION_CONFIGURATION_INVALID")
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

	approved, err := readTACACSClientAdmission(ctx, manifest, options.pin)
	var previous tacacstrustpreview.ClientTrust
	if err == nil && refresh {
		previous, err = readTACACSClientAdmission(ctx, options.previous, options.previousPin)
	}
	var revoked bool
	if err == nil {
		err = withTACACSClientStore(ctx, database, keyDirectory, func(store *secrets.Store) error {
			if refresh {
				var err error
				revoked, err = store.RefreshTACACSClientRevocation(ctx, previous, approved)
				return err
			}
			return store.AdmitTACACSClientCertificate(ctx, approved)
		})
	}
	report := struct {
		Scope  string `json:"scope"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	}{"staged-tacacs-client-certificate", "withheld", "TACACS_CLIENT_ADMISSION_UNAVAILABLE"}
	var approvedError tacacstrustpreview.ClientAdmissionError
	switch {
	case err == nil && revoked:
		report.Status, report.Reason = "revoked", tacacstrustpreview.ClientCertificateRevoked.Error()
	case err == nil && refresh:
		report.Status, report.Reason = "refreshed", "TACACS_CLIENT_CRLS_REFRESHED"
	case err == nil:
		report.Status, report.Reason = "admitted", "TACACS_CLIENT_CERTIFICATE_ADMITTED"
	case errors.As(err, &approvedError):
		report.Reason = approvedError.Error()
	case errors.Is(err, secrets.ErrTACACSClientRequestMissing):
		report.Reason = secrets.ErrTACACSClientRequestMissing.Error()
	}
	if json.NewEncoder(output).Encode(report) != nil {
		fmt.Fprintln(failure, "TACACS_CLIENT_ADMISSION_REPORT_UNAVAILABLE")
		return 1
	}
	if err != nil {
		return 1
	}
	return 0
}

func readTACACSClientAdmission(ctx context.Context, path, pin string) (tacacstrustpreview.ClientTrust, error) {
	raw, ok := runtimehost.ReadApprovedHostFile(ctx, path, pin, 16<<10)
	if !ok {
		return tacacstrustpreview.ClientTrust{}, tacacstrustpreview.ClientTrustUnavailable
	}
	return loadTACACSClientAdmission(ctx, raw, pin, runtimehost.ReadApprovedHostFile)
}

func loadTACACSClientAdmission(ctx context.Context, raw []byte, pin string, read func(context.Context, string, string, int64) ([]byte, bool)) (tacacstrustpreview.ClientTrust, error) {
	var manifest approvedTACACSClientCertificate
	var empty tacacstrustpreview.ClientTrust
	if ipc.DecodeStrict(raw, &manifest) != nil || manifest.Format != tacacsClientCertificateFormat ||
		!tacacstrustpreview.ValidClientIdentity(manifest.ClientName) ||
		len(manifest.Chain) == 0 || len(manifest.Chain) > tacacstrustpreview.MaxCertificateChain ||
		len(manifest.CRLs) == 0 || len(manifest.CRLs) > tacacstrustpreview.MaxIssuerCRLs {
		return empty, tacacstrustpreview.ClientTrustUnavailable
	}
	anchor, ok := readTACACSMaterial(ctx, []approvedTACACSFile{manifest.Anchor}, tacacstrustpreview.MaxCertificateBytes, read)
	if !ok {
		return empty, tacacstrustpreview.ClientTrustUnavailable
	}
	chain, ok := readTACACSMaterial(ctx, manifest.Chain, tacacstrustpreview.MaxCertificateBytes, read)
	if !ok {
		return empty, tacacstrustpreview.ClientTrustUnavailable
	}
	crls, ok := readTACACSMaterial(ctx, manifest.CRLs, tacacstrustpreview.MaxIssuerCRLBytes, read)
	if !ok || ctx.Err() != nil {
		return empty, tacacstrustpreview.ClientRevocationUnknown
	}
	return tacacstrustpreview.ClientTrust{Identity: manifest.ClientName, ManifestSHA256: pin, Anchor: anchor[0], Chain: chain, CRLs: crls}, nil
}
