import json
import os
import sqlite3
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from native_qualification import (
    EMPTY_CERT_CONTROL_UNPROVEN,
    MANAGER_PAP_OUTCOMES,
    POSITIVE_RECEIPT_UNOBSERVED,
    exact_fixture_file,
    fixture_handshake_result,
    manager_cli_report,
    manager_fixture_gate,
    manager_grant_counts,
    manager_invocation,
    verify_manager_evidence,
)


class ManagerCompatibilityEvidence(unittest.TestCase):
    def test_fixture_proof_requires_stock_default_and_explicit_isolation_controls(self):
        stock = {"status": EMPTY_CERT_CONTROL_UNPROVEN}
        enabled = {"status": POSITIVE_RECEIPT_UNOBSERVED}
        self.assertEqual(fixture_handshake_result(stock, stock, enabled), "missing-client-certificate-control-proven")
        for states in (
            (stock, stock, stock),
            (stock, enabled, enabled),
            (enabled, stock, enabled),
            (stock, stock, {"status": "compatible"}),
            (stock, stock, {"status": "upstream-untrusted-certificate-control-unproven"}),
        ):
            with self.subTest(states=states):
                self.assertEqual(fixture_handshake_result(*states), "unproven")

    def test_transport_control_reason_is_not_a_pap_result(self):
        receipt = "TACACS_LIVE_PEER_RECEIPT_UNOBSERVED"
        timeout = "TACACS_PAP_TRIAL_TIMED_OUT"
        missing = "TACACS_LIVE_MISSING_CERTIFICATE_REFUSAL_UNPROVEN"
        observed = {"status": "observed", "reason": "TACACS_LIVE_TLS_BOUND_HANDSHAKES_OBSERVED"}
        accepted = {"status": "accepted", "reason": "TACACS_PAP_TRIAL_ACCEPTED"}
        rejected = {"status": "rejected", "reason": "TACACS_PAP_TRIAL_REJECTED"}

        def withheld(reason):
            return {"status": "withheld", "reason": reason}

        self.assertEqual(manager_fixture_gate(observed, accepted, rejected), "compatible")
        self.assertEqual(manager_fixture_gate(withheld(receipt), withheld(receipt), withheld(receipt)),
                         "upstream-receipt-unobserved")
        self.assertEqual(manager_fixture_gate(withheld(missing), withheld(missing), withheld(missing)),
                         "upstream-missing-certificate-control-unproven")
        self.assertEqual(manager_fixture_gate(observed, withheld(receipt), withheld(receipt)),
                         "pap-connection-receipt-unobserved")
        self.assertEqual(manager_fixture_gate(observed, withheld(timeout), withheld(timeout)),
                         "manager-interop-unproven")
        self.assertEqual(manager_fixture_gate(observed, accepted, accepted), "manager-interop-unproven")

    def test_child_output_must_be_a_redacted_report_with_the_correct_exit(self):
        scope = "tacacs-provider-login-trial"
        report = {"scope": scope, "status": "rejected", "reason": "TACACS_PAP_TRIAL_REJECTED"}
        raw = json.dumps(report).encode()
        accepted = subprocess.CompletedProcess([], 1, stdout=raw)
        self.assertEqual(manager_cli_report(accepted, scope, MANAGER_PAP_OUTCOMES), report)
        for code, data in ((0, raw), (1, b"not a report"), (1, json.dumps({**report, "extra": "field"}).encode()),
                           (1, json.dumps(None).encode()), (1, b"x" * 1025)):
            with self.subTest(code=code, length=len(data)):
                with self.assertRaises(ValueError):
                    manager_cli_report(subprocess.CompletedProcess([], code, stdout=data), scope, MANAGER_PAP_OUTCOMES)

    def test_parent_revalidates_compatibility_claim_and_zero_grants(self):
        pin = "a" * 64
        report = {
            "status": "compatible", "manager_sha256": pin,
            "tls": "TACACS_LIVE_TLS_BOUND_HANDSHAKES_OBSERVED",
            "correct_password": "TACACS_PAP_TRIAL_ACCEPTED", "wrong_password": "TACACS_PAP_TRIAL_REJECTED",
            "upstream_control": {"pass": "pap-pass", "fail": "pap-fail"},
            "credential_counts": {"grants": 0, "auth_grants": 0, "api_tokens": 0},
        }
        verify_manager_evidence(report, pin)
        for changed in (
            {"wrong_password": "TACACS_PAP_TRIAL_ACCEPTED"},
            {"upstream_control": {"pass": "pap-pass"}},
            {"credential_counts": {"grants": 1, "auth_grants": 0, "api_tokens": 0}},
            {"credential_counts": {"grants": False, "auth_grants": 0, "api_tokens": 0}},
        ):
            with self.subTest(changed=changed):
                with self.assertRaises(ValueError):
                    verify_manager_evidence({**report, **changed}, pin)

    def test_pap_password_is_supplied_only_as_process_input(self):
        binary = Path("ovs-mgrd")
        database = Path("fixture") / "manager.db"
        args = ["--qualify-tacacs-login", "manifest.json"]
        password = b"test-fixture-password\n"
        with patch("native_qualification.subprocess.run", return_value=subprocess.CompletedProcess([], 0, stdout=b"{}")) as run:
            manager_invocation(binary, database, args, input_bytes=password)
        command, = run.call_args.args
        self.assertEqual(command, [binary, "--database", database, *args])
        self.assertEqual(run.call_args.kwargs["input"], password)
        self.assertIsNone(run.call_args.kwargs["stdin"])
        self.assertNotIn("env", run.call_args.kwargs)

    def test_grant_count_rejects_any_added_credentials(self):
        with tempfile.TemporaryDirectory() as tmp:
            db_path = Path(tmp) / "manager.db"
            db = sqlite3.connect(db_path)
            try:
                db.executescript("CREATE TABLE grants(id); CREATE TABLE auth_grants(id); CREATE TABLE api_tokens(id);")
                self.assertEqual(manager_grant_counts(db_path), {"grants": 0, "auth_grants": 0, "api_tokens": 0})
                db.execute("INSERT INTO auth_grants VALUES ('fixture')")
                db.commit()
                with self.assertRaises(ValueError):
                    manager_grant_counts(db_path)
            finally:
                db.close()

    @unittest.skipUnless(hasattr(os, "O_NOFOLLOW") and hasattr(os, "getuid"), "requires native no-follow file descriptors")
    def test_exact_file_refuses_file_and_parent_symlinks_and_hardlinks(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            root = base / "real"
            root.mkdir()
            material = root / "data"
            material.write_bytes(b"fixture-test")
            material.chmod(0o600)
            uid = os.getuid()
            self.assertEqual(exact_fixture_file(material, uid, 128), b"fixture-test")
            with self.assertRaises(ValueError):
                exact_fixture_file(material, uid, 4)
            file_link = root / "link"
            file_link.symlink_to(material)
            directory_link = base / "dir-link"
            directory_link.symlink_to(root, target_is_directory=True)
            for path in (file_link, directory_link / "data"):
                with self.subTest(path=path.name):
                    with self.assertRaises(OSError):
                        exact_fixture_file(path, uid, 128)
            hardlink = root / "hardlink"
            os.link(material, hardlink)
            with self.assertRaises(ValueError):
                exact_fixture_file(material, uid, 128)
