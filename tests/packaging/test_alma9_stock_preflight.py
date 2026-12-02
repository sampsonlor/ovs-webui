import ast
from copy import deepcopy
import hashlib
import io
from pathlib import Path
import subprocess
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import alma9_stock_preflight as stock


BOOT = "abcdef01-1234-4567-89ab-abcdef012345"
COMMIT = "c" * 40


def result(code, text=b""):
    return subprocess.CompletedProcess([], code, text, b"")


class StockPreflightTests(unittest.TestCase):
    def test_stock_cloud_metadata_is_frozen_for_each_reviewed_architecture(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory).resolve()
            for arch in stock.assets.NATIVE_ARCH:
                with self.subTest(arch=arch):
                    checksum, signature = stock.stage_cloud_metadata(work, arch)
                    stock.assets.verify_cloud_metadata(checksum.read_text(encoding="ascii"), arch)
                    self.assertEqual(stock.digest(signature), stock.CLOUD_METADATA_SHA256[arch]["CHECKSUM.asc"])
                    other = "arm64" if arch == "amd64" else "amd64"
                    with self.assertRaisesRegex(ValueError, "cloud image record differs"):
                        stock.assets.verify_cloud_metadata(checksum.read_text(encoding="ascii"), other)

    def test_stock_cloud_metadata_rejects_modified_detached_signature(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory).resolve()
            native = stock.assets.NATIVE_ARCH["amd64"]
            fixture = work / "fixtures" / native
            fixture.mkdir(parents=True)
            original = stock.CLOUD_FIXTURES / native
            (fixture / "CHECKSUM").write_bytes((original / "CHECKSUM").read_bytes())
            (fixture / "CHECKSUM.asc").write_bytes((original / "CHECKSUM.asc").read_bytes() + b"\n")
            with patch.object(stock, "CLOUD_FIXTURES", fixture.parent), \
                    self.assertRaisesRegex(RuntimeError, "cloud metadata bytes differ"):
                stock.stage_cloud_metadata(work, "amd64")

    def test_stock_readiness_surfaces_early_qemu_exit_before_ssh(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            (work / "qemu.log").write_bytes(b"qemu-system-aarch64: -sandbox: seccomp support is disabled\n")
            with patch.object(stock.vm, "guest") as guest, self.assertRaises(RuntimeError) as error:
                stock.wait_identity(SimpleNamespace(poll=lambda: 1), work, 35487, "a" * 32, "arm64")
            guest.assert_not_called()
            self.assertEqual(str(error.exception),
                             "QEMU exited before Alma stock SSH was ready (exit=1, category=seccomp-initialization)")

    def test_arm_firmware_reads_only_one_pinned_archive_asset(self):
        name = stock.firmware.FIRMWARE_PACKAGE
        version = stock.firmware.FIRMWARE_VERSION
        assets = {"code": {"filename": "AAVMF_CODE.fd", "sha256": "a" * 64},
                  "vars": {"filename": "AAVMF_VARS.fd", "sha256": "b" * 64},
                  "package": {"name": name, "version": version}}
        work = Path("scratch")
        with patch.object(stock.firmware, "ubuntu_sources", return_value="trusted source", create=True), \
                patch.object(stock.firmware, "download_archive_packages", return_value={name: {"version": version}}, create=True) as download, \
                patch.object(stock.firmware, "stage_firmware", return_value=([], assets)) as stage, \
                patch.object(stock.vm, "copy_verified") as copy:
            self.assertIsNone(stock.prepare_firmware(work, "amd64"))
            download.assert_not_called()
            self.assertEqual(stock.prepare_firmware(work, "arm64"), assets)
            download.assert_called_once_with(work, "arm64", "ubuntu", "trusted source", {name: version})
            stage.assert_called_once_with(work, {"version": version})
            self.assertEqual([call.args[1].name for call in copy.call_args_list], ["firmware-code.fd", "firmware-vars.fd"])

    def test_guest_identity_is_exact_and_needs_no_python(self):
        nonce = "a" * 32
        for arch, native in stock.assets.NATIVE_ARCH.items():
            original = f'{native}\novs-webui-package-ci-aaaaaaaa\n{"1" * 32}\n{BOOT}\nID="almalinux"\nVERSION_ID="9.9"\n'
            self.assertEqual(stock.parse_identity(original.encode(), nonce, arch)["boot_id"], BOOT)
            for changed in (original.replace(native, "unsupported"), original.replace("9.9", "9.8"), original + "ID=almalinux\n",
                            original.replace("aaaaaaaa", "bbbbbbbb")):
                with self.assertRaises(RuntimeError):
                    stock.parse_identity(changed.encode(), nonce, arch)
        self.assertNotIn("python", stock.GUEST_IDENTITY)
        ast.parse(stock.GUEST_PYTHON, feature_version=(3, 9))

    def test_rpm_archive_probe_checks_exact_file_without_extracting_paths(self):
        key = b"fixture key bytes"

        def archive(path, data, *, duplicate=False):
            output = io.BytesIO()
            with tarfile.open(fileobj=output, mode="w:gz") as tar:
                item = tarfile.TarInfo(path)
                item.size = len(data)
                tar.addfile(item, io.BytesIO(data))
                if duplicate:
                    tar.addfile(item, io.BytesIO(data))
            return output.getvalue()

        with patch.object(stock, "KEY_SHA256", hashlib.sha256(key).hexdigest()):
            signed = archive("./" + stock.KEY_MEMBER, key)
            self.assertTrue(stock.valid_archive_output(signed))
            for wrong in (archive(stock.KEY_MEMBER, b"other bytes"), archive(stock.KEY_MEMBER, key, duplicate=True),
                          archive("../" + stock.KEY_MEMBER, key), signed[:-8], bytes(stock.PROBE_OUTPUT + 1)):
                self.assertFalse(stock.valid_archive_output(wrong))

    def test_loader_cache_requires_a_real_native_elf(self):
        def remote(args):
            if args[0] == stock.TOOLS["ldconfig"]:
                return result(0, b"\tlibc.so.6 (libc6,x86-64) => /lib64/libc.so.6\n"
                                 b"\tlibssl.so.3 (libc6) => /lib/libssl.so.3\n"
                                 b"\tlibunbound.so.8 (libc6) => /lib64/libunbound.so.8\n")
            native = b"\x7fELF\x02\x01" + bytes(12) + b"\x3e\x00"
            if args[-1].endswith("libc.so.6"):
                return result(0, native.hex(" ").encode())
            self.assertEqual(args[-1], "/lib64/libunbound.so.8")
            return result(1)

        self.assertEqual(stock.observe_libraries(remote, "amd64", ("libc.so.6", "libssl.so.3", "libunbound.so.8", "libnuma.so.1")),
                         {"libc.so.6": "native-file", "libssl.so.3": "unavailable", "libunbound.so.8": "unavailable", "libnuma.so.1": "missing"})

    def test_missing_python_and_archive_tool_remain_separate_from_enforcement(self):
        def remote(args, stdin=None):
            self.assertIsNone(stdin)
            if args[0] == "/bin/sh":
                return result(0, b"0\n" * len(stock.TOOLS))
            self.assertEqual(args, ["/usr/bin/cat", "/sys/fs/selinux/enforce"])
            return result(0, b"1\n")

        observed = stock.observe_stock(remote, "amd64", Path("unopened-test-probe.rpm"))
        self.assertEqual(observed["python"]["state"], "missing")
        self.assertEqual(observed["rpm2archive_stdin"], "missing")
        self.assertEqual(observed["installed_rpms"], {"state": "missing", "nevra": []})
        self.assertEqual(observed["selinux"]["kernel_mode"], "enforcing")
        self.assertFalse(observed["selinux"]["enforcing_verified"])
        self.assertTrue(all(state == "unknown" for state in observed["dependencies_in_loader_cache"].values()))

    def test_native_rpm_inventory_is_bounded_sorted_and_package_only(self):
        for arch, native in stock.assets.NATIVE_ARCH.items():
            multilib = b"glibc\t0\t2.34\t231.el9.i686\ti686\n" if arch == "amd64" else b""
            data = (f"rpm\t0\t4.16.1.3\t43.el9_9\t{native}\n"
                    f"kernel\t0\t5.14.0\t611.el9\t{native}\n"
                    "gpg-pubkey\t0\td36cb86c\t61e4ff49\t(none)\n"
                    "ca-certificates\t1\t2026.2.90\t1.el9\tnoarch\n"
                    f"kernel\t0\t5.14.0\t610.el9\t{native}\n").encode() + multilib

            def query(args):
                self.assertEqual(args[-6:], [str(stock.RPMDB_OUTPUT + 1), stock.TOOLS["rpm"], "--noplugins", "-qa", "--qf", stock.RPM_QUERY_FORMAT])
                self.assertEqual(args[:4], ["/usr/bin/bash", "-o", "pipefail", "-c"])
                return result(0, data)

            inventory = stock.observe_installed_rpms(query, arch, "present")
            self.assertEqual(inventory["state"], "observed")
            self.assertTrue(stock.valid_installed_rpms(inventory["nevra"], arch))
            names = [row["name"] for row in inventory["nevra"]]
            self.assertEqual(names, ["ca-certificates"] + (["glibc"] if multilib else []) + ["kernel", "kernel", "rpm"])
            self.assertEqual(inventory["nevra"][0]["epoch"], 1)
            self.assertEqual(inventory["nevra"][-2]["release"], "611.el9")
            self.assertEqual(inventory["nevra"][-1]["epoch"], 0)

    def test_rpm_inventory_does_not_publish_partial_or_invalid_rows(self):
        rpm = b"rpm\t0\t4.16.1.3\t43.el9_9\tx86_64\n"
        for output in (b"", rpm[:-1], rpm + rpm, rpm.replace(b"x86_64", b"aarch64"), rpm.replace(b"\t0\t", b"\t00\t"),
                       rpm.replace(b"\t0\t", b"\t4294967296\t"), rpm.replace(b"\t43.el9_9\t", b"\t\xff\t"),
                       rpm + b"unverified host details\n", rpm * (stock.MAX_INSTALLED_RPMS + 1), b"a" * (stock.RPMDB_OUTPUT + 1)):
            with self.subTest(head=output[:32], size=len(output)):
                self.assertEqual(stock.observe_installed_rpms(lambda _: result(0, output), "amd64", "present"),
                                 {"state": "unavailable", "nevra": []})
        self.assertEqual(stock.observe_installed_rpms(lambda _: result(141, rpm), "amd64", "present"),
                         {"state": "unavailable", "nevra": []})

    def test_stock_report_is_bound_to_its_architecture_source_and_rpm(self):
        arch = "amd64"
        with tempfile.TemporaryDirectory() as tmp:
            observed = stock.observe_stock(lambda args: result(0, b"0\n" * len(stock.TOOLS)) if args[0] == "/bin/sh" else result(1),
                                           arch, Path(tmp) / "unused-probe.rpm")
        report = {"format": stock.REPORT_FORMAT, "scope": "stock-preflight", "commit": COMMIT, "architecture": arch,
                  "distribution": "almalinux", "release": "9.9", "boot_id": BOOT, "uefi": None, "observations": observed,
                  "image": {"filename": stock.assets.image_name(arch), "sha256": stock.assets.IMAGE_SHA256[arch],
                            "signer": stock.assets.ALMA_KEY, "signature_date": stock.assets.SIGNATURE_DATE, "raw_sha256": "d" * 64},
                  "probe_rpm": {"filename": "almalinux-gpg-keys-9.9-1.el9.x86_64.rpm", "sha256": stock.PROBE_RPM_SHA256[arch],
                                "signer": stock.assets.ALMA_KEY}}
        stock.validate_report(report, arch, COMMIT)
        refreshed = deepcopy(report)
        refreshed["image"]["signature_date"] = stock.CLOUD_SIGNATURE_DATE
        stock.validate_report(refreshed, arch, COMMIT)
        refreshed["image"]["signature_date"] = "2000-01-01"
        with self.assertRaisesRegex(RuntimeError, "stock image report provenance differs"):
            stock.validate_report(refreshed, arch, COMMIT)
        for key, value in (("scope", "rpm-lifecycle"), ("commit", "f" * 40), ("architecture", "arm64")):
            with self.assertRaisesRegex(RuntimeError, "scope or revision differs"):
                stock.validate_report(dict(report, **{key: value}), arch, COMMIT)
        changed = deepcopy(report)
        changed["observations"]["selinux"]["enforcing_verified"] = True
        with self.assertRaisesRegex(RuntimeError, "SELinux observation coverage differs"):
            stock.validate_report(changed, arch, COMMIT)

        changed = deepcopy(report)
        changed["observations"]["tools"]["rpm"] = "present"
        rpm = {"name": "rpm", "epoch": 0, "version": "4.16.1.3", "release": "43.el9_9", "arch": "x86_64"}
        package = {**rpm, "name": "ca-certificates", "epoch": 1, "version": "2026.2.90", "arch": "noarch"}
        changed["observations"]["installed_rpms"] = {"state": "observed", "nevra": [package, rpm]}
        stock.validate_report(changed, arch, COMMIT)
        for evidence in ({"state": "missing", "nevra": []}, {"state": "unavailable", "nevra": [rpm]},
                         {"state": "observed", "nevra": []}, {"state": "observed", "nevra": [rpm, package]},
                         {"state": "observed", "nevra": [rpm, rpm]}, {"state": "observed", "nevra": [{**rpm, "epoch": False}]},
                         {"state": "observed", "nevra": [{**rpm, "arch": "aarch64"}]},
                         {"state": "observed", "nevra": [{**rpm, "path": "/etc/example"}]}):
            with self.subTest(evidence=evidence):
                changed["observations"]["installed_rpms"] = evidence
                with self.assertRaisesRegex(RuntimeError, "stock installed RPM evidence differs"):
                    stock.validate_report(changed, arch, COMMIT)
        changed["observations"]["installed_rpms"] = {"state": "unavailable", "nevra": []}
        stock.validate_report(changed, arch, COMMIT)
