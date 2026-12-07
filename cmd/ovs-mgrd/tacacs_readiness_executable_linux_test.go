//go:build linux

package main

import (
	"context"
	"database/sql"
	"io"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
)

func verifyTACACSReadinessFixture(t *testing.T, dir string, trial approvedTACACSLiveTLS, trialFile approvedTACACSFile, withheldTrials []withheldTACACSTrial, run func(int, io.Reader, ...string) []byte, withManagerGuard func(func(*sqlite.Store))) {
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
	writeBinding := func(name string, profile approvedTACACSLiveTLS) approvedTACACSFile {
		t.Helper()
		profile.Format, profile.TrialPrincipal = tacacsLiveTLSFormat, ""
		return writeManifest(name+"-binding.json", approvedTACACSPrincipalBinding{
			Format:            tacacsBindingFormat,
			ProviderManifest:  writeManifest(name+"-provider.json", profile),
			ExternalSubject:   mapped,
			PrincipalID:       principalID,
			PrincipalRevision: revision,
			CapabilityCeiling: []string{"inventory.read"},
		})
	}
	preflight := func(name string, binding, referencedTrial approvedTACACSFile, exit int, status, reason string) {
		t.Helper()
		input := writeManifest(name, approvedTACACSReadiness{
			Format: tacacsReadinessFormat, Binding: binding, Trial: referencedTrial,
		})
		raw := run(exit, nil, "--"+inspectTACACSReadinessFlag, input.Path, "--"+tacacsReadinessPinFlag, input.SHA256)
		expectTACACSFixtureReport(t, raw, "tacacs-offline-cutover-readiness", status, reason)
	}
	binding := writeBinding("current", trial)
	preflight("unstaged-readiness.json", binding, trialFile, 1, "withheld", "TACACS_BINDING_NOT_STAGED")
	run(0, nil, "--"+stageTACACSBindingFlag, binding.Path, "--"+tacacsBindingPinFlag, binding.SHA256)
	preflight("verified-readiness.json", binding, trialFile, 0, "inputs-verified", "TACACS_CUTOVER_INPUTS_VERIFIED")
	for _, withheld := range withheldTrials {
		changedBinding := writeBinding(withheld.name, withheld.profile)
		run(0, nil, "--"+stageTACACSBindingFlag, changedBinding.Path, "--"+tacacsBindingPinFlag, changedBinding.SHA256)
		preflight(withheld.name+"-readiness.json", changedBinding, withheld.file, 1, "withheld", "TACACS_LIVE_SERVER_TRUST_UNPROVEN")
	}
	preflight("verified-retry-readiness.json", binding, trialFile, 0, "inputs-verified", "TACACS_CUTOVER_INPUTS_VERIFIED")
	withManagerGuard(func(_ *sqlite.Store) {
		preflight("locked-readiness.json", binding, trialFile, 1, "withheld", "TACACS_CUTOVER_REVIEW_UNAVAILABLE")
	})

	changedTrial := trial
	addr := netip.MustParseAddrPort(trial.Destination)
	changedTrial.Destination = netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), addr.Port()).String()
	preflight("mismatched-readiness.json", binding, writeManifest("different-endpoint.json", changedTrial), 1, "withheld", "TACACS_CUTOVER_TRIAL_TRANSPORT_MISMATCH")
	changedTrial = trial
	changedTrial.TrialPrincipal = strings.ToUpper(mapped)
	preflight("overlapping-readiness.json", binding, writeManifest("overlapping-trial.json", changedTrial), 1, "withheld", "TACACS_CUTOVER_TRIAL_IDENTITY_OVERLAP")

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
			if want := 1 + len(withheldTrials); bindings != want || audits != want {
				t.Fatalf("preflight changed dormant binding state: %d bindings, %d stage audits", bindings, audits)
			}
			_, err := tx.ExecContext(ctx, "UPDATE principals SET disabled=1 WHERE name=?", emergency)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	})
	preflight("no-recovery-readiness.json", binding, trialFile, 1, "withheld", "LAST_LOCAL_ADMINISTRATOR")
	t.Log("isolated Manager verified dormant mapping, exact trial transport, current client custody and Local emergency record without a provider connection")
}
