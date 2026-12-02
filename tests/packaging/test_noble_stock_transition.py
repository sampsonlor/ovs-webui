from dataclasses import asdict
from pathlib import Path
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import noble_stock_transition as runner
import noble_stock_transition_planner as planner


ARCH = "amd64"
BOOT = "9f6f378b-21cf-43c5-9d08-438e1f9b5fa8"


def identity():
    return {**asdict(runner.admission.GuestIdentity(ARCH, "1"*32, "a"*64, BOOT)), "input_manifest_sha256": "b"*64}


def rows(mode):
    version = planner.PRIOR[ARCH][1] if mode == "setup-prior" else runner.apt.TARGET
    selected = {name: runner.apt.package_row(name, version, ARCH, "o/openvswitch", "noble-updates", 1, "c"*64)
                for name in runner.apt.OVS}
    if mode == "setup-prior":
        selected.update(runner.apt.extra_rows(ARCH))
    return selected


def plan(mode, dpkg_sha="d"*64):
    restore = identity()
    members = rows(mode)
    actions = [{"action": operation, "package": name, "architecture": row["architecture"], "version": row["version"]}
               for operation in ("Inst", "Conf") for name, row in members.items()]
    return {"scope": planner.PLAN_SCOPE, "architecture": ARCH, "direction": mode, "snapshot": runner.apt.SNAPSHOT,
            "boot_id": BOOT, "overlay_sha256": restore["overlay_sha256"], "daemon_manifest_sha256": restore["input_manifest_sha256"],
            "stock_receipt_sha256": runner.apt.STOCK_PINS[ARCH], "input_sha256": {k:v["sha256"] for k,v in members.items()},
            "actions_sha256": runner.apt.digest(runner.admission.canonical(actions)), "actions": actions,
            "dpkg_status_sha256": dpkg_sha, "native_output_sha256": "e"*64, "apt": "apt 2.8.3 (amd64)"}


def upgrade_output():
    packages = rows("upgrade")
    events = ["Reading package lists...", "Building dependency tree...", "Reading state information...",
              "Suggested packages:", "  openvswitch-doc", "The following packages will be upgraded:",
              "  " + " ".join(packages), "3 upgraded, 0 newly installed, 0 to remove and 0 not upgraded."]
    for kind in ("Inst", "Conf"):
        for name, row in packages.items():
            old = f" [{planner.PRIOR[ARCH][1]}]" if kind == "Inst" else ""
            tail = " [openvswitch-switch]" if kind == "Inst" else ""
            events.append(f"{kind} {name}{old} ({row['version']} local-deb [{ARCH}]){tail}")
    return ("\n".join(events)+"\n").encode()


class NativeStockPlannerTest(unittest.TestCase):
    def test_upgrade_admits_exact_old_new_and_transient_in_tuple(self):
        packages = rows("upgrade")
        paths = {k: "/tmp/" + v["basename"] for k,v in packages.items()}
        actions = planner.parse_upgrade(upgrade_output(), ARCH, packages, paths)
        self.assertEqual(actions, plan("upgrade")["actions"])

    def test_upgrade_refuses_external_operation_stale_version_and_extra_removal(self):
        packages = rows("upgrade")
        paths = {k: "/tmp/" + v["basename"] for k,v in packages.items()}
        original = upgrade_output()
        for invalid in (original + b"Remv libc6 [2.39]\n",
                        original.replace(b"[openvswitch-switch]", b"[libc6]"),
                        original.replace(planner.PRIOR[ARCH][1].encode(), b"3.3.0-1ubuntu1"),
                        original.replace(b"0 to remove", b"1 to remove"),
                        original.replace(b"openvswitch-doc", b"unknown-suggestion"),
                        original.replace(b"local-deb", b"Ubuntu:noble")):
            with self.subTest(raw=invalid[:120]), self.assertRaises(ValueError):
                planner.parse_upgrade(invalid, ARCH, packages, paths)


class StockForwardGuardTest(unittest.TestCase):
    def test_host_requires_named_github_hosted_fixture_opt_in(self):
        with patch.dict("os.environ", {}, clear=True), patch.object(runner, "build_host_media") as prep:
            with self.assertRaisesRegex(ValueError, "opt-in hosted"):
                runner.run_host(SimpleNamespace(arch=ARCH))
            prep.assert_not_called()

    def test_phase_requires_authenticated_guest_before_mount_or_write(self):
        with (patch.object(runner, "guard", side_effect=ValueError("private mount namespace")),
              patch.object(runner, "simulate_guest") as simulation, patch.object(runner, "dispatch") as dispatch):
            with self.assertRaisesRegex(ValueError, "private mount"):
                runner.guest_phase("install-prior", "a" * 32, identity(), {})
            simulation.assert_not_called()
            dispatch.assert_not_called()

    def test_host_pin_mismatch_stops_before_package_command_or_fence(self):
        admitted = plan("setup-prior")
        with (patch.object(runner, "signed_rows", return_value=rows("setup-prior")),
              patch.object(runner, "simulate_guest", return_value=admitted),
              patch.object(runner, "create_fences") as fences,
              patch.object(runner.install, "command") as change):
            rejected = {**runner.plan_pin(admitted), "dpkg_status_sha256": "0"*64}
            with self.assertRaisesRegex(ValueError, "changed since host approval"):
                runner.dispatch(Path("/scratch"), identity(), "setup-prior", rejected, fresh=True)
            fences.assert_not_called()
            change.assert_not_called()

    def test_plan_cannot_be_replayed_in_another_boot_or_with_different_archive(self):
        admitted = plan("upgrade")
        for invalid in ({**admitted, "boot_id": "elsewhere"},
                        {**admitted, "input_sha256": {**admitted["input_sha256"], "openvswitch-common":"0"*64}}):
            with self.assertRaises(ValueError):
                runner.check_plan(invalid, identity(), rows("upgrade"), "upgrade")

    def test_native_package_and_ovs_job_must_be_absent(self):
        for unit in ("apt-daily.service", "ovsdb-server.service"):
            with patch.object(runner.install, "command", return_value=f"1 {unit} start running\n".encode()):
                with self.assertRaisesRegex(ValueError, "job is active"):
                    runner.no_jobs(Path("/scratch"))
        with patch.object(runner.install, "command", return_value=b"1 sshd.service start waiting\n"):
            runner.no_jobs(Path("/scratch"))

    def test_reboot_refuses_changed_candidate_without_copy(self):
        old = identity()
        live = {**old, "boot_id":"9230f631-19ed-49fe-acf8-46ffefa7dfb1"}
        saved = {"sha256":"b"*64,"inode":4}
        bytes_before = b"dpkg exact file"
        proof = {"identity": old, "prior_database_sha256": "c"*64, "candidate_stamp": saved,
                 "candidate_status_sha256": runner.apt.digest(bytes_before)}
        raw = runner.json_bytes(proof)
        with (patch.object(runner.media, "private_directory"), patch.object(runner, "read_regular", return_value=raw),
              patch.object(runner, "fence_status", return_value=sorted(runner.UNITS)),
              patch.object(runner, "confirm_closed_native_db"),
              patch.object(runner, "observed_db", return_value={**saved,"inode":5}),
              patch.object(runner, "recover_sealed") as recover):
            with self.assertRaisesRegex(ValueError, "candidate or installed dpkg drifted"):
                runner.verify_reboot(live, {"intent_sha256":runner.apt.digest(raw),"prior_database_sha256":"c"*64})
            recover.assert_not_called()


if __name__ == "__main__":
    unittest.main()
