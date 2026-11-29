import hashlib
import io
import json
from pathlib import Path
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import lifecycle_vm as lifecycle
import qemu_lifecycle as runner
import ubuntu_ovs_debs as offline


def sha(blob):
    return hashlib.sha256(blob).hexdigest()


def manifest(arch="amd64"):
    packages = {name: {"version": "3.3.9-0ubuntu0.24.04.1" if name.startswith("openvswitch") else "1.1",
                       "sha256": sha(name.encode())} for name in sorted(set(offline.BINARIES) | offline.LIBRARIES.keys())}
    return {"distribution": "ubuntu", "release": "24.04", "architecture": arch, "packages": packages}


def elf(arch):
    return b"\x7fELF\x02\x01\x01" + bytes(11) + offline.ARCH[arch][2].to_bytes(2, "little") + bytes(44)


def archive(entries):
    stream = io.BytesIO()
    with tarfile.open(fileobj=stream, mode="w:") as tar:
        for name, value in entries:
            entry = tarfile.TarInfo(name)
            if isinstance(value, str):
                entry.type = tarfile.SYMTYPE
                entry.linkname = value
                tar.addfile(entry)
            else:
                entry.size = len(value)
                entry.mode = 0o755
                tar.addfile(entry, io.BytesIO(value))
    stream.seek(0)
    return tarfile.open(fileobj=stream, mode="r:")


class UbuntuOfflineOVSTests(unittest.TestCase):
    def test_lifecycle_reads_version_from_the_staged_ovs_daemon(self):
        with (patch.object(lifecycle.os.path, "lexists", return_value=True),
              patch.object(offline, "selected_command", return_value=(["/fixture/bin/ovs-vswitchd", "--version"],
                                                                     {"LD_LIBRARY_PATH": "/fixture/lib"})) as select,
              patch.object(lifecycle.subprocess, "run", return_value=SimpleNamespace(returncode=0)) as invoke):
            lifecycle.run("ovs-vswitchd", "--version")
        self.assertEqual(select.call_args.args[:2], (lifecycle.ROOT, ("ovs-vswitchd", "--version")))
        self.assertEqual(invoke.call_args.args[0], ["/fixture/bin/ovs-vswitchd", "--version"])
        self.assertEqual(invoke.call_args.kwargs["env"], {"LD_LIBRARY_PATH": "/fixture/lib"})

    def test_manifest_requires_exact_platform_payload_set_and_integrity(self):
        for arch in offline.ARCH:
            doc = manifest(arch)
            blob = json.dumps(doc).encode()
            self.assertEqual(offline.reviewed_manifest(blob, sha(blob), arch), doc["packages"])
        doc = manifest()
        blob = json.dumps(doc).encode()
        with self.assertRaisesRegex(RuntimeError, "SHA-256 differs"):
            offline.reviewed_manifest(blob, "0" * 64, "amd64")
        with self.assertRaisesRegex(RuntimeError, "platform differs"):
            offline.reviewed_manifest(blob, sha(blob), "arm64")
        duplicate = blob[:-1] + b', "distribution": "ubuntu"}'
        with self.assertRaisesRegex(RuntimeError, "duplicate keys"):
            offline.reviewed_manifest(duplicate, sha(duplicate), "amd64")
        for name in ("/tmp/payload", "unrelated-package"):
            changed = json.dumps(dict(doc, packages={**doc["packages"], name: doc["packages"]["libxdp1"]})).encode()
            with self.assertRaisesRegex(RuntimeError, "package set differs"):
                offline.reviewed_manifest(changed, sha(changed), "amd64")
        doc["packages"]["openvswitch-common"]["version"] = "3.3.0"
        blob = json.dumps(doc).encode()
        with self.assertRaisesRegex(RuntimeError, "versions differ"):
            offline.reviewed_manifest(blob, sha(blob), "amd64")

    def test_only_extracts_fixed_architecture_payload(self):
        for arch in offline.ARCH:
            source = [("./" + name, elf(arch)) for name in offline.BINARIES["openvswitch-switch"]]
            source += [(offline.SCHEMA, b'{"name":"Open_vSwitch"}'),
                       ("usr/lib/systemd/system/openvswitch-switch.service", b"ignore"),
                       ("../../outside", b"ignore")]
            with archive(source) as tar:
                files = dict(offline.payload_files(tar, "openvswitch-switch", arch))
            self.assertEqual(set(files), {"bin/ovs-vsctl", "bin/ovs-vswitchd", "vswitch.ovsschema"})
            with archive(source) as tar, self.assertRaisesRegex(RuntimeError, "architecture differs"):
                list(offline.payload_files(tar, "openvswitch-switch", "arm64" if arch == "amd64" else "amd64"))
            with archive(source + source[:1]) as tar, self.assertRaisesRegex(RuntimeError, "repeated"):
                list(offline.payload_files(tar, "openvswitch-switch", arch))

    def test_materializes_soname_and_refuses_different_target_or_wrong_kind(self):
        root = "usr/lib/x86_64-linux-gnu/"
        soname, concrete = "libxdp.so.1", "libxdp.so.1.4.2"
        with archive([(root + soname, concrete), (root + concrete, elf("amd64"))]) as tar:
            self.assertEqual(dict(offline.payload_files(tar, "libxdp1", "amd64")), {"lib/" + soname: elf("amd64")})
        for bad_target in ("../malicious", "/usr/lib/library", "different.so.1"):
            with archive([(root + soname, bad_target)]) as tar, self.assertRaisesRegex(RuntimeError, "unsafe"):
                list(offline.payload_files(tar, "libxdp1", "amd64"))
        with archive([(root + soname, concrete), (root + concrete, "libxdp.so.1")]) as tar:
            with self.assertRaisesRegex(RuntimeError, "exact regular payload"):
                list(offline.payload_files(tar, "libxdp1", "amd64"))

    def test_pins_every_input_and_requires_guest_preparation_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            artifacts, work = root / "source", root / "work"
            artifacts.mkdir()
            work.mkdir()
            doc = manifest()
            manifest_path = artifacts / "reviewed.json"
            blob = json.dumps(doc).encode()
            manifest_path.write_bytes(blob)
            for name in doc["packages"]:
                (artifacts / (name + ".deb")).write_bytes(name.encode())
            args = SimpleNamespace(distribution="ubuntu", release="24.04", arch="amd64", guest_python="python3", format="deb",
                                   offline_ovs_debs=manifest_path, offline_ovs_debs_sha256=sha(blob))
            with self.assertRaisesRegex(RuntimeError, "offline OVS platform differs"):
                runner.prepare_offline_inputs(work, SimpleNamespace(**{**vars(args), "distribution": "debian"}))
            packages = runner.prepare_offline_inputs(work, args)
            self.assertEqual(packages, doc["packages"])
            self.assertEqual((work / "libxdp1.deb").read_bytes(), b"libxdp1")
            args.prior_sha256, args.candidate_sha256 = "prior", "candidate"
            before = {"machine_id": "machine", "boot_id": "stable-boot"}
            with patch.object(runner, "guest") as guest, patch.object(runner, "upload") as upload:
                guest.side_effect = [None, SimpleNamespace(stdout=b"{}")]
                with self.assertRaisesRegex(RuntimeError, "did not verify"):
                    runner.exercise(work, 48320, args, "nonce", before, packages)
                self.assertEqual(guest.call_count, 2)
                self.assertEqual(guest.call_args_list[0].args[2][-3:], ["nonce", "machine", "stable-boot"])
                self.assertEqual(guest.call_args_list[1].args[2][-6:],
                                 [runner.GUEST_OFFLINE_OVS, "nonce", "stable-boot", "amd64", sha(blob), "ubuntu"])
                self.assertEqual(upload.call_args.args[-1], list(packages.values())[-1]["sha256"])
            (artifacts / "libxdp1.deb").write_bytes(b"tampered")
            second = root / "second"
            second.mkdir()
            with self.assertRaisesRegex(RuntimeError, "SHA-256 differs"):
                runner.prepare_offline_inputs(second, args)


if __name__ == "__main__":
    unittest.main()
