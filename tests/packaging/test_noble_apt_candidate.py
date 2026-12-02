import json
from pathlib import Path
from types import SimpleNamespace
import tempfile
import unittest
from unittest.mock import patch

import noble_apt_candidate as setup


def sample_rows(arch):
    ovs = {name: setup.package_row(name, setup.TARGET, arch, "o/openvswitch", "noble-updates", 1, "0" * 64)
           for name in setup.OVS}
    return {**ovs, **setup.extra_rows(arch)}


def clean_status(arch):
    return "".join(f"Package: {name}\nStatus: install ok installed\nArchitecture: {arch}\nVersion: 1:1~foo-1\n\n"
                   for name in sorted(setup.PREREQUISITES)).encode()


def clean_plan(rows, paths):
    lines = ["Reading package lists...", "Building dependency tree...", "Reading state information...",
             *[f"Note, selecting '{name}' instead of '{path}'" for name, path in paths.items()],
             "Suggested packages:", "  openvswitch-doc python-sortedcontainers-doc",
             "The following NEW packages will be installed:", "  " + " ".join(rows),
             "0 upgraded, 7 newly installed, 0 to remove and 0 not upgraded."]
    for action in ("Inst", "Conf"):
        for name, row in rows.items():
            lines.append(f"{action} {name} ({row['version']} local-deb [{row['architecture']}])")
    return ("\n".join(lines) + "\n").encode()


class SetupAdmissionTest(unittest.TestCase):
    def test_exact_native_and_arch_all_activity(self):
        for arch in setup.MACHINE:
            with self.subTest(arch=arch):
                rows = sample_rows(arch)
                paths = {name: Path("/var/tmp/setup") / row["basename"] for name, row in rows.items()}
                actions = setup.parse_plan(clean_plan(rows, paths), arch, rows, paths)
                self.assertEqual(len(actions), 14)
                all_actions = [event for event in actions if event["package"] == "python3-sortedcontainers"]
                self.assertEqual([event["architecture"] for event in all_actions], ["all", "all"])

    def test_reject_missing_duplicate_or_external_plan_operations(self):
        arch = "arm64"
        rows = sample_rows(arch)
        paths = {name: "/tmp/" + row["basename"] for name, row in rows.items()}
        good = clean_plan(rows, paths)
        last = good.splitlines(keepends=True)[-1]
        for changed in (good[:-len(last)], good + last, good + b"Remv libc6 [2.38]\n",
                        good.replace(b"7 newly installed", b"0 newly installed"),
                        good.replace(b"local-deb", b"Ubuntu:noble"),
                        good.replace(b"local-deb [arm64]", b"local-deb [amd64]"),
                        good.replace(b"Note, selecting", b"Warning, selecting"),
                        good.replace(b"openvswitch-doc", b"unreviewed-package"),
                        good.replace(b"Inst openvswitch-common (", b"Inst openvswitch-common [3.3.0] (")):
            with self.subTest(changed=changed[:80]), self.assertRaises(ValueError):
                setup.parse_plan(changed, arch, rows, paths)

    def test_clean_vanilla_status_both_architectures(self):
        for arch in setup.MACHINE:
            with self.subTest(arch=arch):
                setup.parse_status(clean_status(arch), arch, set(sample_rows(arch)))

    def test_reject_partial_foreign_residual_and_missing_status(self):
        native = clean_status("amd64")
        residue = b"Package: python3-openvswitch\nStatus: deinstall ok config-files\nArchitecture: amd64\n"
        for raw in (native + residue, native.replace(b"ok installed", b"ok unpacked", 1),
                    native + native, native.replace(b"amd64", b"arm64", 1), native.split(b"\n\n", 1)[1]):
            with self.subTest(raw=raw[:80]), self.assertRaises(ValueError):
                setup.parse_status(raw, "amd64", set(sample_rows("amd64")))

    def test_mount_requires_single_fixed_readonly_tmpfs(self):
        row = b"21 11 0:2 / /mnt/ovs-noble-apt-fixture ro,nosuid,nodev,noexec - tmpfs noble-apt-inputs ro\n"
        self.assertTrue(setup.readonly_mount(row))
        self.assertFalse(setup.readonly_mount(row + row))
        self.assertFalse(setup.readonly_mount(row.replace(b"ro,", b"rw,")))
        self.assertFalse(setup.readonly_mount(row.replace(b"tmpfs", b"ext4")))
        self.assertFalse(setup.readonly_mount(row.replace(b",noexec", b"")))

    def test_stock_receipt_digest_architecture_and_pair_are_bound(self):
        rows = sample_rows("amd64")
        daemon = "1" * 64
        packages = {name: {"Package": name, "Version": setup.TARGET, "Architecture": "amd64",
                           "Size": rows[name]["size"], "SHA256": rows[name]["sha256"], "Filename": rows[name]["path"],
                           "control_and_payload_sha256_verified": True} for name in setup.OVS}
        receipt = {"format": 1, "scope": "signed-noble-stock-apt-inputs-only", "snapshot": setup.SNAPSHOT,
                   "architecture": "amd64", "daemon_input_manifest_sha256": daemon,
                   "slots": {"candidate": {"version": setup.TARGET, "pocket": "noble-updates", "signer": setup.SIGNER,
                                            "packages": packages}}}
        raw = json.dumps(receipt).encode()
        with patch.dict(setup.STOCK_PINS, amd64=setup.digest(raw), arm64=setup.digest(raw)):
            self.assertEqual(setup.pinned_rows(raw, "amd64", daemon), rows)
            for blob, arch, paired in ((raw + b" ", "amd64", daemon), (raw, "arm64", daemon),
                                       (raw, "amd64", "0" * 64)):
                with self.assertRaises(ValueError):
                    setup.pinned_rows(blob, arch, paired)

    def test_host_media_layout_matches_all_guest_publication_paths(self):
        arch = "amd64"
        rows = sample_rows(arch)
        staged = Path("artifacts/signed/candidate")
        libraries = Path("artifacts/libraries")
        shared = {
            "candidate-openvswitch-common": staged / "openvswitch-common.deb",
            "candidate-openvswitch-switch": staged / "openvswitch-switch.deb",
            "libevent-2.1-7t64": libraries / "libevent-2.1-7t64.deb",
            "libunbound8": libraries / "libunbound8.deb",
            "libxdp1": libraries / "libxdp1.deb",
        }

        def medium_inputs():
            layout = {key: (path.as_posix(), 4 << 20) for key, path in shared.items()}
            inputs = {key: (path, rows[key.removeprefix("candidate-")]["sha256"]) for key, path in shared.items()}
            return layout, inputs

        layout, inputs = medium_inputs()
        boot_manifest = b"paired daemon proof"
        with (
            patch.object(setup, "read_bounded", return_value=boot_manifest),
            patch.object(setup, "pinned_rows", return_value=rows),
            patch.object(setup, "signed_bytes"),
            patch("ubuntu_qemu_pilot.fetch") as fetch,
        ):
            setup.add_inputs(Path("work"), arch, Path("signed"), setup.digest(boot_manifest), layout, inputs)
            self.assertEqual(fetch.call_count, 1)
            guest = setup.fixture_sources(staged, rows)
            self.assertEqual(set(guest), set(rows))
            self.assertEqual({path.as_posix() for path in guest.values()},
                             {path for key, (path, _) in layout.items()
                              if key not in (setup.STOCK_RECEIPT, "noble_apt_candidate.py")})
            layout, inputs = medium_inputs()
            layout["libunbound8"] = ((staged / "libunbound8.deb").as_posix(), 4 << 20)
            with self.assertRaisesRegex(ValueError, "input differs"):
                setup.add_inputs(Path("work"), arch, Path("signed"), setup.digest(boot_manifest), layout, inputs)

    def test_signed_bytes_match_the_reviewed_size_and_digest(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "fixture.deb"
            path.write_bytes(b"one")
            row = {"size": 3, "sha256": setup.digest(b"one")}
            self.assertEqual(setup.signed_bytes(path, row), b"one")
            path.write_bytes(b"two")
            with self.assertRaises(ValueError):
                setup.signed_bytes(path, row)

    def test_probe_rejects_raw_dpkg_change_even_for_equal_shaped_inventory(self):
        arch = "amd64"
        rows = sample_rows(arch)
        raw = clean_status(arch)
        proof = [((1,), raw), ((1,), raw.replace(b"1:1~foo-1", b"1:2~foo-1", 1))]
        with tempfile.TemporaryDirectory() as directory, patch.object(setup, "SCRATCH", Path(directory)), \
                patch.object(setup, "guard_probe", return_value="kvm"), patch.object(setup, "trusted_path"), \
                patch.object(setup, "read_bounded", return_value=b"receipt"), \
                patch.object(setup, "pinned_rows", return_value=rows), \
                patch.object(setup, "mounted_state", return_value=("mounted",)), \
                patch.object(setup, "read_status", side_effect=proof), \
                patch.object(setup, "current_boot", return_value="boot"), \
                patch.object(setup, "simulate", return_value=("apt 2.7.14 (amd64)", "0" * 64, [])):
            with self.assertRaisesRegex(ValueError, "status changed"):
                setup.probe(arch, "boot", "1" * 64)

    def test_apt_flags_use_private_state_cache_and_sources(self):
        arch = "amd64"
        rows = sample_rows(arch)
        version = SimpleNamespace(stdout=b"apt 2.7.14 (amd64)\nSupported modules:\n", stderr=b"")
        invocations = []

        def run(args, **kw):
            invocations.append((args, kw))
            if args[1:] == ["--version"]:
                return version
            paths = {name: Path(kw["cwd"]) / "packages" / row["basename"] for name, row in rows.items()}
            kw["stdout"].write(clean_plan(rows, paths))
            return SimpleNamespace(returncode=0)

        with tempfile.TemporaryDirectory() as directory, patch.object(setup, "signed_bytes", return_value=b"deb"), \
                patch.object(setup.subprocess, "run", side_effect=run):
            path = Path(directory)
            with patch.dict("sys.modules", resource=SimpleNamespace()):
                apt, _, actions = setup.simulate(path, arch, rows, clean_status(arch))
            args, kw = invocations[-1]
            self.assertEqual(apt, "apt 2.7.14 (amd64)")
            self.assertEqual(len(actions), 14)
            self.assertEqual(args[1:7], ["--simulate", "--assume-no", "--no-download", "--no-remove",
                                         "--no-install-recommends", "--no-install-suggests"])
            self.assertIn(f"Dir::State::status={path / 'dpkg-status'}", args)
            self.assertIn(f"Dir::Cache::archives={path / 'cache/archives'}", args)
            self.assertIn("Dir::Etc::sourcelist=/dev/null", args)
            self.assertEqual(kw["env"]["APT_CONFIG"], str(path / "simulation.conf"))
            self.assertEqual(len(list((path / "cache/archives").glob("*.deb"))), 7)


if __name__ == "__main__":
    unittest.main()
