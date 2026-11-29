"""Test the sealed Noble input block with ordinary files and synthetic input data."""

import hashlib
import io
import json
from pathlib import Path
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import qemu_lifecycle as runner
import qemu_readonly_inputs as media


def sha(blob):
    return hashlib.sha256(blob).hexdigest()


class ReadonlyInputsTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.work = Path(folder.name).resolve()
        self.out = self.work / "guest"
        self.out.mkdir()
        self.repo = self.work / "source"
        self.data = {}
        for entry in media.SCRIPTS:
            path = self.repo / entry
            path.parent.mkdir(parents=True, exist_ok=True)
            self.data[path.name] = path.name.encode() * 17
            path.write_bytes(self.data[path.name])
        fixture_names = [*map(lambda name: name + ".deb", media.DEBS), media.MANIFEST, "prior", "candidate"]
        for name in fixture_names:
            self.data[name] = (name + "\n").encode() * (2400 if name == "prior" else 19)
            (self.work / name).write_bytes(self.data[name])
        for relative, _ in media.layout("deb").values():
            (self.out / relative).parent.mkdir(parents=True, exist_ok=True)
        self.packages = {name: {"sha256": sha(self.data[name + ".deb"])} for name in media.DEBS}

    def build(self, kind="deb"):
        rows = media.build(self.work, self.repo, kind, sha(self.data["prior"]), sha(self.data["candidate"]),
                           sha(self.data[media.MANIFEST]), self.packages)
        return rows, (self.work / media.MEDIA_FILE).read_bytes()

    def unpack(self, order, raw, kind="deb", capacity=None):
        # The real root-only directory checks operate on the VM's Linux files.
        # The portable fixture still exercises real exclusive links and bytes.
        with patch.object(media, "private_directory"):
            media.extract(io.BytesIO(raw), len(raw) if capacity is None else capacity, self.out, kind, order)

    def test_verified_payloads_are_staged_once_to_exact_paths(self):
        for kind in ("deb", "tar"):
            with self.subTest(kind=kind):
                rows, raw = self.build(kind)
                self.assertEqual(len(raw) % media.SECTOR, 0)
                self.assertEqual(len(rows), 13)
                self.unpack(rows, raw, kind)
                for key, (path, _) in media.layout(kind).items():
                    self.assertEqual((self.out / path).read_bytes(), self.data[key])
                with self.assertRaisesRegex(ValueError, "media-output-exists"):
                    self.unpack(rows, raw, kind)
                for path, _ in media.layout(kind).values():
                    (self.out / path).unlink()
                (self.work / media.MEDIA_FILE).unlink()
        self.assertIn(f"if=none,id=pkginputs,file={media.MEDIA_FILE},format=raw,readonly=on", media.qemu_args())

    def test_other_bytes_lists_or_capacity_cannot_publish_any_file(self):
        rows, raw = self.build()
        first = media.SECTOR
        cases = (
            (rows, b"Z" + raw[1:], len(raw)),
            (rows, raw[:first] + bytes([raw[first] ^ 0x80]) + raw[first + 1:], len(raw)),
            (rows, raw[:-1] + b"Z", len(raw)),
            (rows, raw + b"Z", len(raw) + 1),
            (rows, raw, len(raw) - media.SECTOR),
            (rows[:-1], raw, len(raw)),
            ([["../outside", *rows[0][1:]], *rows[1:]], raw, len(raw)),
            ([rows[0], *rows[0:-1]], raw, len(raw)),
            ([[rows[0][0], True, rows[0][2]], *rows[1:]], raw, len(raw)),
        )
        for spec, blob, capacity in cases:
            with self.subTest(bytes=len(blob), rows=len(spec), capacity=capacity), self.assertRaises(ValueError):
                self.unpack(spec, blob, capacity=capacity)
            self.assertFalse(any(path.is_file() for path in self.out.rglob("*")))
            self.assertFalse((self.work / "outside").exists())

    def test_host_rejects_wrong_reviewed_source_digest_before_qemu(self):
        (self.work / "openvswitch-common.deb").write_bytes(b"different")
        with self.assertRaisesRegex(ValueError, "media-source-digest"):
            self.build()

    def test_scoped_entry_point_requires_explicit_verified_copy_before_existing_checks(self):
        rows, _ = self.build()
        args = SimpleNamespace(guest_python="python3", distribution="ubuntu", arch="arm64", format="deb",
                               prior_sha256=sha(self.data["prior"]), candidate_sha256=sha(self.data["candidate"]),
                               offline_ovs_debs_sha256=sha(self.data[media.MANIFEST]), verify_post_upgrade_recovery=False)
        before = {"machine_id": "1" * 32, "boot_id": "2" * 32}
        actions = []

        def guest(work, port, command, *, action, **kwargs):
            actions.append(action)
            report = {}
            if action == "readonly-inputs":
                self.assertEqual(command[:4], ["python3", "-I", "-B", "-c"])
                compile(command[4], "readonly guest core", "exec")
                self.assertEqual(command[5:9], ["a" * 32, before["machine_id"], before["boot_id"], "deb"])
                self.assertEqual(json.loads(command[9]), rows)
                report = {"readonly_inputs_verified": len(rows)}
            elif action == "stage-offline-ovs":
                report = {"ubuntu_ovs_debs_sha256": args.offline_ovs_debs_sha256}
            elif action == "exercise":
                report = {"boot_id_before": before["boot_id"]}
            return subprocess.CompletedProcess([], 0, json.dumps(report), b"")

        with patch.object(runner, "guest", side_effect=guest), patch.object(runner, "upload") as upload:
            runner.exercise(self.work, 22222, args, "a" * 32, before, self.packages, readonly_rows=rows)
            upload.assert_not_called()
        self.assertEqual(actions, ["prepare", "readonly-inputs", "stage-offline-ovs", "start-ovs-fixture", "exercise", "reboot"])

        replies = [subprocess.CompletedProcess([], 0, b"{}", b"")] * 2
        with patch.object(runner, "guest", side_effect=replies) as remote, patch.object(runner, "upload") as upload:
            with self.assertRaisesRegex(RuntimeError, "read-only guest input proof differs"):
                runner.exercise(self.work, 22222, args, "a" * 32, before, self.packages, readonly_rows=rows)
            self.assertEqual(remote.call_count, 2)
            upload.assert_not_called()


if __name__ == "__main__":
    unittest.main()
