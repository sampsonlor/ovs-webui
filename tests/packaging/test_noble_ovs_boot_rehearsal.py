"""Portable checks for guest boot binding and rollback witness validation."""

from copy import deepcopy
from pathlib import Path
import shutil
import sys
import tempfile
import unittest
from unittest.mock import patch

import noble_ovs_boot_rehearsal as rehearsal


class NobleBootRehearsalTests(unittest.TestCase):
    def setUp(self):
        self.before = {"architecture": "amd64", "machine_id": "a" * 32,
                       "boot_id": "1f8c41a5-c772-483b-8542-850b20df8ffb",
                       "overlay_sha256": "c" * 64, "input_manifest_sha256": "d" * 64}
        self.after = {**self.before, "boot_id": "7c0b67ca-1720-4b37-9f1a-85c6cc3bd59e"}
        self.executables = {"prior": {"ovsdb-server": "0" * 64, "ovs-vswitchd": "1" * 64},
                            "candidate": {"ovsdb-server": "2" * 64, "ovs-vswitchd": "3" * 64}}
        prior = self.phase(self.before["boot_id"], "prior", 10)
        candidate = self.phase(self.before["boot_id"], "candidate", 20)
        # The kernel may reuse both daemon PIDs and start ticks after reboot.
        restored = self.phase(self.after["boot_id"], "prior", 10)
        self.first = {"intent_sha256": "4" * 64, "sealed_database_sha256": "5" * 64,
                      "candidate_database_sha256": "6" * 64, "phases": {"prior": prior, "candidate": candidate}}
        self.second = {"intent_sha256": "4" * 64, "restored_database_sha256": "5" * 64, "phase": restored}

    def phase(self, boot, slot, first_pid):
        return {"boot_id": boot, "schema": rehearsal.APPROVED_SCHEMAS[slot][0],
                "rows_sha256": ("7" if slot == "prior" else "8") * 64, "base_rows_sha256": "9" * 64,
                "flow_table_id_sha256": "a" * 64, "forwarding": {"before": 0, "after": 1},
                "processes": {name: {"pid": first_pid + offset, "start_ticks": 42, "sha256": digest}
                              for offset, (name, digest) in enumerate(self.executables[slot].items())}}

    def test_requires_distinct_boots_on_the_same_staged_machine(self):
        report = rehearsal.verify_evidence(self.before, self.after, self.first, self.second, self.executables)
        self.assertTrue(report["guest_reboot_observed"])
        self.assertNotIn("machine_id", report)
        for field, value in (("boot_id", self.before["boot_id"]), ("machine_id", "f" * 32),
                             ("overlay_sha256", "f" * 64), ("input_manifest_sha256", "f" * 64)):
            with self.subTest(field=field), self.assertRaisesRegex(RuntimeError, "same staged guest and a different boot"):
                rehearsal.verify_evidence(self.before, {**self.after, field: value}, self.first, self.second, self.executables)

    def test_rejects_changed_forwarding_daemon_rows_seal_and_intent(self):
        for field, value in (("intent_sha256", "0" * 64), ("restored_database_sha256", "2" * 64),
                             ("boot_id", self.before["boot_id"]), ("rows_sha256", "f" * 64),
                             ("forwarding", {"before": 0, "after": 0})):
            witness = deepcopy(self.second)
            container = witness if field in {"intent_sha256", "restored_database_sha256"} else witness["phase"]
            container[field] = value
            with self.subTest(field=field), self.assertRaises(RuntimeError):
                rehearsal.verify_evidence(self.before, self.after, self.first, witness, self.executables)
        witness = deepcopy(self.second)
        witness["phase"]["processes"]["ovs-vswitchd"]["sha256"] = self.executables["candidate"]["ovs-vswitchd"]
        with self.assertRaisesRegex(RuntimeError, "daemon executable"):
            rehearsal.verify_evidence(self.before, self.after, self.first, witness, self.executables)

    def test_interrupted_or_tampered_marker_cannot_authorize_restored_pair(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder).resolve()
            handoff = {"witness": "test"}
            def link_on_windows(source, target):
                shutil.copyfile(source, target)
                source.chmod(0o600)

            publish_link = link_on_windows if sys.platform == "win32" else rehearsal.os.link
            with (patch.object(rehearsal, "fsync_path") as sync,
                  patch.object(rehearsal.os, "link", side_effect=publish_link) as publish):
                digest = rehearsal.durable_intent(root, self.before, handoff)
                publish.assert_called_once_with(root / ".rollback-pending", root / rehearsal.INTENT)
                self.assertEqual([call.args[0].name for call in sync.call_args_list],
                                 ["original.db", "converted.db", "seal", root.name])
            self.assertEqual(rehearsal.read_intent(root, digest, self.after), handoff)
            with self.assertRaisesRegex(RuntimeError, "same staged guest"):
                rehearsal.read_intent(root, digest, self.before)
            with self.assertRaisesRegex(RuntimeError, "intent digest"):
                rehearsal.read_intent(root, "f" * 64, self.after)
            marker = root / rehearsal.INTENT
            marker.chmod(0o600)
            marker.write_bytes(b"cut off")
            with (patch.object(rehearsal, "ROOT", root.parent), patch.object(rehearsal, "in_guest"),
                  patch.object(rehearsal, "read_intent", side_effect=RuntimeError("intent unavailable")),
                  patch.object(rehearsal, "stage_runtime") as stage, patch.object(rehearsal, "restore_handoff") as restore):
                with self.assertRaisesRegex(RuntimeError, "intent unavailable"):
                    rehearsal.run_guest("restore", "e" * 32, self.after, digest)
                stage.assert_not_called()
                restore.assert_not_called()
            with self.assertRaisesRegex(RuntimeError, "intent digest"):
                rehearsal.read_intent(root, digest, self.after)

    def test_readonly_bootstrap_compiles_and_never_carries_raw_packages(self):
        with patch.object(rehearsal.qemu, "guest") as guest:
            guest.return_value.stdout = b'{"verified":1}'
            test_layout = {"manifest": ("artifacts/signed/manifest.json", 10)}
            rows = [["manifest", 1, "a" * 64]]
            rehearsal.load_guest_inputs(Path("work"), 8800, "/usr/bin/python3", "a" * 32, self.before, test_layout, rows)
            args = guest.call_args.args[2]
            self.assertEqual(args[0:4], ["/usr/bin/python3", "-I", "-B", "-c"])
            compile(args[4], "guest_fixture_loader", "exec")
            self.assertIn("extract_validated(source, capacity, root, layout, rows)", args[4])
            self.assertEqual(guest.call_args.kwargs, {"action": "readonly-inputs", "timeout": 120})

    def test_signed_arm_firmware_is_copied_to_both_qemu_flash_paths(self):
        with tempfile.TemporaryDirectory() as folder:
            work = Path(folder)
            evidence = {}
            for role, name in rehearsal.noble.FIRMWARE_FILES.items():
                source = work / name
                source.write_bytes(role.encode("ascii"))
                evidence[role] = {"sha256": rehearsal.noble.digest(source)}
            package = rehearsal.noble.FIRMWARE_PACKAGE
            with (patch.object(rehearsal.noble, "download_archive_packages", return_value={package: {}}),
                  patch.object(rehearsal.noble, "stage_firmware", return_value=([], evidence))):
                rehearsal.stage_arm_firmware(work)
            for role in rehearsal.noble.FIRMWARE_FILES:
                self.assertEqual((work / f"firmware-{role}.fd").read_bytes(), role.encode("ascii"))


if __name__ == "__main__":
    unittest.main()
