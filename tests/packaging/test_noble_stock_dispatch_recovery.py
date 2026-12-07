import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

import noble_stock_dispatch_recovery as recovery
import noble_stock_transition as forward
import noble_stock_transition_planner as planner
from test_noble_stock_reverse import identity


def status(arch, version):
    packages = {name: (arch, version) for name in forward.apt.OVS}
    packages.update({name: (row["architecture"], row["version"]) for name, row in forward.apt.extra_rows(arch).items()})
    return "".join(f"Package: {name}\nStatus: install ok installed\nArchitecture: {native}\nVersion: {release}\n\n"
                   for name, (native, release) in packages.items()).encode("ascii")


class JournalPathTests(unittest.TestCase):
    def test_journal_read_requires_a_root_owned_regular_file(self):
        leaf = Path("/private/admission.json")
        leaf_mode = stat.S_IFREG | 0o400

        def metadata(path):
            mode = leaf_mode if path == leaf else stat.S_IFDIR | 0o700
            return SimpleNamespace(st_mode=mode, st_uid=0)

        with patch.object(Path, "lstat", metadata), patch.object(recovery.apt, "read_bounded", return_value=b"plan") as read:
            self.assertEqual(recovery.read(leaf), b"plan")
            read.assert_called_once_with(leaf, recovery.apt.MAX_OUTPUT)
            read.reset_mock()
            leaf_mode = stat.S_IFLNK | 0o777
            with self.assertRaisesRegex(ValueError, "unsafe installed fixture path"):
                recovery.read(leaf)
            read.assert_not_called()


class DispatchRecoveryTests(unittest.TestCase):
    def setUp(self):
        self.addCleanup(patch.stopall)
        patch.object(recovery.media, "private_directory").start()
        patch.object(recovery.apt, "trusted_path").start()
        if os.name == "nt":
            patch.object(recovery.boot, "fsync_path").start()  # Windows cannot fsync a directory.

    def prepare(self, path, arch):
        context = identity(arch)
        before = status(arch, planner.PRIOR[arch][1])
        pin = {"dpkg_status_sha256": forward.apt.digest(before), "actions_sha256": "8" * 64}
        baseline = {"prior_witness_sha256": "7" * 64, "prior_database_sha256": "6" * 64}
        approved = recovery.prepare(path, context, pin, baseline, "9" * 64, before)
        return context, before, pin, baseline, approved

    def test_no_attempt_and_partial_attempt_remain_distinct_without_native_callback(self):
        for arch in planner.PRIOR:
            with self.subTest(arch=arch), tempfile.TemporaryDirectory() as scope:
                path = Path(scope) / "private"
                context, before, pin, _, receipt = self.prepare(path, arch)
                candidate = status(arch, forward.apt.TARGET)
                check = Mock()
                self.assertEqual(recovery.observe(path, receipt, context, before, check)["status"], "prepared-only")
                self.assertEqual(recovery.observe(path, receipt, context, candidate, check)["status"], "evidence-conflict")
                attempt = recovery.claim(path, receipt, pin["actions_sha256"])
                for state in (before, candidate, candidate.replace(b"ok installed", b"ok unpacked", 1)):
                    observed = recovery.observe(path, receipt, context, state, check)
                    self.assertEqual((observed["status"], observed["dispatch_state"], observed["dispatch_sha256"]),
                                     ("outcome-unknown", "unknown", attempt))
                with self.assertRaises(FileExistsError):
                    recovery.claim(path, receipt, pin["actions_sha256"])
                check.assert_not_called()

    def test_process_loses_reply_after_sync_and_reconciliation_checks_actual_dpkg_delta(self):
        for arch in planner.PRIOR:
            with self.subTest(architecture=arch), tempfile.TemporaryDirectory() as scope:
                path = Path(scope) / "private"
                context, _, pin, _, receipt = self.prepare(path, arch)
                installed = status(arch, forward.apt.TARGET)
                candidate = {"transaction": {
                    "before_status_sha256": pin["dpkg_status_sha256"],
                    "after_status_sha256": forward.apt.digest(installed), "actions_sha256": pin["actions_sha256"],
                }}
                child = """
import json, os, sys
from pathlib import Path
import noble_stock_dispatch_recovery as journal
if os.name == "nt":
    journal.boot.fsync_path = lambda _: None
path, receipt, plan, snapshot = sys.argv[1:]
file = Path(path)
intent = journal.claim(file, receipt, plan)
journal.completion(file, receipt, intent, json.loads(snapshot))
os._exit(journal.LOST_REPLY)
"""
                run = subprocess.run([sys.executable, "-B", "-c", child, str(path), receipt,
                                      pin["actions_sha256"], recovery.json_bytes(candidate).decode("ascii")],
                                     cwd=Path(__file__).resolve().parent, capture_output=True, timeout=15, check=False)
                self.assertEqual((run.returncode, run.stdout, run.stderr), (recovery.LOST_REPLY, b"", b""))
                verify = Mock()
                expected = recovery.observe(path, receipt, context, installed, verify)
                self.assertEqual(expected["candidate"], candidate)
                verify.assert_called_once()
                rebooted = {**context, "boot_id": "9230f631-19ed-49fe-acf8-46ffefa7dfb1"}
                self.assertEqual(recovery.observe(path, receipt, rebooted, installed, Mock()),
                                 {**expected, "boot_id": rebooted["boot_id"]})
                with self.assertRaisesRegex(ValueError, "actual candidate package state"):
                    recovery.observe(path, receipt, context, installed.replace(b"ok installed", b"ok unpacked", 1), Mock())
                with self.assertRaisesRegex(ValueError, "not bound"):
                    recovery.observe(path, receipt, {**context, "overlay_sha256": "b"*64}, installed, Mock())
                with self.assertRaisesRegex(ValueError, "not bound"):
                    recovery.admission(path, receipt, rebooted, dispatch=True)

    def test_existing_claim_refuses_duplicate_and_token_cannot_be_omitted(self):
        with tempfile.TemporaryDirectory() as scope:
            root = Path(scope)
            path = root / "dispatch-recovery"
            context, _, pin, baseline, receipt = self.prepare(path, "amd64")
            recovery.claim(path, receipt, pin["actions_sha256"])
            with (patch.object(forward, "guard"), patch.object(forward, "STATE", root),
                  patch.object(forward, "dispatch") as dispatch, patch.object(forward.os, "_exit", side_effect=sys.exit)):
                args = {"plan": pin, "baseline": baseline}
                with self.assertRaisesRegex(ValueError, "requires its exact token"):
                    forward.guest_phase("upgrade", "unused", context, args.copy())
                with self.assertRaises(SystemExit) as interrupted:
                    forward.guest_phase("upgrade", "unused", context, {**args, "admission_sha256": receipt})
                self.assertEqual(interrupted.exception.code, recovery.DUPLICATE)
                dispatch.assert_not_called()


if __name__ == "__main__":
    unittest.main()
