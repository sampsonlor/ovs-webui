import hashlib
import json
import unittest
from pathlib import Path

import guide_restore as restore


GUIDE = (Path(__file__).resolve().parents[2] / "docs/implementation/MANAGEMENT_BACKUP_v0.1.md").read_bytes()
PACKAGE = {"version": "0.1.1", "commit": "0" * 40, "sha256": "1" * 64}
VALUES = {
    "$stage_id": "00000000-0000-4000-8000-000000000003",
    "$restore_id": "00000000-0000-4000-8000-000000000004",
    "$manager_sha256": "5" * 64,
    "$web_sha256": "6" * 64,
    "$review_sha256": "7" * 64,
    "$ovs_review_sha256": "8" * 64,
    "$stage_root": "/private/sealed",
    "$destination_root": "/private/prepared",
    "$manager_auth_key": "/private/manager/auth.key",
    "$web_session_key": "/private/web/session.key",
    "$ovsdb_socket": "/private/native/db.sock",
    "$ovsdb_file": "/private/native/conf.db",
    "$public_origin": "https://127.0.0.1:18443",
    "$review_reason": "synthetic restoration review",
}


class GuideRestoreTest(unittest.TestCase):
    def test_retained_restore_uses_documented_argv_and_exact_recovered_prefix(self):
        replay = restore.Replay(GUIDE)
        calls = []

        def runner(*argv, timeout):
            calls.append(argv)
            step = restore.ORDER[len(calls) - 1]
            status = restore.COMMANDS[step][1]
            if step in {"prepare", "verify-source"}:
                return {"state": status, "stage_id": VALUES["$stage_id"]}
            return {"status": status, "id": VALUES["$restore_id"], "review_sha256": VALUES["$review_sha256"]}

        for step in restore.PRE_REBOOT:
            replay.run(step, VALUES, runner)
        replay = restore.Replay(GUIDE, replay.completed)
        for step in restore.ORDER[len(restore.PRE_REBOOT):]:
            replay.run(step, VALUES, runner)
        checksum = hashlib.sha256(GUIDE).hexdigest()
        report = replay.finish(PACKAGE)
        self.assertEqual(restore.accept_restoration(checksum, PACKAGE, report), report)
        self.assertEqual(calls[2], ("--offline-restore-custody", "hold", "--restore-custody-id", VALUES["$restore_id"]))
        self.assertEqual(calls[3], ("--offline-restore-custody", "verify", "--restore-custody-id", VALUES["$restore_id"]))
        self.assertEqual(calls[5], calls[7])
        self.assertEqual(calls[6][:4], ("--offline-restore-install", "install", "--restore-custody-id", VALUES["$restore_id"]))
        self.assertEqual(calls[-1][-4:], ("--ovsdb-socket", VALUES["$ovsdb_socket"], "--ovsdb-file", VALUES["$ovsdb_file"]))
        self.assertNotIn("/private/", json.dumps(report))
        self.assertNotIn(VALUES["$restore_id"], json.dumps(report))

    def test_rejects_guide_changes_and_never_executes_install_before_reading_pending(self):
        changed = GUIDE.replace(b"--offline-restore-install install", b"--offline-restore-install advance")
        self.assertNotEqual(changed, GUIDE)
        with self.assertRaisesRegex(RuntimeError, "expected one reviewed guide fence"):
            restore.Replay(changed)
        replay = restore.Replay(GUIDE, restore.PRE_REBOOT)
        with self.assertRaisesRegex(RuntimeError, "out of order"):
            replay.run("install", VALUES, self.fail)
        with self.assertRaisesRegex(RuntimeError, "exact reviewed prefix"):
            restore.Replay(GUIDE, restore.PRE_REBOOT[:-1])
        with self.assertRaisesRegex(RuntimeError, "did not complete"):
            replay.finish(PACKAGE)

    def test_wrong_journal_id_digest_or_stage_inputs_cannot_unlock_next_action(self):
        replay = restore.Replay(GUIDE, restore.PRE_REBOOT)
        for rejected, failure in (
            ({"id": VALUES["$stage_id"], "review_sha256": VALUES["$review_sha256"]}, "custody operation differs"),
            ({"id": VALUES["$restore_id"], "review_sha256": "9" * 64}, "review digest differs"),
        ):
            with self.assertRaisesRegex(RuntimeError, failure):
                replay.run("verify-pending", VALUES, lambda *_args, **_kwargs: {"status": "installing", **rejected})
            self.assertEqual(tuple(replay.completed), restore.PRE_REBOOT)
        with self.assertRaisesRegex(RuntimeError, "absolute reviewed path"):
            restore.Replay(GUIDE).run("prepare", {**VALUES, "$stage_root": "/private/../outside"}, self.fail)
