from contextlib import redirect_stderr
import hashlib
from io import StringIO
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import ubuntu_qemu_pilot as pilot


class UbuntuPilotInputTests(unittest.TestCase):
    def test_archive_sources_use_only_the_reviewed_dependency_suites(self):
        for arch, firmware_only, suites in (("amd64", False, "noble noble-updates"),
                                            ("arm64", False, "noble noble-updates"),
                                            ("arm64", True, "noble-updates")):
            with self.subTest(arch=arch, firmware_only=firmware_only):
                source = pilot.ubuntu_sources(arch, firmware_only=firmware_only)
                fields = dict(line.split(": ", 1) for line in source.splitlines())
                self.assertEqual(fields["Suites"], suites)
                self.assertEqual(fields["URIs"], f"{pilot.ARCHIVE}/")
                self.assertEqual(fields["Signed-By"], "/usr/share/keyrings/ubuntu-archive-keyring.gpg")
                self.assertEqual(fields["Architectures"], arch)

    def test_cloud_signature_and_dated_image_digest_are_both_required(self):
        sums = "".join(f"{checksum} *{pilot.image_name(arch)}\n" for arch, checksum in pilot.IMAGE_SHA256.items())
        statuses = {arch: f"[GNUPG:] VALIDSIG {pilot.CLOUD_KEY} {day} 1792269190 0 4 0 1 10 00 {pilot.CLOUD_KEY}\n"
                    for arch, day in (("amd64", "2026-10-17"), ("arm64", "2026-09-26"))}
        for arch, checksum in pilot.IMAGE_SHA256.items():
            status = statuses[arch]
            pilot.verify_cloud_metadata(sums, status, arch)
            other = "amd64" if arch == "arm64" else "arm64"
            with self.assertRaisesRegex(RuntimeError, "signer or signature date differs"):
                pilot.verify_cloud_metadata(sums, statuses[other], arch)
            for bad in (sums + sums, sums.replace(checksum, "b" * 64), sums.replace(pilot.image_name(arch), "wrong.img")):
                with self.subTest(arch=arch), self.assertRaisesRegex(RuntimeError, "dated image digest"):
                    pilot.verify_cloud_metadata(bad, status, arch)
        status = statuses["amd64"]
        for bad in (status + status, "", status.replace(pilot.CLOUD_KEY, "A" * 40),
                    status.replace("2026-10-17", "2026-10-18")):
            with self.assertRaisesRegex(RuntimeError, "signer or signature date differs"):
                pilot.verify_cloud_metadata(sums, bad, "amd64")

    def test_authenticated_archive_stanza_needs_exact_native_identity(self):
        metadata = (
            "Package: libxdp1\nVersion: 1.4.2-1ubuntu4\nArchitecture: amd64\nSize: 61440\nSource: xdp-tools\n"
            "Filename: pool/main/x/xdp-tools/libxdp1_1.4.2-1ubuntu4_amd64.deb\n"
            f"SHA256: {'a' * 64}\n"
        )
        self.assertEqual(pilot.package_metadata(metadata, "libxdp1", "1.4.2-1ubuntu4", "amd64")["source"], "xdp-tools")
        self.assertEqual(pilot.package_metadata(metadata.replace("amd64", "arm64"), "libxdp1", "1.4.2-1ubuntu4", "arm64")["source"],
                         "xdp-tools")
        for bad in (metadata.replace("amd64", "arm64"), metadata + "\n" + metadata):
            with self.assertRaisesRegex(RuntimeError, "one native"):
                pilot.package_metadata(bad, "libxdp1", "1.4.2-1ubuntu4", "amd64")
        for bad in (metadata.replace("pool/main", "pool/../main"), metadata.replace("pool/main", "pool/universe"),
                    metadata.replace("61440", "999999999"), metadata.replace("xdp-tools/lib", "xdp-tools/%2e/lib"),
                    metadata.replace("xdp-tools/lib", "xdp-tools/[1-2]/lib")):
            with self.assertRaisesRegex(RuntimeError, "archive identity"):
                pilot.package_metadata(bad, "libxdp1", "1.4.2-1ubuntu4", "amd64")
        with self.assertRaisesRegex(RuntimeError, "archive identity"):
            pilot.package_metadata(metadata, "libxdp1", "1.4.2-1ubuntu5", "amd64")

    def test_native_dependencies_retry_after_authenticated_selection(self):
        name, arch, version = "libunbound8", "arm64", pilot.PACKAGE_VERSIONS["libunbound8"]
        body = b"exact authenticated dependency"
        resource = f"pool/main/u/unbound/{name}_{version}_{arch}.deb"
        checksum = hashlib.sha256(body).hexdigest()
        metadata = (f"Package: {name}\nArchitecture: {arch}\nVersion: {version}\n"
                    f"Filename: {resource}\nSize: {len(body)}\nSHA256: {checksum}\n")
        steps = []

        def apt(args, cwd, **options):
            steps.append((args[0], args[-1]))
            return metadata if args[0] == "apt-cache" else ""

        def transfer(url, destination, maximum, *, timeout):
            steps.append((url, timeout))
            self.assertEqual(maximum, len(body))
            self.assertFalse(destination.exists())
            if url.startswith(pilot.ARCHIVE):
                destination.write_bytes(b"partial")
                raise RuntimeError("curl exited with status 22") from subprocess.CalledProcessError(22, ["curl"])
            destination.write_bytes(body)

        with tempfile.TemporaryDirectory() as directory, redirect_stderr(StringIO()), \
                patch.object(pilot, "command", side_effect=apt), patch.object(pilot, "fetch", side_effect=transfer):
            work = Path(directory)
            selected = pilot.download_archive_packages(work, arch, "ubuntu", pilot.ubuntu_sources(arch), {name: version})
            self.assertEqual(selected[name]["sha256"], checksum)
            self.assertEqual((work / f"{name}.deb").read_bytes(), body)
        self.assertEqual(steps, [("apt-get", "update"), ("apt-cache", f"{name}:{arch}={version}"),
                                 (f"{pilot.ARCHIVE}/{resource}", 90),
                                 (f"https://ports.ubuntu.com/ubuntu-ports/{resource}", 60)])

    def test_snapshot_metadata_failure_stops_before_any_deb_transfer(self):
        with tempfile.TemporaryDirectory() as directory, \
                patch.object(pilot, "command", side_effect=RuntimeError("fixed snapshot update failed")) as apt, \
                patch.object(pilot, "fetch") as fetch, redirect_stderr(StringIO()):
            with self.assertRaisesRegex(RuntimeError, "fixed snapshot update failed"):
                pilot.download_archive_packages(Path(directory), "arm64", "ubuntu", pilot.ubuntu_sources("arm64"),
                                                pilot.PACKAGE_VERSIONS)
            apt.assert_called_once()
            fetch.assert_not_called()

    def test_superseded_deb_can_be_retrieved_from_the_primary_archive(self):
        body = b"exact superseded dependency"
        filename = "libevent-2.1-7t64_2.1.12-stable-9ubuntu2.2_amd64.deb"
        resource = f"pool/main/libe/libevent/{filename}"
        checksum = hashlib.sha256(body).hexdigest()
        fields = {"archive_filename": resource, "size": len(body), "sha256": checksum}
        sources = [f"{pilot.ARCHIVE}/{resource}", f"https://archive.ubuntu.com/ubuntu/{resource}",
                   f"https://launchpad.net/ubuntu/+archive/primary/+files/{filename}"]
        attempts = []

        def transfer(url, path, maximum, *, timeout):
            attempts.append(url)
            if url in sources[:2]:
                raise RuntimeError("curl exited with status 22") from subprocess.CalledProcessError(22, ["curl"])
            path.write_bytes(body)

        with tempfile.TemporaryDirectory() as directory, redirect_stderr(StringIO()), \
                patch.object(pilot, "fetch", side_effect=transfer):
            path = Path(directory) / filename
            pilot.acquire_ubuntu_deb(path, fields, "amd64", "amd64/libevent-2.1-7t64")
            self.assertEqual(path.read_bytes(), body)
        self.assertEqual(attempts, sources)

    def test_workflow_artifact_requires_exact_commits_names_and_bytes(self):
        candidate = "a" * 40
        for arch in pilot.NATIVE_MACHINE:
            with self.subTest(arch=arch), tempfile.TemporaryDirectory() as directory:
                stage = Path(directory).resolve()
                doc = {"architecture": arch, "release": 1, "packages": {}}
                for slot, version, commit in (("prior", "0.1.0", pilot.PRIOR_COMMIT), ("candidate", "0.1.1", candidate)):
                    (stage / slot).mkdir()
                    formats = {}
                    for kind, filename in (("deb", f"ovs-webui_{version}-1_{arch}.deb"),
                                           ("rpm", f"ovs-webui-{version}-1.{pilot.NATIVE_MACHINE[arch]}.rpm"),
                                           ("tar", f"ovs-webui-{version}-1-linux-{arch}.tar.gz")):
                        file = stage / slot / filename
                        file.write_text(f"{slot} {kind}")
                        formats[kind] = {"file": file.relative_to(stage).as_posix(), "sha256": pilot.digest(file)}
                    doc["packages"][slot] = {"commit": commit, "version": version, "formats": formats}
                (stage / "pair.json").write_text(json.dumps(doc))
                for kind in ("deb", "rpm", "tar"):
                    with self.subTest(kind=kind):
                        pair = pilot.package_pair(stage, candidate, arch, kind)
                        self.assertEqual(pair["candidate"]["commit"], candidate)
                        self.assertEqual(pair["prior"]["commit"], pilot.PRIOR_COMMIT)
                        candidate_file = pair["candidate"]["file"]
                        self.assertEqual(candidate_file.read_text(), f"candidate {kind}")
                        with self.assertRaisesRegex(RuntimeError, "pair architecture"):
                            pilot.package_pair(stage, candidate, "arm64" if arch == "amd64" else "amd64", kind)
                        with self.assertRaisesRegex(RuntimeError, f"candidate {kind} artifact identity"):
                            pilot.package_pair(stage, "b" * 40, arch, kind)
                        candidate_file.write_text("different")
                        with self.assertRaisesRegex(RuntimeError, f"candidate {kind} artifact bytes"):
                            pilot.package_pair(stage, candidate, arch, kind)
                with self.assertRaisesRegex(RuntimeError, "unsupported Linux pilot package format"):
                    pilot.package_pair(stage, candidate, arch, "unknown")
                formats = doc["packages"]["candidate"]["formats"]
                formats["tar"] = formats["deb"]
                (stage / "pair.json").write_text(json.dumps(doc))
                with self.assertRaisesRegex(RuntimeError, "candidate tar artifact identity"):
                    pilot.package_pair(stage, candidate, arch, "tar")

    def test_firmware_is_paired_from_one_verified_package_and_each_file_is_pinned(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory).resolve()
            deb = work / f"{pilot.FIRMWARE_PACKAGE}.deb"
            deb.write_bytes(b"fixture deb")
            metadata = {"version": pilot.FIRMWARE_VERSION, "sha256": pilot.digest(deb)}

            def fake_extract(command, cwd, **options):
                self.assertEqual(command[:3], ["dpkg-deb", "--extract", str(deb)])
                self.assertEqual(cwd, work)
                assets = Path(command[3]) / "usr/share/AAVMF"
                assets.mkdir(parents=True)
                (assets / pilot.FIRMWARE_FILES["code"]).write_bytes(b"code")
                (assets / pilot.FIRMWARE_FILES["vars"]).write_bytes(b"vars")

            with patch.object(pilot, "command", side_effect=fake_extract) as invoke, patch.object(pilot, "FLASH_SIZE", 4):
                args, evidence = pilot.stage_firmware(work, metadata)
                invoke.assert_called_once()
                self.assertEqual(evidence["package"], {"name": pilot.FIRMWARE_PACKAGE, **metadata})
                for kind in ("code", "vars"):
                    checksum = evidence[kind]["sha256"]
                    file = work / evidence[kind]["filename"]
                    self.assertEqual(checksum, pilot.digest(file))
                    self.assertEqual(args[args.index(f"--firmware-{kind}-sha256") + 1], checksum)
                self.assertNotEqual(evidence["code"]["sha256"], evidence["vars"]["sha256"])
                with self.assertRaisesRegex(RuntimeError, "package bytes differ"):
                    pilot.stage_firmware(work, dict(metadata, sha256="b" * 64))
                invoke.assert_called_once()

    def test_arm64_firmware_archive_record_must_be_the_all_architecture_package(self):
        name, version = pilot.FIRMWARE_PACKAGE, pilot.FIRMWARE_VERSION
        metadata = (f"Package: {name}\nVersion: {version}\nArchitecture: all\nSize: 4020000\nSource: edk2\n"
                    f"Filename: pool/main/e/edk2/{name}_{version}_all.deb\nSHA256: {'a' * 64}\n")
        self.assertEqual(pilot.package_metadata(metadata, name, version, "all")["source"], "edk2")
        with self.assertRaisesRegex(RuntimeError, "one native"):
            pilot.package_metadata(metadata, name, version, "arm64")


if __name__ == "__main__":
    unittest.main()
