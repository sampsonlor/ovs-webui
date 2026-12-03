//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"testing"
)

func TestTACACSTrustPreflightUsesExplicitReadOnlyMode(t *testing.T) {
	flags := flag.NewFlagSet("preflight", flag.ContinueOnError)
	path := flags.String(inspectTACACSTrustFlag, "", "")
	pin := flags.String(tacacsTrustPinFlag, "", "")
	flags.Bool("init-database", false, "")
	if err := flags.Parse([]string{"--inspect-tacacs-server-trust=/etc/staged.json", "--tacacs-server-trust-sha256=pin", "--init-database"}); err != nil {
		t.Fatal(err)
	}
	var output, failure bytes.Buffer
	if !requestedTACACSTrust(flags) || runTACACSTrust(flags, *path, *pin, &output, &failure) != 2 || output.Len() != 0 {
		t.Fatal("preflight accepted flags capable of opening or changing storage")
	}
}

func TestTACACSTrustPreflightRejectsAmbiguousOrIncompleteManifest(t *testing.T) {
	for _, raw := range []string{
		`{}`,
		`{"format":"ovs-webui.tacacs-server-trust.v1","format":"replacement"}`,
		`{"format":"ovs-webui.tacacs-server-trust.v1","unknown":true}`,
		`{"format":"ovs-webui.tacacs-server-trust.v1","peer_name":"synthetic.invalid","peer_chain":[],"issuer_crls":[]}`,
	} {
		got := checkTACACSTrust(t.Context(), []byte(raw), func(context.Context, string, string, int64) ([]byte, bool) {
			t.Fatal("invalid manifest selected a file")
			return nil, false
		})
		if got != "TACACS_TRUST_MANIFEST_INVALID" {
			t.Fatalf("invalid manifest returned %s", got)
		}
	}
	manifest := approvedTACACSTrust{
		Format: tacacsTrustFormat, PeerName: "synthetic.invalid",
		Anchor: approvedTACACSFile{Path: "/trusted/anchor.der"},
		Chain:  []approvedTACACSFile{{Path: "/trusted/leaf.der"}},
		CRLs:   []approvedTACACSFile{{Path: "/trusted/root-crl.der"}},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	got := checkTACACSTrust(t.Context(), raw, func(context.Context, string, string, int64) ([]byte, bool) {
		count++
		return nil, false
	})
	if got != "TACACS_TRUST_MATERIAL_UNAVAILABLE" || count != 1 {
		t.Fatal("an unproven anchor did not stop further reads")
	}
}
