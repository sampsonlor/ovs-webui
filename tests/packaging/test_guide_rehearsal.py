import hashlib
import json
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import guide_rehearsal as rehearsal
import qemu_lifecycle as launcher


DOCS = Path("docs/implementation")
PACKAGE = {"version": "0.1.0-ci.4", "sha256": "1" * 64, "commit": "2" * 40}
OPERATOR = (DOCS / "PHASE1_OPERATOR_GUIDE_v0.1.md").read_bytes()
BACKUP = (DOCS / "MANAGEMENT_BACKUP_v0.1.md").read_bytes()
STATE = "/var/lib/ovs-webui-package-ci/" + "3" * 32
ARCHIVE = STATE + "/restore-backup"
SEALED = STATE + "/restore-sealed"
PAIR = {"id": "00000000-0000-4000-8000-000000000004", "metadata": "private-pair-metadata"}
STAGE = {"id": "00000000-0000-4000-8000-000000000005", "state": "sealed", "backup_pair": PAIR}


class GuideRehearsalTest(unittest.TestCase):
    def test_canonical_initialization_passes_secret_only_as_bootstrap_stdin(self):
        calls, milestones = [], []

        def run(*args, **kwargs):
            calls.append((args, kwargs))
            return SimpleNamespace(returncode=0, stdout="private-output")

        report = rehearsal.initialize_from_guide(OPERATOR, PACKAGE, b"fixture-only-password\n", run, milestones.append)
        self.assertEqual([args for args, _ in calls], [
            (rehearsal.MGRD, "--init-database"),
            (rehearsal.MGRD, "--init-auth-key"),
            ("runuser", "-u", rehearsal.ACCOUNT, "--", rehearsal.WEBD, "--init-database"),
            ("runuser", "-u", rehearsal.ACCOUNT, "--", rehearsal.WEBD, "--init-session-key"),
            (rehearsal.MGRD, "--bootstrap-admin", "admin"),
        ])
        self.assertTrue(all("input_data" not in kwargs for _, kwargs in calls[:-1]))
        self.assertEqual(calls[-1][1]["input_data"], b"fixture-only-password\n")
        self.assertEqual(milestones, [
            "prior-app-manager-data-initialized", "prior-app-web-data-initialized", "prior-app-admin-initialized",
        ])
        self.assertEqual(report["phase"], "prior-package-manual-initialization")
        self.assertEqual(report["package"], PACKAGE)
        self.assertEqual(report["guide_sha256"], hashlib.sha256(OPERATOR).hexdigest())
        self.assertEqual(len(report["steps"]), 5)
        self.assertNotIn("fixture-only-password", json.dumps(report))
        self.assertNotIn("private-output", json.dumps(report))

    def test_rejects_any_unknown_bootstrap_line_before_running_anything(self):
        calls = []
        changed = OPERATOR.replace(b" --init-auth-key", b" --init-auth-key; unexpected")
        self.assertNotEqual(changed, OPERATOR)
        with self.assertRaisesRegex(RuntimeError, "guide fence changed"):
            rehearsal.initialize_from_guide(changed, PACKAGE, b"password", calls.append, calls.append)
        self.assertEqual(calls, [])

    def test_rehearsal_stops_at_first_failed_initialization_step(self):
        calls, milestones = [], []

        def run(*args, **_kwargs):
            calls.append(args)
            return SimpleNamespace(returncode=1 if len(calls) == 2 else 0)

        report = rehearsal.initialize_from_guide(OPERATOR, PACKAGE, b"password", run, milestones.append)
        self.assertEqual([item["result"] for item in report["steps"]], [0, 1])
        self.assertEqual(len(calls), 2)
        self.assertEqual(milestones, [])

    def test_recovers_only_to_a_verified_sealed_stage_for_the_same_pair(self):
        calls = []
        results = iter(({"status": "isolated", "pending_install": False},
                        PAIR, {"pair": PAIR, "keys": ["private-key-metadata"]}, STAGE, STAGE))

        def run(*args):
            calls.append(args)
            return next(results)

        stage, report = rehearsal.execute_preparation(BACKUP, PACKAGE, STATE, ARCHIVE, SEALED, 901, 902, run)
        self.assertEqual(calls, [
            ("--check-offline-restore-isolation",),
            ("--create-offline-backup-pair", "--backup-pair-root", ARCHIVE, "--webd-uid", 901, "--webd-gid", 902),
            ("--verify-offline-backup-pair", PAIR["id"], "--backup-pair-root", ARCHIVE),
            ("--stage-offline-restore-pair", PAIR["id"], "--backup-pair-root", ARCHIVE, "--restore-stage-root", SEALED),
            ("--verify-offline-restore-stage", STAGE["id"], "--restore-stage-root", SEALED),
        ])
        self.assertIs(stage, STAGE)
        self.assertEqual(report["phase"], "candidate-package-sealed-restore-preparation")
        self.assertEqual([item["result"] for item in report["steps"]], ["verified"] * 5)
        for value in (STATE, PAIR["id"], STAGE["id"], "private-pair-metadata", "private-key-metadata"):
            self.assertNotIn(value, json.dumps(report))

    def test_pending_install_and_mismatched_backup_stop_without_staging(self):
        for results, failed_flag in (
            ([{"status": "isolated", "pending_install": True}], "--check-offline-restore-isolation"),
            ([{"status": "isolated", "pending_install": False}, PAIR, {"pair": {}}], "--verify-offline-backup-pair"),
        ):
            replies = iter(results)
            with self.subTest(failed_flag=failed_flag), self.assertRaisesRegex(RuntimeError, failed_flag):
                rehearsal.execute_preparation(
                    BACKUP, PACKAGE, STATE, ARCHIVE, SEALED, 901, 902, lambda *_args: next(replies),
                )

    def test_changed_guide_and_outside_staging_root_never_start_a_command(self):
        calls = []
        for doc, sealed, failure in (
            (BACKUP.replace(b'"$stage_root"', b'"/outside"'), SEALED, "guide fence changed"),
            (BACKUP, "/outside", "exact private guest"),
        ):
            with self.subTest(failure=failure), self.assertRaisesRegex(RuntimeError, failure):
                rehearsal.execute_preparation(doc, PACKAGE, STATE, ARCHIVE, sealed, 901, 902, calls.append)
        self.assertEqual(calls, [])

    def test_host_transfers_only_the_opted_in_guides_and_pins_guest_bootstrap(self):
        args = SimpleNamespace(
            operator_guide_rehearsal=True, distribution="ubuntu", release="24.04", arch="amd64", format="deb",
            virtio_serial_ssh=False, readonly_inputs=False, verify_restore_isolation=True, verify_restore_install=True,
            verify_post_upgrade_recovery=False, guest_python="python3", prior_sha256="3" * 64, candidate_sha256="4" * 64,
        )
        digests = launcher.reviewed_guide_digests(args)
        self.assertEqual(digests, {
            rehearsal.OPERATOR_GUIDE: hashlib.sha256(OPERATOR).hexdigest(),
            rehearsal.BACKUP_GUIDE: hashlib.sha256(BACKUP).hexdigest(),
        })
        proof = {"machine_id": "disposable-machine", "boot_id": "disposable-boot"}
        complete = SimpleNamespace(stdout=b'{"boot_id_before":"disposable-boot"}', returncode=0)
        with patch.object(launcher, "guest", return_value=complete) as guest, patch.object(launcher, "upload") as upload:
            launcher.exercise(Path("work"), 15500, args, "5" * 32, proof, guide_digests=digests)
        docs = {call.args[3].name: call.args[-1] for call in upload.call_args_list if call.args[3].suffix == ".md"}
        self.assertEqual(docs, digests)
        exercise = next(call.args[2] for call in guest.call_args_list if call.kwargs.get("action") == "exercise")
        self.assertEqual(exercise[-2:], ["--operator-guide-sha256", digests[rehearsal.OPERATOR_GUIDE]])
        args.arch = "arm64"
        with self.assertRaisesRegex(RuntimeError, "Noble amd64 DEB"):
            launcher.reviewed_guide_digests(args)

    def test_host_rejects_wrong_package_or_extra_guest_evidence(self):
        runner = lambda *_args, **_options: SimpleNamespace(returncode=0)
        report = rehearsal.initialize_from_guide(OPERATOR, PACKAGE, b"password", runner, lambda _phase: None)
        sha256 = report["guide_sha256"]
        phase = rehearsal.INITIALIZATION_PHASE
        self.assertEqual(rehearsal.accept_evidence(phase, sha256, PACKAGE, report), report)
        for changed in (
            {**report, "phase": rehearsal.PREPARATION_PHASE},
            {**report, "package": {**PACKAGE, "sha256": "a" * 64}},
            {**report, "steps": report["steps"][:-1]},
            {**report, "extra": "private output"},
        ):
            with self.assertRaisesRegex(RuntimeError, "incomplete or noncanonical"):
                rehearsal.accept_evidence(phase, sha256, PACKAGE, changed)
