import hashlib
import io
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import alma9_rpm_pilot as pilot


class AlmaRPMHostPilotTests(unittest.TestCase):
    def test_ovs_only_refuses_manual_tar_before_reading_host_or_inputs(self):
        with patch.object(pilot.platform, "freedesktop_os_release") as host:
            with self.assertRaisesRegex(ValueError, "manual tar requires the full application lifecycle"):
                pilot.qualification(SimpleNamespace(format="tar", ovs_only=True))
            host.assert_not_called()

    def test_daemon_hashes_come_from_the_verified_rpm_without_extracting_paths(self):
        payload = io.BytesIO()
        with tarfile.open(fileobj=payload, mode="w:gz") as archive:
            for name in ("ovsdb-server", "ovs-vswitchd"):
                content = name.encode()
                executable = tarfile.TarInfo("./usr/sbin/" + name)
                executable.mode = 0o755
                executable.size = len(content)
                archive.addfile(executable, io.BytesIO(content))
        with tempfile.TemporaryDirectory() as folder:
            work = Path(folder)
            source = work / "reviewed.rpm"
            source.write_bytes(b"approved signed fixture")
            digest = hashlib.sha256(source.read_bytes()).hexdigest()
            reply = subprocess.CompletedProcess([], 0, payload.getvalue(), b"")
            with patch.object(pilot.vm, "command", return_value=reply) as command:
                hashes = pilot.daemon_digests(work, source, digest)
                self.assertEqual(hashes, {name: hashlib.sha256(name.encode()).hexdigest()
                                          for name in ("ovsdb-server", "ovs-vswitchd")})
                self.assertEqual(command.call_args.args[:2], (["rpm2archive", "-"], work))
                self.assertFalse((work / "usr").exists())
            with patch.object(pilot.vm, "command") as command:
                mismatch = work / "mismatch"
                mismatch.mkdir()
                with self.assertRaisesRegex(RuntimeError, "input SHA-256 differs"):
                    pilot.daemon_digests(mismatch, source, "0" * 64)
                command.assert_not_called()


if __name__ == "__main__":
    unittest.main()
