import hashlib
import json
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import qemu_lifecycle as runner
import ubuntu_ovs_debs as offline
import ubuntu_qemu_pilot as pilot


class DebianPilotInputTests(unittest.TestCase):
    def test_image_manifest_selects_exact_dated_generic_name_and_pin(self):
        rows = {arch: f"{checksum}  {pilot.debian_image_name(arch)}\n"
                for arch, checksum in pilot.DEBIAN_IMAGE_SHA512.items()}
        manifest = "".join(rows.values())
        for arch, row in rows.items():
            self.assertEqual(len(pilot.DEBIAN_IMAGE_SHA512[arch]), 128)
            pilot.verify_debian_cloud_metadata(manifest, arch)
            for changed in (manifest + row, manifest.replace(pilot.DEBIAN_IMAGE_BUILD, "latest"),
                            manifest.replace(pilot.DEBIAN_IMAGE_SHA512[arch], "e" * 128)):
                with self.subTest(arch=arch), self.assertRaisesRegex(RuntimeError, "dated image digest differs"):
                    pilot.verify_debian_cloud_metadata(changed, arch)

    def test_keyring_rejects_wrong_fingerprint_and_second_certificate(self):
        for fingerprint in pilot.DEBIAN_KEYS.values():
            listing = f"pub:::::::::\nfpr:::::::::{fingerprint}:\nsub:::::::::\nfpr:::::::::{'A' * 40}:\n"
            pilot.verify_debian_key(listing, fingerprint)
            for changed in (listing.replace(fingerprint, "0" * 40), listing + listing):
                with self.assertRaisesRegex(RuntimeError, "key fingerprint differs"):
                    pilot.verify_debian_key(changed, fingerprint)

    def test_apt_snapshot_pins_all_three_exact_inrelease_files(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            releases = {}
            for suite in pilot.DEBIAN_RELEASE_SHA256:
                (root / f"snapshot_dists_{suite}_InRelease").write_bytes(suite.encode())
                releases[suite] = hashlib.sha256(suite.encode()).hexdigest()
            with patch.object(pilot, "DEBIAN_RELEASE_SHA256", releases):
                pilot.verify_debian_release_files(root)
                (root / "snapshot_dists_trixie-security_InRelease").write_bytes(b"different signed index")
                with self.assertRaisesRegex(RuntimeError, "trixie-security snapshot metadata differs"):
                    pilot.verify_debian_release_files(root)

    def test_debian_archive_ties_admit_only_the_exact_main_and_security_paths(self):
        families = {"libunbound8": "u/unbound", "libevent-2.1-7t64": "libe/libevent"}
        for package, family in families.items():
            version = pilot.DEBIAN_PACKAGE_VERSIONS[package]
            for arch in pilot.NATIVE_MACHINE:
                relpath = f"{family}/{package}_{version}_{arch}.deb"
                for pool in ("pool/main", "pool/updates/main"):
                    with self.subTest(package=package, arch=arch, pool=pool):
                        filename = f"{pool}/{relpath}"
                        metadata = (f"Package: {package}\nVersion: {version}\nArchitecture: {arch}\nSize: 60000\n"
                                    f"Source: {family.split('/')[-1]}\nFilename: {{}}\nSHA256: {'f' * 64}\n")
                        fields = metadata.format(filename)
                        record = pilot.package_metadata(fields, package, version, arch, "debian")
                        self.assertEqual(record["archive_filename"], filename)
                        different_arch = "arm64" if arch == "amd64" else "amd64"
                        for invalid in (f"https://example.invalid/{filename}", f"pool/updates/contrib/{relpath}",
                                        filename.replace(family, "o/other"), filename.replace(package + "_", "other_"),
                                        filename.replace(f"_{version}_", "_other_"),
                                        filename.replace(f"_{arch}.deb", f"_{different_arch}.deb")):
                            with self.assertRaisesRegex(RuntimeError, "archive identity differs"):
                                pilot.package_metadata(metadata.format(invalid), package, version, arch, "debian")
                        with self.assertRaisesRegex(RuntimeError, "archive identity differs"):
                            wrong_version = fields.replace(f"Version: {version}", "Version: 1.0")
                            pilot.package_metadata(wrong_version, package, version, arch, "debian")
                        with self.assertRaisesRegex(RuntimeError, "archive identity differs"):
                            wrong_source = fields.replace(f"Source: {family.split('/')[-1]}", "Source: other")
                            pilot.package_metadata(wrong_source, package, version, arch, "debian")
                        if pool == "pool/updates/main":
                            with self.assertRaisesRegex(RuntimeError, "archive identity differs"):
                                pilot.package_metadata(fields, package, version, arch, "ubuntu")

    def test_distribution_binds_manifest_to_debian_deb_and_tar_guests(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source, work = root / "source", root / "work"
            source.mkdir()
            work.mkdir()
            packages = {}
            for name, version in pilot.DEBIAN_PACKAGE_VERSIONS.items():
                payload = name.encode()
                (source / (name + ".deb")).write_bytes(payload)
                packages[name] = {"version": version, "sha256": hashlib.sha256(payload).hexdigest()}
            manifest = source / "debian-ovs.json"
            blob = json.dumps({"distribution": "debian", "release": "13", "architecture": "arm64", "packages": packages}).encode()
            manifest.write_bytes(blob)
            sha = hashlib.sha256(blob).hexdigest()
            self.assertEqual(offline.reviewed_manifest(blob, sha, "arm64", "debian"), packages)
            with self.assertRaisesRegex(RuntimeError, "platform differs"):
                offline.reviewed_manifest(blob, sha, "arm64", "ubuntu")
            with self.assertRaisesRegex(RuntimeError, "platform differs"):
                offline.reviewed_manifest(blob, sha, "amd64", "debian")
            args = SimpleNamespace(distribution="debian", release="13", arch="arm64", format="rpm",
                                   offline_ovs_debs=manifest, offline_ovs_debs_sha256=sha)
            with self.assertRaisesRegex(RuntimeError, "platform differs"):
                runner.prepare_offline_inputs(work, args)
            for kind in ("deb", "tar"):
                with self.subTest(format=kind):
                    args.format = kind
                    case = work / kind
                    case.mkdir()
                    self.assertEqual(runner.prepare_offline_inputs(case, args), packages)
                    self.assertEqual((case / "debian-ovs.json").read_bytes(), blob)

    def test_arm64_uses_pin_checked_host_firmware_without_ubuntu_guest_packages(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            records = {name: {"version": ver, "sha256": "a" * 64}
                       for name, ver in pilot.DEBIAN_PACKAGE_VERSIONS.items()}
            uefi = {"version": pilot.FIRMWARE_VERSION, "sha256": "b" * 64}
            with patch.object(pilot, "debian_sources", return_value="debian sources"), patch.object(
                    pilot, "download_archive_packages", side_effect=[records, {pilot.FIRMWARE_PACKAGE: uefi}]) as download:
                manifest, packages, firmware = pilot.prepare_dependencies(work, "arm64", "debian")
            self.assertEqual((firmware, packages), (uefi, records))
            self.assertEqual(json.loads(manifest.read_bytes())["distribution"], "debian")
            debian, ubuntu = [call.args for call in download.call_args_list]
            self.assertEqual(debian[2:], ("debian", "debian sources", pilot.DEBIAN_PACKAGE_VERSIONS))
            self.assertEqual(ubuntu[2], "ubuntu")
            self.assertEqual(ubuntu[-1], {pilot.FIRMWARE_PACKAGE: pilot.FIRMWARE_VERSION})


if __name__ == "__main__":
    unittest.main()
