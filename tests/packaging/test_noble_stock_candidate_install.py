"""Failure reasons for the opt-in stock install admission and package evidence."""

from contextlib import ExitStack
import json
from pathlib import Path
from types import SimpleNamespace
import tempfile
import unittest
from unittest.mock import patch

import noble_stock_candidate_install as install


ARCH = "amd64"
BOOT = "74824ec2-b171-4e1d-9646-291e66064eae"


def baseline():
    return "".join(f"Package: {name}\nStatus: install ok installed\nArchitecture: {ARCH}\nVersion: 1.0\n\n"
                   for name in sorted(install.apt.PREREQUISITES)).encode()


def packages():
    candidate = {name: install.apt.package_row(name, install.apt.TARGET, ARCH, "o/openvswitch", "noble-updates", 1, "0" * 64)
                 for name in install.apt.OVS}
    return {**candidate, **install.apt.extra_rows(ARCH)}


def simulation(raw, rows):
    actions = [{"action": action, "package": name, "version": row["version"], "architecture": row["architecture"]}
               for action in ("Inst", "Conf") for name, row in rows.items()]
    actions = json.loads(json.dumps(actions))
    digest = install.apt.digest(json.dumps(actions, separators=(",", ":"), sort_keys=True).encode())
    return {"architecture": ARCH, "boot_id": BOOT, "simulated_only": True, "scope": install.apt.SCOPE,
            "stock_receipt_sha256": install.apt.STOCK_PINS[ARCH], "dpkg_status_sha256": install.apt.digest(raw),
            "dpkg_status_after_sha256": install.apt.digest(raw), "actions": actions, "actions_sha256": digest}


class InstallAdmissionTests(unittest.TestCase):
    def test_host_without_opt_in_rejects_before_work(self):
        with patch.dict("os.environ", {}, clear=True), patch.object(install, "build_install_inputs") as build:
            with self.assertRaisesRegex(ValueError, "opt-in hosted repository runner"):
                install.run_host(SimpleNamespace(arch=ARCH))
            build.assert_not_called()

    def test_guest_rejection_occurs_before_service_fences_or_dpkg(self):
        with (patch.object(install, "guest_guard", side_effect=ValueError("dedicated disposable stock-install admission differs")),
              patch.object(install, "fences") as fences, patch.object(install, "command") as command):
            with self.assertRaisesRegex(ValueError, "stock-install admission"):
                install.guest_install("a" * 32, {})
            fences.assert_not_called()
            command.assert_not_called()

    def test_existing_policy_runtime_mask_and_dangling_conffile_are_refused(self):
        conflicting = (install.POLICY, install.UNIT_ROOTS[1] / install.UNITS[0], install.PRISTINE[0])
        for occupied in conflicting:
            with self.subTest(occupied=occupied), patch.object(install.os.path, "lexists", side_effect=lambda path: path == occupied):
                with self.assertRaisesRegex(ValueError, "pre-existing OVS service or configuration"):
                    install.pristine_service_paths()

    def test_resolver_plan_must_match_reviewed_hash_and_raw_live_dpkg(self):
        raw, rows = baseline(), packages()
        plan = simulation(raw, rows)
        with self.assertRaisesRegex(ValueError, "reviewed native witness"):
            install.install_order(plan, ARCH, BOOT, raw, rows)
        with patch.dict(install.OBSERVED, amd64=plan["actions_sha256"]):
            self.assertEqual(install.install_order(plan, ARCH, BOOT, raw, rows), list(rows))
            for changed in ({**plan, "boot_id": "elsewhere"}, {**plan, "dpkg_status_after_sha256": "0" * 64}):
                with self.assertRaisesRegex(ValueError, "current native dpkg bytes"):
                    install.install_order(changed, ARCH, BOOT, raw, rows)
            with self.assertRaisesRegex(ValueError, "current native dpkg bytes"):
                install.install_order(plan, ARCH, BOOT, raw + b"\n", rows)
            with self.assertRaisesRegex(ValueError, "reviewed native witness"):
                install.install_order({**plan, "actions": plan["actions"][:-1]}, ARCH, BOOT, raw, rows)

    def test_dpkg_delta_refuses_removal_new_external_package_wrong_arch_and_upgrade(self):
        prior, rows = install.inventory(baseline(), ARCH), packages()
        additions = {(name, row["architecture"]): ("install ok installed", row["version"]) for name, row in rows.items()}
        expected = {**prior, **additions}
        self.assertEqual(install.require_exact_additions(prior, expected, rows), additions)
        package = next(iter(prior))
        missing = dict(expected)
        missing.pop(package)
        changed = {**expected, package: ("install ok installed", "2.0")}
        for after in (missing, changed):
            with self.assertRaisesRegex(ValueError, "existing dpkg package state changed"):
                install.require_exact_additions(prior, after, rows)
        wrong_arch = dict(expected)
        wrong_arch[("python3-sortedcontainers", ARCH)] = wrong_arch.pop(("python3-sortedcontainers", "all"))
        for after in (wrong_arch, {**expected, ("extra", ARCH): ("install ok installed", "1.0")}):
            with self.assertRaisesRegex(ValueError, "exact seven"):
                install.require_exact_additions(prior, after, rows)

    def test_unsettled_status_fails_even_for_matching_version(self):
        with self.assertRaisesRegex(ValueError, "unsettled"):
            install.inventory(baseline().replace(b"ok installed", b"ok unpacked", 1), ARCH)

    def test_last_status_check_aborts_before_dpkg_install(self):
        raw, rows = baseline(), packages()
        manifest = b"{}"
        plan = simulation(raw, rows)
        identity = {"architecture": ARCH, "boot_id": BOOT, "input_manifest_sha256": install.apt.digest(manifest)}
        with tempfile.TemporaryDirectory() as directory, ExitStack() as mocks:
            scope = Path(directory)
            def mock(obj, function, **kwargs):
                return mocks.enter_context(patch.object(obj, function, **kwargs))
            mock(install, "ROOT", new=scope)
            mock(install, "guest_guard")
            mock(install, "pristine_service_paths")
            mock(install, "read_regular", return_value=manifest)
            mock(install, "write_new")
            mock(install, "fences", return_value={"policy_exit": 101})
            mock(install.apt, "read_bounded", return_value=b"reviewed")
            mock(install.apt, "pinned_rows", return_value=rows)
            mock(install.apt, "publish_and_probe", return_value=plan)
            mock(install.apt, "read_status", side_effect=[((1,), raw), ((1,), raw + b"\n")])
            mock(install.apt, "signed_bytes", return_value=b"signed")
            mock(install.apt, "current_boot", return_value=BOOT)
            mocks.enter_context(patch.dict(install.OBSERVED, amd64=plan["actions_sha256"]))
            command = mock(install, "command", return_value=b"")
            with self.assertRaisesRegex(ValueError, "changed before mutation"):
                install.guest_install("a" * 32, identity)
            self.assertEqual([call.args[0] for call in command.call_args_list], [["/usr/bin/dpkg", "--audit"]])


if __name__ == "__main__":
    unittest.main()
