//go:build linux

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/ipc"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
	"github.com/sampsonlor/ovs-webui/internal/tacacstrustpreview"
)

const (
	inspectTACACSTrustFlag = "inspect-tacacs-server-trust"
	tacacsTrustPinFlag     = "tacacs-server-trust-sha256"
	tacacsTrustFormat      = "ovs-webui.tacacs-server-trust.v1"
)

type approvedTACACSFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type approvedTACACSTrust struct {
	Format   string               `json:"format"`
	PeerName string               `json:"peer_name"`
	Anchor   approvedTACACSFile   `json:"anchor"`
	Chain    []approvedTACACSFile `json:"peer_chain"`
	CRLs     []approvedTACACSFile `json:"issuer_crls"`
}

func requestedTACACSTrust(flags *flag.FlagSet) bool {
	requested := false
	flags.Visit(func(f *flag.Flag) {
		requested = requested || f.Name == inspectTACACSTrustFlag || f.Name == tacacsTrustPinFlag
	})
	return requested
}

func runTACACSTrust(flags *flag.FlagSet, manifest, pin string, output, failure io.Writer) int {
	if os.Geteuid() != 0 || flags.NArg() != 0 || flags.NFlag() != 2 || manifest == "" || pin == "" {
		fmt.Fprintln(failure, "TACACS_TRUST_PREFLIGHT_CONFIGURATION_INVALID")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	reason := "TACACS_TRUST_MATERIAL_UNAVAILABLE"
	if raw, ok := runtimehost.ReadApprovedHostFile(ctx, manifest, pin, 16<<10); ok {
		reason = checkTACACSTrust(ctx, raw, runtimehost.ReadApprovedHostFile)
	}
	report := struct {
		Scope  string `json:"scope"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	}{"staged-tacacs-server-trust", "withheld", reason}
	if reason == "TACACS_TRUST_SNAPSHOT_VERIFIED" {
		report.Status = "verified"
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		fmt.Fprintln(failure, "TACACS_TRUST_PREFLIGHT_REPORT_UNAVAILABLE")
		return 1
	}
	if report.Status != "verified" {
		return 1
	}
	return 0
}

func checkTACACSTrust(ctx context.Context, raw []byte, read func(context.Context, string, string, int64) ([]byte, bool)) string {
	review, reason := loadTACACSServerTrust(ctx, raw, read)
	if reason != "" {
		return reason
	}
	reason = tacacstrustpreview.CheckServerSnapshot(review.Identity, review.Anchor, review.Chain, review.CRLs, time.Now())
	if ctx.Err() != nil {
		return "TACACS_TRUST_MATERIAL_UNAVAILABLE"
	}
	return reason
}

func loadTACACSServerTrust(ctx context.Context, raw []byte, read func(context.Context, string, string, int64) ([]byte, bool)) (tacacstrustpreview.LiveServerTrust, string) {
	var manifest approvedTACACSTrust
	var empty tacacstrustpreview.LiveServerTrust
	if ipc.DecodeStrict(raw, &manifest) != nil || manifest.Format != tacacsTrustFormat ||
		manifest.PeerName == "" || len(manifest.Chain) < 1 || len(manifest.Chain) > tacacstrustpreview.MaxCertificateChain ||
		len(manifest.CRLs) < 1 || len(manifest.CRLs) > tacacstrustpreview.MaxIssuerCRLs {
		return empty, "TACACS_TRUST_MANIFEST_INVALID"
	}
	anchor, ok := readTACACSMaterial(ctx, []approvedTACACSFile{manifest.Anchor}, tacacstrustpreview.MaxCertificateBytes, read)
	if !ok {
		return empty, "TACACS_TRUST_MATERIAL_UNAVAILABLE"
	}
	chain, ok := readTACACSMaterial(ctx, manifest.Chain, tacacstrustpreview.MaxCertificateBytes, read)
	if !ok {
		return empty, "TACACS_TRUST_MATERIAL_UNAVAILABLE"
	}
	crls, ok := readTACACSMaterial(ctx, manifest.CRLs, tacacstrustpreview.MaxIssuerCRLBytes, read)
	if !ok || ctx.Err() != nil {
		return empty, "TACACS_TRUST_MATERIAL_UNAVAILABLE"
	}
	return tacacstrustpreview.LiveServerTrust{Identity: manifest.PeerName, Anchor: anchor[0], Chain: chain, CRLs: crls}, ""
}

func readTACACSMaterial(ctx context.Context, files []approvedTACACSFile, limit int64, read func(context.Context, string, string, int64) ([]byte, bool)) ([]tacacstrustpreview.Material, bool) {
	result := make([]tacacstrustpreview.Material, len(files))
	for i, file := range files {
		der, ok := read(ctx, file.Path, file.SHA256, limit)
		if !ok {
			return nil, false
		}
		result[i] = tacacstrustpreview.Material{DER: der, SHA256: file.SHA256}
	}
	return result, true
}
