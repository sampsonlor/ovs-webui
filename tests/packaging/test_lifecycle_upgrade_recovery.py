import json
from pathlib import Path
import signal
import stat
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, call, patch

import lifecycle_vm as lifecycle


NONCE = "a" * 32
CANDIDATE = {"path": Path("candidate.deb"), "sha256": "b" * 64, "package_version": "0.1.1-1"}
INSTALLED = "install ok installed\t0.1.1-1\tamd64"
CONFIGURATION = {"/etc/ovs-webui/runtime.env": [0, 0, 0o600, "c" * 64]}
STOPPED_DATA = {"/var/lib/ovs-webui/manager/manager.db": [0, 0, 0o600, "d" * 64],
                "/var/lib/ovs-webui/web/web.db": [801, 801, 0o600, "e" * 64]}


class UpgradeRecoveryTests(unittest.TestCase):
    def test_one_worker_attempt_completes_package_step_before_termination(self):
        planned = {"boot_id": "fixture", "filename": "candidate.deb", "sha256": CANDIDATE["sha256"]}
        operations = Mock()
        root = Path("/var/lib/ovs-webui-package-ci")
        intent = root / NONCE / "upgrade-worker-intent.json"
        entry = SimpleNamespace(st_mode=stat.S_IFDIR | 0o700, st_uid=0, st_gid=0, st_size=150)
        with patch.object(lifecycle, "ROOT", root), patch.object(lifecycle, "approved_package", return_value=CANDIDATE["path"]), \
                patch.object(lifecycle, "inspect_package", return_value=CANDIDATE), patch.object(Path, "lstat", return_value=entry), \
                patch.object(Path, "resolve", return_value=root / NONCE), patch.object(lifecycle, "private_file", return_value=True), \
                patch.object(Path, "read_bytes", return_value=json.dumps(planned).encode()), \
                patch.object(lifecycle, "upgrade_intent", return_value=planned), \
                patch.object(lifecycle, "require_inactive_units", operations.inactive), \
                patch.object(lifecycle, "write_json", operations.record), patch.object(lifecycle, "package_change", operations.upgrade), \
                patch.object(signal, "SIGKILL", 9, create=True), \
                patch.object(lifecycle.os, "getpid", return_value=987), patch.object(lifecycle.os, "kill", operations.terminate):
            lifecycle.upgrade_worker(NONCE, "amd64", CANDIDATE["path"], CANDIDATE["sha256"])
            self.assertEqual(operations.mock_calls, [call.inactive(), call.record(intent.with_name("upgrade-worker-attempt.json"), planned),
                                                    call.upgrade("deb", "upgrade", CANDIDATE), call.terminate(987, signal.SIGKILL)])
            operations.reset_mock()
            operations.record.side_effect = FileExistsError
            with self.assertRaises(FileExistsError):
                lifecycle.upgrade_worker(NONCE, "amd64", CANDIDATE["path"], CANDIDATE["sha256"])
            operations.upgrade.assert_not_called()
            operations.terminate.assert_not_called()
            operations.record.side_effect = None
            operations.upgrade.side_effect = RuntimeError("native upgrade failed")
            with self.assertRaisesRegex(RuntimeError, "native upgrade failed"):
                lifecycle.upgrade_worker(NONCE, "amd64", CANDIDATE["path"], CANDIDATE["sha256"])
            operations.terminate.assert_not_called()

    def test_reconciliation_reads_exact_installed_release_and_sealed_pair_without_retry(self):
        archive = Path("sealed")
        installed = Mock()
        identities = Mock(side_effect=[[0, 0, 0o600, evidence[3]] for evidence in STOPPED_DATA.values()])
        schema = Mock(return_value=2)
        with patch.object(lifecycle, "require_inactive_units"), patch.object(lifecycle, "output", return_value=INSTALLED) as query, \
                patch.object(lifecycle, "installed_package", installed), patch.object(lifecycle, "configuration_files", return_value=CONFIGURATION), \
                patch.object(lifecycle, "data_files", return_value=STOPPED_DATA), patch.object(lifecycle.os.path, "lexists", return_value=False), \
                patch.object(lifecycle, "file_identity", identities), patch.object(lifecycle, "checked_fixture_schema", schema), \
                patch.object(lifecycle, "package_change") as transaction:
            lifecycle.reconcile_upgrade(CANDIDATE, "amd64", CONFIGURATION, STOPPED_DATA, archive)
        query.assert_called_once_with("dpkg-query", "-W", r"-f=${Status}\t${Version}\t${Architecture}\n", lifecycle.NAME)
        installed.assert_called_once_with(CANDIDATE)
        self.assertEqual([args.args[0] for args in identities.call_args_list], [archive / "manager.db", archive / "web.db"])
        self.assertEqual(schema.call_count, 4)
        transaction.assert_not_called()

    def test_incomplete_native_commit_and_mutable_state_are_rejected(self):
        archive = Path("sealed")
        for changed, problem in (({"output": "install ok unpacked\t0.1.1-1\tamd64"}, "not fully installed"),
                                 ({"output": "install ok installed\t0.1.0-1\tamd64"}, "not fully installed"),
                                 ({"output": "install ok installed\t0.1.1-1\tarm64"}, "not fully installed"),
                                 ({"configuration_files": {}}, "management configuration differs"),
                                 ({"data_files": {}}, "stopped database pair differs"),
                                 ({"file_identity": [0, 0, 0o600, "different"]}, "sealed database pair differs")):
            methods = {"output": INSTALLED, "configuration_files": CONFIGURATION, "data_files": STOPPED_DATA,
                       "file_identity": [0, 0, 0o600, "d" * 64], "checked_fixture_schema": 2} | changed
            with self.subTest(changed=changed), patch.object(lifecycle.os.path, "lexists", return_value=False), \
                    patch.object(lifecycle, "require_inactive_units"), patch.object(lifecycle, "installed_package"), \
                    patch.multiple(lifecycle, **{key: Mock(return_value=value) for key, value in methods.items()}), \
                    self.assertRaisesRegex(RuntimeError, problem):
                lifecycle.reconcile_upgrade(CANDIDATE, "amd64", CONFIGURATION, STOPPED_DATA, archive)
        with patch.object(lifecycle.os.path, "lexists", return_value=True), patch.object(lifecycle, "require_inactive_units"), \
                patch.object(lifecycle, "output", return_value=INSTALLED), patch.object(lifecycle, "installed_package"), \
                patch.object(lifecycle, "configuration_files", return_value=CONFIGURATION), \
                self.assertRaisesRegex(RuntimeError, "stopped database pair differs"):
            lifecycle.reconcile_upgrade(CANDIDATE, "amd64", CONFIGURATION, STOPPED_DATA, archive)


if __name__ == "__main__":
    unittest.main()
