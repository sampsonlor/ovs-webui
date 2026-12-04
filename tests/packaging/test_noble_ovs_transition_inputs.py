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


class SnapshotIndexTransportTests(unittest.TestCase):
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

                    with patch.object(inputs, "fetch", side_effect=transfer), redirect_stderr(StringIO()) as stderr:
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

            with patch.object(inputs, "fetch", side_effect=corrupt) as transfer:
                with self.assertRaisesRegex(RuntimeError, "signed compressed Packages differs"):
                    inputs.acquire_signed_index(Path(work), document, POCKET, ARCH, coordinate)
                transfer.assert_called_once()

        for advertisement in ("", "Acquire-By-Hash: no\n", "Acquire-By-Hash: yes\nAcquire-By-Hash: yes\n"):
            with self.subTest(advertisement=advertisement), tempfile.TemporaryDirectory() as work:
                document, _, _, _ = self.index(POCKET, ARCH, by_hash=advertisement)
                with patch.object(inputs, "fetch", side_effect=lambda *_args, **_kw: self.curl_failed()) as transfer:
                    with self.assertRaisesRegex(inputs.SnapshotTransportError, f"{coordinate}: .*transfer failed"):
                        inputs.acquire_signed_index(Path(work), document, POCKET, ARCH, coordinate)
                    transfer.assert_called_once()

    def test_tls_and_size_limit_failures_are_not_transport_fallbacks(self):
        document, _, _, _ = self.index(POCKET, ARCH)
        for code in (60, 63):
            with self.subTest(curl=code), tempfile.TemporaryDirectory() as work:
                with patch.object(inputs, "fetch", side_effect=lambda *_args, **_kw: self.curl_failed(code)) as fetch:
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

        with tempfile.TemporaryDirectory() as work, patch.object(inputs, "fetch", side_effect=transfer) as fetch, redirect_stderr(StringIO()):
            with self.assertRaisesRegex(RuntimeError, "signed compressed Packages differs"):
                inputs.acquire_signed_index(Path(work), document, POCKET, ARCH, f"{ARCH}/prior/{POCKET}")
            self.assertEqual(fetch.call_count, 2)

    def test_release_download_names_exact_object_and_does_not_choose_another_source(self):
        coordinate = f"{ARCH}/prior/{POCKET}"
        resource = f"dists/{POCKET}/InRelease"
        with patch.object(inputs, "fetch", side_effect=lambda *_args, **_kw: self.curl_failed()) as fetch:
            with self.assertRaisesRegex(inputs.SnapshotTransportError, f"{coordinate}: {resource}"):
                inputs.snapshot_fetch(resource, Path("InRelease"), inputs.MAX_RELEASE, coordinate)
            fetch.assert_called_once_with(f"{inputs.ARCHIVE}/{resource}", Path("InRelease"), inputs.MAX_RELEASE, timeout=510)


if __name__ == "__main__":
    unittest.main()
