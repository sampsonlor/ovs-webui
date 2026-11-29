"""Verify guest startup markers without package installs or host operations."""

from contextlib import redirect_stderr, redirect_stdout
import io
import json
from pathlib import Path
import stat
import subprocess
import sys
from types import ModuleType, SimpleNamespace
import unittest
from unittest.mock import patch

import lifecycle_vm as lifecycle


class LifecyclePreflightMarkers(unittest.TestCase):
    def setUp(self):
        self.argv = ["lifecycle_vm.py", "exercise", "--nonce", "4" * 32,
                     "--format", "deb", "--prior", "/private/prior.deb",
                     "--prior-sha256", "1" * 64, "--candidate", "/private/candidate.deb",
                     "--candidate-sha256", "2" * 64]

    def test_rejected_guard_reports_only_that_exercise_started(self):
        stderr, stdout = io.StringIO(), io.StringIO()
        with patch.object(sys, "argv", self.argv), redirect_stderr(stderr), redirect_stdout(stdout), \
                patch.object(lifecycle, "guard", side_effect=RuntimeError("private nonce detail")), \
                patch.object(lifecycle, "exercise") as exercise:
            with self.assertRaisesRegex(RuntimeError, "private nonce detail"):
                lifecycle.main()
        exercise.assert_not_called()
        self.assertEqual(stdout.getvalue(), "")
        self.assertEqual(stderr.getvalue().splitlines(), ["package fixture stage: exercise-started"])

    def test_stages_stop_at_first_unverified_step_without_printing_guest_data(self):
        stderr, stdout = io.StringIO(), io.StringIO()
        packages = ({"version": "0.1.0", "sha256": "1" * 64}, {"version": "0.1.1", "sha256": "2" * 64})
        with patch.object(sys, "argv", self.argv), redirect_stderr(stderr), redirect_stdout(stdout), \
                patch.dict(sys.modules, {"pwd": ModuleType("pwd")}), \
                patch.object(lifecycle, "guard", return_value=("deb", "amd64", {})), \
                patch.object(lifecycle, "require_clean_application"), \
                patch.object(lifecycle, "approved_package", side_effect=Path), \
                patch.object(lifecycle, "inspect_package", side_effect=packages), \
                patch.object(lifecycle, "ovs_config", return_value="private configuration"), \
                patch.object(lifecycle, "ovs_identity", return_value="private process identity"), \
                patch.object(lifecycle, "forwarding", side_effect=RuntimeError("private frame detail")), \
                patch.object(lifecycle, "package_change") as package_change:
            with self.assertRaisesRegex(RuntimeError, "private frame detail"):
                lifecycle.main()
        package_change.assert_not_called()
        self.assertEqual(stdout.getvalue(), "")
        self.assertEqual(stderr.getvalue().splitlines(), [
            "package fixture stage: exercise-started",
            "package fixture stage: exercise-guard-verified",
            "package fixture stage: clean-guest-verified",
            "package fixture stage: prior-artifact-verified",
            "package fixture stage: candidate-artifact-verified",
            "package fixture stage: ovs-configuration-verified",
            "package fixture stage: ovs-processes-verified",
        ])

    def test_unknown_stage_is_not_emitted(self):
        stderr = io.StringIO()
        with redirect_stderr(stderr), self.assertRaisesRegex(RuntimeError, "invalid package preflight stage"):
            lifecycle.exercise_stage("untrusted guest text\npackage fixture stage: exercise-started")
        self.assertEqual(stderr.getvalue(), "")

    def test_guard_reports_only_verified_boundaries_before_a_wrong_socket(self):
        stderr, stdout = io.StringIO(), io.StringIO()
        nonce, machine = "4" * 32, "5" * 32
        marker = {"nonce": nonce, "machine_id": machine, "purpose": "ovs-webui-package-lifecycle"}
        text_files = {Path("/etc/machine-id"): machine, Path("/proc/1/comm"): "systemd"}
        directories = {lifecycle.ROOT, lifecycle.ROOT / "artifacts", lifecycle.OVS_RUN}
        sockets = {lifecycle.OVS_RUN / name for name in ("db.sock", "switch.ctl", "ci-pkg.mgmt")}
        invalid = lifecycle.OVS_RUN / "switch.ctl"

        def test_stat(path):
            if path in directories:
                return SimpleNamespace(st_mode=stat.S_IFDIR | 0o700, st_uid=0)
            self.assertIn(path, sockets)
            kind = stat.S_IFREG if path == invalid else stat.S_IFSOCK
            return SimpleNamespace(st_mode=kind | 0o600, st_uid=0)

        with redirect_stderr(stderr), redirect_stdout(stdout), \
                patch.object(sys, "platform", "linux"), \
                patch.object(lifecycle.os, "geteuid", return_value=0, create=True), \
                patch.dict(lifecycle.os.environ, {"OVS_WEBUI_PACKAGE_VM": "1"}), \
                patch.object(lifecycle, "private_file", return_value=True), \
                patch.object(Path, "read_bytes", return_value=json.dumps(marker).encode()), \
                patch.object(Path, "read_text", autospec=True, side_effect=lambda path: text_files[path]), \
                patch.object(Path, "lstat", autospec=True, side_effect=test_stat), \
                patch.object(Path, "resolve", autospec=True, side_effect=lambda path: path), \
                patch.object(lifecycle.platform, "node", return_value="ovs-webui-package-ci-" + nonce[:8]), \
                patch.object(lifecycle.platform, "machine", return_value="x86_64"), \
                patch.object(lifecycle.platform, "release", return_value="fixture-kernel"), \
                patch.object(lifecycle, "read_guest_os_release", return_value={"ID": "ubuntu", "VERSION_ID": "24.04"}), \
                patch.object(lifecycle, "run", side_effect=lambda *args, **_kwargs: SimpleNamespace(returncode=int(args[-1] == "--container"))), \
                patch.object(lifecycle, "file_identity", return_value=[0, 0, 0o600, "ignored"]) as database:
            with self.assertRaisesRegex(RuntimeError, "private dummy OVS socket missing"):
                lifecycle.guard(nonce, progress=lifecycle.exercise_stage)
            database.assert_not_called()
            invalid = None
            self.assertEqual(lifecycle.guard(nonce), (
                "deb", "amd64", {"distribution": "ubuntu", "release": "24.04", "kernel": "fixture-kernel", "arch": "amd64"},
            ))
            database.assert_called_once_with(lifecycle.OVS_DB)

        self.assertEqual(stdout.getvalue(), "")
        self.assertEqual(stderr.getvalue().splitlines(), [
            "package fixture stage: exercise-root-opt-in-verified",
            "package fixture stage: exercise-marker-verified",
            "package fixture stage: exercise-vm-isolation-verified",
            "package fixture stage: exercise-platform-verified",
            "package fixture stage: exercise-state-directory-verified",
            "package fixture stage: exercise-artifact-directory-verified",
            "package fixture stage: exercise-runtime-directory-verified",
            "package fixture stage: exercise-db-socket-verified",
        ])

    def test_deb_manager_failure_keeps_exact_offline_command_and_outputs_fixed_stage(self):
        artifact = Path("/private/fixture.deb")
        prefix = ["apt-get", "-y", "--no-download", "--no-install-recommends", "--no-remove"]
        for action, options in (("install", []), ("upgrade", ["--only-upgrade"])):
            stderr, stdout = io.StringIO(), io.StringIO()
            result = SimpleNamespace(returncode=100, stdout=b"private output", stderr=(
                b"W: incidental private path or permission denied\n"
                b"E: Packages need to be removed but remove is disabled.\n"
            ))
            with redirect_stderr(stderr), redirect_stdout(stdout), \
                    patch.object(lifecycle.subprocess, "run", return_value=result) as command:
                with self.assertRaisesRegex(RuntimeError, "apt-get failed with status 100"):
                    lifecycle.package_change("deb", action, {"path": artifact}, progress=lifecycle.exercise_stage)
            command.assert_called_once()
            self.assertEqual(command.call_args.args[0], [*prefix, *options, "install", str(artifact)])
            self.assertEqual(command.call_args.kwargs["timeout"], 180)
            self.assertEqual(stdout.getvalue(), "")
            self.assertEqual(stderr.getvalue().splitlines(), ["package fixture stage: prior-apt-removal-disabled"])

    def test_apt_diagnostics_only_accept_bounded_fatal_failure_signatures(self):
        for raw, label in ((b"E: Could not get lock /private", "lock-unavailable"),
                           (b"E: Unable to fetch some archives", "archives-unavailable"),
                           (b"E: Unable to correct problems, you have held broken packages.", "dependency-error"),
                           (b"E: Could not open file /private", "local-access-error"),
                           (b"dpkg: error processing archive /private", "dpkg-error"),
                           (b"W: permission denied\nprivate", "failed"),
                           (b"E: Could not get lock /private\n" + b"z" * (64 << 10), "failed")):
            with self.subTest(label=label):
                self.assertEqual(lifecycle.apt_failure_stage(raw), "prior-apt-" + label)
        for failure, label in ((subprocess.TimeoutExpired("apt-get", 180), "timeout"), (FileNotFoundError("private"), "exec-error")):
            stderr = io.StringIO()
            with redirect_stderr(stderr), patch.object(lifecycle.subprocess, "run", side_effect=failure) as command:
                with self.assertRaises(type(failure)):
                    lifecycle.package_change("deb", "install", {"path": Path("/private/fixture.deb")}, progress=lifecycle.exercise_stage)
            command.assert_called_once()
            self.assertEqual(stderr.getvalue().splitlines(), ["package fixture stage: prior-apt-" + label])

    def test_installed_version_and_disabled_services_are_separate_boundaries(self):
        name = "usr/libexec/ovs-mgrd"
        data = b"verified-installed-file"
        package = {"version": "0.1.0", "commit": "1" * 40, "files": {name: data}}
        filesystem_evidence = [0, 0, lifecycle.FILES[name], lifecycle.digest(data)]
        with patch.object(lifecycle, "package_change"), patch.object(lifecycle, "file_identity", return_value=filesystem_evidence), \
                patch.object(lifecycle, "output", return_value="wrong binary version") as binary, \
                patch.object(lifecycle, "run") as service, patch.object(Path, "exists", return_value=False):
            stderr = io.StringIO()
            with redirect_stderr(stderr), self.assertRaisesRegex(RuntimeError, "wrong installed release binary"):
                lifecycle.install_prior("deb", package)
            self.assertEqual(stderr.getvalue().splitlines(), [
                "package fixture stage: prior-install-started", "package fixture stage: prior-installed-files-verified",
            ])
            service.assert_not_called()
            binary.return_value = f"0.1.0+{package['commit']}"
            service.side_effect = [SimpleNamespace(returncode=2), SimpleNamespace(returncode=3), SimpleNamespace(stdout=b"enabled")]
            stderr = io.StringIO()
            with redirect_stderr(stderr), self.assertRaisesRegex(RuntimeError, "package started or enabled application services"):
                lifecycle.install_prior("deb", package)
            self.assertEqual(stderr.getvalue().splitlines(), [
                "package fixture stage: prior-install-started", "package fixture stage: prior-installed-files-verified",
                "package fixture stage: prior-installed-versions-verified", "package fixture stage: prior-application-state-absent",
            ])
