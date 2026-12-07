//go:build linux

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
)

func verifyTACACSReadinessFixture(t *testing.T, dir string, trial approvedTACACSLiveTLS, trialFile approvedTACACSFile, run func(int, io.Reader, ...string) []byte, withManagerGuard func(func(*sqlite.Store))) {
	t.Helper()
	const emergency = "synthetic-emergency-admin"
	const mapped = "Synthetic.Provider.Reader"
	const reader = "synthetic-mapped-reader"
	run(0, nil, "--init-auth-key")
	run(0, strings.NewReader("synthetic-emergency-passphrase\n"), "--bootstrap-admin", emergency)
	principalID, revision := repository.NewID(), repository.NewID()
	withManagerGuard(func(store *sqlite.Store) {
		if err := store.Write(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
			// Seed a restricted identity in this disposable database without
			// creating a second session or duplicating password hashing logic.
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO principals SELECT ?,?,0,password_verifier FROM principals WHERE name=?
			`, principalID, reader, emergency); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO auth_principals VALUES(?,?,?)",
				principalID, revision, time.Now().Unix()); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO principal_roles SELECT ?,role_id FROM auth_roles WHERE name='Reader'", principalID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	})

	writeManifest := func(name string, v any) approvedTACACSFile {
		t.Helper()
		return writeTACACSTrialFixtureFile(t, dir, name, encodeTACACSTrialFixture(t, v))
	}
	provider := trial
	provider.Format, provider.TrialPrincipal = tacacsLiveTLSFormat, ""
	binding := writeManifest("readiness-binding.json", approvedTACACSPrincipalBinding{
		Format:            tacacsBindingFormat,
		ProviderManifest:  writeManifest("readiness-provider.json", provider),
		ExternalSubject:   mapped,
		PrincipalID:       principalID,
		PrincipalRevision: revision,
		CapabilityCeiling: []string{"inventory.read"},
	})
	preflight := func(name string, referencedTrial approvedTACACSFile, exit int, status, reason string) {
		t.Helper()
		input := writeManifest(name, approvedTACACSReadiness{
			Format: tacacsReadinessFormat, Binding: binding, Trial: referencedTrial,
		})
		var report map[string]string
		raw := run(exit, nil, "--"+inspectTACACSReadinessFlag, input.Path, "--"+tacacsReadinessPinFlag, input.SHA256)
		if json.Unmarshal(raw, &report) != nil || len(report) != 3 ||
			report["scope"] != "tacacs-offline-cutover-readiness" ||
			report["status"] != status || report["reason"] != reason {
			t.Fatalf("offline readiness did not report %s", reason)
		}
	}
	preflight("unstaged-readiness.json", trialFile, 1, "withheld", "TACACS_BINDING_NOT_STAGED")
	run(0, nil, "--"+stageTACACSBindingFlag, binding.Path, "--"+tacacsBindingPinFlag, binding.SHA256)
	preflight("verified-readiness.json", trialFile, 0, "inputs-verified", "TACACS_CUTOVER_INPUTS_VERIFIED")
	preflight("verified-retry-readiness.json", trialFile, 0, "inputs-verified", "TACACS_CUTOVER_INPUTS_VERIFIED")
	withManagerGuard(func(_ *sqlite.Store) {
		preflight("locked-readiness.json", trialFile, 1, "withheld", "TACACS_CUTOVER_REVIEW_UNAVAILABLE")
	})

	changedTrial := trial
	addr := netip.MustParseAddrPort(trial.Destination)
	changedTrial.Destination = netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), addr.Port()).String()
	preflight("mismatched-readiness.json", writeManifest("different-endpoint.json", changedTrial), 1, "withheld", "TACACS_CUTOVER_TRIAL_TRANSPORT_MISMATCH")
	changedTrial = trial
	changedTrial.TrialPrincipal = strings.ToUpper(mapped)
	preflight("overlapping-readiness.json", writeManifest("overlapping-trial.json", changedTrial), 1, "withheld", "TACACS_CUTOVER_TRIAL_IDENTITY_OVERLAP")

	withManagerGuard(func(store *sqlite.Store) {
		if err := store.Write(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
			var bindings, audits int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM tacacs_staged_principal_bindings").Scan(&bindings); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM auth_audit WHERE operation=?",
				"tacacs-binding-stage").Scan(&audits); err != nil {
				return err
			}
			if bindings != 1 || audits != 1 {
				t.Fatalf("preflight changed dormant binding state: %d bindings, %d stage audits", bindings, audits)
			}
			_, err := tx.ExecContext(ctx, "UPDATE principals SET disabled=1 WHERE name=?", emergency)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	})
	preflight("no-recovery-readiness.json", trialFile, 1, "withheld", "LAST_LOCAL_ADMINISTRATOR")
	t.Log("isolated Manager verified dormant mapping, exact trial transport, current client custody and Local emergency record without a provider connection")
}
