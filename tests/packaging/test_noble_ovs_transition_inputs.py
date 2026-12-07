from contextlib import redirect_stderr
from io import BytesIO, StringIO
import hashlib
import json
import lzma
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import noble_ovs_transition_inputs as inputs
import ubuntu_qemu_pilot as pilot
from ubuntu_ovs_debs import BINARIES, SCHEMA


ARCH = "amd64"
POCKET, VERSION = inputs.SLOTS[ARCH]["prior"]


def release(pocket, arch=ARCH):
    package = f"main/binary-{arch}/Packages"
    return (f"Origin: Ubuntu\nSuite: {pocket}\nCodename: noble\nArchitectures: amd64 arm64\nComponents: main universe\n"
            f"SHA256:\n {'a' * 64} 256 {package}\n {'b' * 64} 128 {package}.xz\n")


def stanza(name, version=VERSION, arch=ARCH):
    return (f"Package: {name}\nVersion: {version}\nArchitecture: {arch}\nSource: openvswitch\nSize: 128\n"
            f"Filename: pool/main/o/openvswitch/{name}_{version}_{arch}.deb\nSHA256: {'c' * 64}\n"
            "Description: short\n folded long text\n")


class NobleOVSTransitionInputTests(unittest.TestCase):
    def test_extracts_only_the_exact_signed_amd64_index(self):
        exact = release(POCKET)
        self.assertEqual(inputs.release_index(exact, POCKET, ARCH)["main/binary-amd64/Packages.xz"], {"sha256": "b" * 64, "size": 128})
        for changed in (exact.replace("Codename: noble", "Codename: jammy"), exact + "Origin: Ubuntu\n",
                        exact.replace(" 256 ", " 999999999 "), exact.replace("SHA256:", "MD5Sum:")):
            with self.subTest(changed=changed), self.assertRaises(RuntimeError):
                inputs.release_index(changed, POCKET, ARCH)
        with self.assertRaisesRegex(RuntimeError, "pocket differs"):
            inputs.release_index(exact, "noble-updates", ARCH)

    def test_exact_pair_rejects_substitution_duplicate_fields_or_other_source(self):
        packages = "\n".join(stanza(name) for name in inputs.PACKAGES)
        result = inputs.selected_packages(packages, VERSION, ARCH)
        self.assertEqual(set(result), set(inputs.PACKAGES))
        self.assertTrue(all(row["version"] == VERSION for row in result.values()))
        for changed in (packages.replace("Source: openvswitch", "Source: other"), packages.replace("pool/main/o/", "pool/main/x/"),
                        packages + "\n" + stanza(inputs.PACKAGES[0]), packages.replace("\nSize: 128", "\nSize: 128\nSize: 129"),
                        packages.replace(VERSION, inputs.SLOTS[ARCH]["candidate"][1])):
            with self.subTest(changed=changed), self.assertRaises(RuntimeError):
                inputs.selected_packages(changed, VERSION, ARCH)

    def test_arm64_uses_its_own_signed_release_package_and_index(self):
        arch = "arm64"
        pocket, version = inputs.SLOTS[arch]["prior"]
        self.assertEqual((pocket, version), ("noble", "3.3.0-1ubuntu1"))
        release_text = release(pocket, arch)
        packages = "\n".join(stanza(name, version, arch) for name in inputs.PACKAGES)
        self.assertIn("main/binary-arm64/Packages.xz", inputs.release_index(release_text, pocket, arch))
        self.assertTrue(all(row["version"] == version for row in inputs.selected_packages(packages, version, arch).values()))
        with self.assertRaisesRegex(RuntimeError, "Packages identity"):
            inputs.release_index(release_text, pocket, ARCH)
        with self.assertRaisesRegex(RuntimeError, "one native"):
            inputs.selected_packages(packages, version, ARCH)
        with self.assertRaisesRegex(RuntimeError, "archive identity"):
            inputs.selected_packages(packages, VERSION, arch)

    def test_stock_selection_keeps_existing_two_package_scope(self):
        stock = "\n".join(stanza(name) for name in inputs.STOCK_APT_PACKAGES)
        self.assertEqual(set(inputs.selected_packages(stock, VERSION, ARCH)), set(inputs.PACKAGES))
        chosen = inputs.selected_packages(stock, VERSION, ARCH, stock_apt=True)
        self.assertEqual(set(chosen), set(inputs.STOCK_APT_PACKAGES))
        python = chosen["python3-openvswitch"]
        self.assertEqual(python["control"], {"Package": "python3-openvswitch", "Architecture": ARCH, "Version": VERSION,
                                             "Source": "openvswitch"})
        for changed in (stock + "\n" + stanza("python3-openvswitch"),
                        stock.replace("Package: python3-openvswitch", "Package: python3-openvswitch\nPackage: extra"),
                        stock.replace(stanza("python3-openvswitch"), stanza("python3-openvswitch", VERSION, "all")),
                        "\n".join(stanza(name) for name in inputs.PACKAGES)):
            with self.subTest(changed=changed), self.assertRaises(RuntimeError):
                inputs.selected_packages(changed, VERSION, ARCH, stock_apt=True)

    def test_stock_python_checks_native_digest_and_real_control_agreement(self):
        for arch, roles in inputs.SLOTS.items():
            other = "arm64" if arch == "amd64" else "amd64"
            for _, version in roles.values():
                size, pin = inputs.STOCK_PYTHON_PINS[arch][version]
                metadata = {"size": size, "sha256": pin, "version": version}
                inputs.verify_stock_python_pin(arch, metadata)
                for invalid in ({**metadata, "sha256": "1"*64}, {**metadata, "size": size + 1}):
                    with self.assertRaisesRegex(RuntimeError, "reviewed native digest"):
                        inputs.verify_stock_python_pin(arch, invalid)
                with self.assertRaisesRegex(RuntimeError, "reviewed native digest"):
                    inputs.verify_stock_python_pin(other, metadata)

        package_name = "python3-openvswitch"
        depends = "python3 (<< 3.13), python3 (>= 3.12~), python3-sortedcontainers"
        control = stanza(package_name) + "Depends: " + depends + "\n"
        document = "\n".join([*(stanza(name) for name in inputs.PACKAGES), control])
        package = inputs.selected_packages(document, VERSION, ARCH, stock_apt=True)[package_name]
        self.assertEqual(inputs.stock_package_record(package, control + "\n")["Depends"], depends)
        for changed in (control.replace(depends, "python3"), control.replace("Source: openvswitch", "Source: other"),
                        control + "Depends: python3\n", control + " unintended continuation\n"):
            with self.subTest(changed=changed), self.assertRaises(RuntimeError):
                inputs.stock_package_record(package, changed)

    def test_payload_review_hashes_elf_and_schema_without_extracting_files(self):
        buffers = BytesIO()
        schema = json.dumps({"name": "Open_vSwitch", "version": "8.5.0",
                             "tables": {name: {} for name in ("Open_vSwitch", "Bridge", "Port", "Interface")}}).encode()
        elf = b"\x7fELF\x02\x01\x01" + bytes(11) + (62).to_bytes(2, "little") + bytes(44)
        package = "openvswitch-switch"
        with tarfile.open(fileobj=buffers, mode="w") as bundle:
            for name, blob in {**dict.fromkeys(BINARIES[package], elf), SCHEMA: schema}.items():
                item = tarfile.TarInfo(name)
                item.mode = 0o755
                item.size = len(blob)
                bundle.addfile(item, BytesIO(blob))
        buffers.seek(0)
        with tarfile.open(fileobj=buffers, mode="r:") as bundle:
            result = inputs.inspect_payload(bundle, package, ARCH)
        buffers.seek(0)
        with tarfile.open(fileobj=buffers, mode="r:") as bundle, self.assertRaisesRegex(RuntimeError, "binary architecture differs"):
            inputs.inspect_payload(bundle, package, "arm64")
        self.assertEqual(result["bin/ovs-vswitchd"]["sha256"], hashlib.sha256(elf).hexdigest())
        self.assertEqual(result["vswitch.ovsschema"], {"sha256": hashlib.sha256(schema).hexdigest(), "size": len(schema), "version": "8.5.0"})


class SnapshotTransportTests(unittest.TestCase):
    def index(self, pocket, arch, *, by_hash="Acquire-By-Hash: yes\n"):
        plain = b"the complete signed Packages index\n"
        packed = lzma.compress(plain)
        digest = hashlib.sha256(packed).hexdigest()
        document = release(pocket, arch).replace(
            f"{'a' * 64} 256", f"{hashlib.sha256(plain).hexdigest()} {len(plain)}"
        ).replace(f"{'b' * 64} 128", f"{digest} {len(packed)}")
        return by_hash + document, plain, packed, digest

    @staticmethod
    def curl_failed(code=22):
        try:
            raise subprocess.CalledProcessError(code, ["curl"])
        except subprocess.CalledProcessError as error:
            raise RuntimeError(f"curl exited with status {code}") from error

    def test_uses_same_snapshot_by_hash_only_on_transfer_failure(self):
        for arch, roles in inputs.SLOTS.items():
            for role, (pocket, _) in roles.items():
                with self.subTest(arch=arch, role=role), tempfile.TemporaryDirectory() as work:
                    document, plain, packed, pin = self.index(pocket, arch)
                    coordinate = f"{arch}/{role}/{pocket}"
                    url_root = f"{inputs.ARCHIVE}/dists/{pocket}/main/binary-{arch}"
                    attempted = []

                    def transfer(url, path, maximum, *, timeout):
                        self.assertEqual(maximum, len(packed))
                        attempted.append((url, timeout))
                        self.assertFalse(path.exists())
                        if url.endswith("Packages.xz"):
                            path.write_bytes(b"incomplete")
                            self.curl_failed()
                        path.write_bytes(packed)

                    with patch.object(pilot, "fetch", side_effect=transfer), redirect_stderr(StringIO()) as stderr:
                        _, recovered = inputs.acquire_signed_index(Path(work), document, pocket, arch, coordinate)
                    self.assertEqual(recovered, plain)
                    self.assertEqual(attempted, [(f"{url_root}/Packages.xz", 510),
                                                 (f"{url_root}/by-hash/SHA256/{pin}", 60)])
                    self.assertIn(f"{coordinate}: dists/{pocket}/main/binary-{arch}/Packages.xz", stderr.getvalue())

    def test_wrong_bytes_are_never_retried_and_absent_advertisement_disables_fallback(self):
        document, _, packed, _ = self.index(POCKET, ARCH)
        coordinate = f"{ARCH}/prior/{POCKET}"
        with tempfile.TemporaryDirectory() as work:
            def corrupt(url, path, maximum, *, timeout):
                path.write_bytes(bytes(len(packed)))

            with patch.object(pilot, "fetch", side_effect=corrupt) as transfer:
                with self.assertRaisesRegex(RuntimeError, "signed compressed Packages differs"):
                    inputs.acquire_signed_index(Path(work), document, POCKET, ARCH, coordinate)
                transfer.assert_called_once()

        for advertisement in ("", "Acquire-By-Hash: no\n", "Acquire-By-Hash: yes\nAcquire-By-Hash: yes\n"):
            with self.subTest(advertisement=advertisement), tempfile.TemporaryDirectory() as work:
                document, _, _, _ = self.index(POCKET, ARCH, by_hash=advertisement)
                with patch.object(pilot, "fetch", side_effect=lambda *_args, **_kw: self.curl_failed()) as transfer:
                    with self.assertRaisesRegex(inputs.SnapshotTransportError, f"{coordinate}: .*transfer failed"):
                        inputs.acquire_signed_index(Path(work), document, POCKET, ARCH, coordinate)
                    transfer.assert_called_once()

    def test_tls_and_size_limit_failures_are_not_transport_fallbacks(self):
        document, _, _, _ = self.index(POCKET, ARCH)
        for code in (60, 63):
            with self.subTest(curl=code), tempfile.TemporaryDirectory() as work:
                with patch.object(pilot, "fetch", side_effect=lambda *_args, **_kw: self.curl_failed(code)) as fetch:
                    with self.assertRaisesRegex(RuntimeError, rf"transfer failed \(curl {code}\)") as rejected:
                        inputs.acquire_signed_index(Path(work), document, POCKET, ARCH, f"{ARCH}/prior/{POCKET}")
                    self.assertNotIsInstance(rejected.exception, inputs.SnapshotTransportError)
                    fetch.assert_called_once()

    def test_hash_url_still_requires_exact_signed_compressed_bytes(self):
        document, _, packed, _ = self.index(POCKET, ARCH)

        def transfer(url, path, maximum, *, timeout):
            if url.endswith("Packages.xz"):
                raise subprocess.TimeoutExpired(["curl"], timeout=timeout)
            path.write_bytes(bytes(len(packed)))

        with tempfile.TemporaryDirectory() as work, patch.object(pilot, "fetch", side_effect=transfer) as fetch, redirect_stderr(StringIO()):
            with self.assertRaisesRegex(RuntimeError, "signed compressed Packages differs"):
                inputs.acquire_signed_index(Path(work), document, POCKET, ARCH, f"{ARCH}/prior/{POCKET}")
            self.assertEqual(fetch.call_count, 2)

    def test_release_outage_uses_the_archive_only_for_noble_ga(self):
        for pocket in ("noble-security", "noble-updates"):
            coordinate = f"{ARCH}/prior/{pocket}"
            resource = f"dists/{pocket}/InRelease"
            with self.subTest(pocket=pocket), patch.object(pilot, "fetch", side_effect=lambda *_args, **_kw: self.curl_failed()) as fetch, \
                    patch.object(inputs, "fetch") as archive, patch.object(inputs, "command") as gpgv:
                with self.assertRaisesRegex(inputs.SnapshotTransportError, f"{coordinate}: {resource}"):
                    inputs.acquire_signed_release(Path("."), pocket, ARCH, coordinate)
                fetch.assert_called_once_with(f"{inputs.ARCHIVE}/{resource}", Path("InRelease"), inputs.MAX_RELEASE, timeout=510)
                archive.assert_not_called()
                gpgv.assert_not_called()

    def test_ga_release_recovery_preserves_exact_bytes_and_signer(self):
        pocket, arch = "noble", "arm64"
        data = b"original signed Noble GA InRelease"
        checksum = hashlib.sha256(data).hexdigest()
        clear = release(pocket, arch)
        with tempfile.TemporaryDirectory() as work, patch.dict(inputs.INRELEASE_SHA256, {pocket: checksum}), redirect_stderr(StringIO()):
            directory = Path(work)
            signed = directory / "InRelease"
            body = directory / "Release"

            def snapshot(_url, destination, _maximum, *, timeout):
                destination.write_bytes(b"incomplete")
                self.curl_failed()

            def archive(_url, destination, _maximum, *, timeout):
                self.assertFalse(destination.exists())
                destination.write_bytes(data)

            def verify(args, cwd, *, timeout):
                self.assertEqual(args, ["/usr/bin/gpgv", "--homedir", str(directory), "--status-fd", "1",
                                        "--keyring", str(inputs.KEYRING), "--output", str(body), str(signed)])
                self.assertEqual((cwd, timeout), (directory, 20))
                self.assertEqual(signed.read_bytes(), data)
                body.write_text(clear, encoding="utf-8")
                return f"[GNUPG:] VALIDSIG {inputs.SIGNER} 2024-04-25"

            with patch.object(pilot, "fetch", side_effect=snapshot) as primary, patch.object(inputs, "fetch", side_effect=archive) as fallback, \
                    patch.object(inputs, "command", side_effect=verify) as gpgv:
                self.assertEqual(inputs.acquire_signed_release(directory, pocket, arch, "arm64/prior/noble"), (checksum, body))
                self.assertEqual(body.read_text(encoding="utf-8"), clear)
                primary.assert_called_once_with(f"{inputs.ARCHIVE}/dists/noble/InRelease", signed, inputs.MAX_RELEASE, timeout=510)
                fallback.assert_called_once_with("https://ports.ubuntu.com/ubuntu-ports/dists/noble/InRelease", signed,
                                                 inputs.MAX_RELEASE, timeout=60)
                gpgv.assert_called_once()

    def test_ga_release_rejects_corruption_from_each_source(self):
        for fallback_used in (False, True):
            with self.subTest(fallback=fallback_used), tempfile.TemporaryDirectory() as work, redirect_stderr(StringIO()):
                def snapshot(_url, destination, _maximum, *, timeout):
                    if fallback_used:
                        self.curl_failed()
                    destination.write_bytes(b"unreviewed snapshot release")

                def archive(_url, destination, _maximum, *, timeout):
                    destination.write_bytes(b"unreviewed archive release")

                with patch.object(pilot, "fetch", side_effect=snapshot), patch.object(inputs, "fetch", side_effect=archive) as fallback, \
                        patch.object(inputs, "command") as gpgv:
                    with self.assertRaisesRegex(RuntimeError, "reviewed exact InRelease bytes differ"):
                        inputs.acquire_signed_release(Path(work), "noble", "arm64", "arm64/prior/noble")
                    self.assertEqual(fallback.call_count, int(fallback_used))
                    gpgv.assert_not_called()

    def test_deb_transfer_falls_back_to_the_matching_pool_and_checks_exact_bytes(self):
        data = b"reviewed native DEB"
        for arch, origin in (("amd64", "https://archive.ubuntu.com/ubuntu"), ("arm64", "https://ports.ubuntu.com/ubuntu-ports")):
            with self.subTest(arch=arch), tempfile.TemporaryDirectory() as work:
                resource = f"pool/main/o/openvswitch/openvswitch-common_3.3.9-0ubuntu0.24.04.1_{arch}.deb"
                package = {"archive_filename": resource, "size": len(data), "sha256": hashlib.sha256(data).hexdigest()}
                destination = Path(work) / "openvswitch-common.deb"
                attempts = []

                def transfer(url, path, maximum, *, timeout):
                    self.assertEqual((path, maximum), (destination, len(data)))
                    self.assertFalse(path.exists())
                    attempts.append((url, timeout))
                    if url.startswith(inputs.ARCHIVE):
                        path.write_bytes(b"incomplete")
                        self.curl_failed()
                    path.write_bytes(data)

                with patch.object(pilot, "fetch", side_effect=transfer), redirect_stderr(StringIO()):
                    inputs.acquire_ubuntu_deb(destination, package, arch, f"{arch}/candidate/noble-updates", timeout=510)
                self.assertEqual(attempts, [(f"{inputs.ARCHIVE}/{resource}", 510), (f"{origin}/{resource}", 60)])
                self.assertEqual(destination.read_bytes(), data)

    def test_deb_fallback_never_substitutes_bytes_or_bypasses_tls_failure(self):
        resource = "pool/main/o/openvswitch/openvswitch-common_3.3.9-0ubuntu0.24.04.1_arm64.deb"
        package = {"archive_filename": resource, "size": 3, "sha256": hashlib.sha256(b"pin").hexdigest()}
        with tempfile.TemporaryDirectory() as work, redirect_stderr(StringIO()):
            destination = Path(work) / "openvswitch-common.deb"

            for snapshot_fails in (False, True):
                def wrong_bytes(url, path, maximum, *, timeout):
                    if snapshot_fails and url.startswith(inputs.ARCHIVE):
                        self.curl_failed()
                    path.write_bytes(b"bad")

                with self.subTest(snapshot_fails=snapshot_fails), patch.object(pilot, "fetch", side_effect=wrong_bytes) as fetch:
                    with self.assertRaisesRegex(RuntimeError, "downloaded DEB differs from authenticated index"):
                        inputs.acquire_ubuntu_deb(destination, package, "arm64", "arm64/candidate/noble-updates", timeout=510)
                    self.assertEqual(fetch.call_count, 2 if snapshot_fails else 1)

            with patch.object(pilot, "fetch", side_effect=lambda *_args, **_kwargs: self.curl_failed(60)) as fetch:
                with self.assertRaisesRegex(RuntimeError, "transfer failed \\(curl 60\\)"):
                    inputs.acquire_ubuntu_deb(destination, package, "arm64", "arm64/candidate/noble-updates", timeout=510)
                fetch.assert_called_once()


if __name__ == "__main__":
    unittest.main()
