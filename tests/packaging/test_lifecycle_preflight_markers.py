"""Verify guest startup markers without package installs or host operations."""

from contextlib import redirect_stderr, redirect_stdout
import io
import json
from pathlib import Path
import stat
import subprocess
import sys
from tempfile import TemporaryDirectory
from types import ModuleType, SimpleNamespace
import unittest
from unittest.mock import patch

import lifecycle_vm as lifecycle
import qemu_lifecycle as runner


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
                patch.object(lifecycle, "guard", return_value=("deb", "amd64", {"distribution": "ubuntu", "release": "24.04"})), \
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

    def test_prior_application_stages_can_be_emitted_and_read_by_the_launcher(self):
        stages = {stage for stage in runner.GUEST_EXERCISE_STAGES if stage.startswith("prior-app-")}
        self.assertTrue(stages)
        for stage in stages:
            with self.subTest(stage=stage), redirect_stderr(io.StringIO()) as stderr:
                lifecycle.exercise_stage(stage)
                self.assertEqual(runner.guest_failure("exercise", stderr.getvalue().encode("ascii")),
                                 f"guest action exercise failed (last stage: {stage})")

    def test_prior_auth_response_only_reports_status_and_does_not_retry(self):
        error_reply = (503, {"detail": "private"}, {})
        with (patch.object(lifecycle, "api", return_value=error_reply) as api,
              redirect_stderr(io.StringIO()) as stderr,
              patch.object(lifecycle, "run", side_effect=RuntimeError("private log unavailable")),
              patch.object(lifecycle.time, "monotonic", side_effect=[1.0, 1.5]),
              self.assertRaisesRegex(RuntimeError, "fixture authentication request failed")):
            lifecycle.seed_management("private")
        api.assert_called_once()
        self.assertEqual(api.call_args.kwargs["timeout"], 20)
        problem = runner.guest_failure("exercise", stderr.getvalue().encode("ascii"))
        self.assertEqual(problem, "guest action exercise failed (last stage: prior-app-login-reply, "
                                  "auth HTTP status: 503, auth elapsed ms: 500)")

    def test_prior_auth_transport_only_reads_bounded_current_boot_diagnostics(self):
        message = json.dumps({"msg": "ipc_request_rejected", "operation": "auth.authenticate",
                              "error_class": "storage_canceled", "request_state": "deadline_exceeded", "private": "secret"})
        response = SimpleNamespace(stdout=(json.dumps({"MESSAGE": message}) + "\n").encode())
        with (patch.object(lifecycle, "api", side_effect=lifecycle.http.client.RemoteDisconnected("private")),
              patch.object(lifecycle, "run", return_value=response) as journal,
              patch.object(lifecycle.time, "monotonic", side_effect=[1.0, 6.0]),
              redirect_stderr(io.StringIO()) as stderr,
              self.assertRaisesRegex(RuntimeError, "fixture authentication request failed")):
            lifecycle.seed_management("private")
        journal.assert_called_once_with("journalctl", "--boot=0", "--unit=ovs-mgrd.service", "--lines=24",
                                        "--output=json", "--output-fields=MESSAGE", "--no-pager", timeout=4)
        problem = runner.guest_failure("exercise", stderr.getvalue().encode("ascii"))
        self.assertEqual(problem, "guest action exercise failed (last stage: prior-app-login-started, "
                                  "auth transport: eof 5000, auth IPC: storage_canceled deadline_exceeded)")

    def test_unknown_stage_is_not_emitted(self):
        stderr = io.StringIO()
        with redirect_stderr(stderr), self.assertRaisesRegex(RuntimeError, "invalid package preflight stage"):
            lifecycle.exercise_stage("untrusted guest text\npackage fixture stage: exercise-started")
        self.assertEqual(stderr.getvalue(), "")

    def test_schema_progress_attributes_probe_exec_denial_without_private_detail(self):
        stderr = io.StringIO()
        prior = {"version": "0.1.0", "commit": "1" * 40, "files": {"usr/libexec/ovs-mgrd": b"prior fixture"}}
        with TemporaryDirectory() as directory, redirect_stderr(stderr), \
                patch.object(lifecycle, "snapshot_stopped_database", return_value="test-hash"), \
                patch.object(lifecycle, "checked_fixture_schema", return_value=2), \
                patch.object(lifecycle, "output", side_effect=PermissionError("/private/probe")), \
                patch.object(lifecycle, "run") as run, self.assertRaises(PermissionError):
            lifecycle.verify_prior_manager_schema(prior, Path("test-source.db"), 1, Path(directory))
        run.assert_not_called()
        self.assertEqual(stderr.getvalue().splitlines(), [
            "package fixture stage: schema-manager-snapshot-verified",
            "package fixture stage: schema-manager-read-verified",
            "package fixture stage: schema-prior-probe-ready",
            "package fixture stage: schema-prior-probe-exec-denied",
        ])

    def test_schema_snapshot_sidecars_leave_source_verified_only(self):
        stages = []
        source = Path("/private/fixture.db")
        with patch.object(Path, "lstat", return_value=SimpleNamespace(st_mode=stat.S_IFREG | 0o600, st_size=1)), \
                patch.object(lifecycle.os.path, "lexists", return_value=True), \
                patch.object(Path, "read_bytes") as read, \
                self.assertRaisesRegex(RuntimeError, "database still has a recovery sidecar"):
            lifecycle.snapshot_stopped_database(source, Path("test-dest.db"), progress=stages.append)
        read.assert_not_called()
        self.assertEqual(stages, ["schema-manager-source-verified"])

    def test_native_sqlite_reader_accepts_only_one_positive_version_from_success(self):
        checker, snapshot = Path("/fixture/sqlite-check"), Path("/fixture/manager.db")
        outcomes = [(0, b"7\n", 7), (1, b"7\n", None), (0, b"0\n", None), (0, b"7\nextra\n", None)]
        for status, output, version in outcomes:
            with self.subTest(status=status, output=output), patch.object(
                    lifecycle, "run", return_value=SimpleNamespace(returncode=status, stdout=output)) as run:
                if version is None:
                    with self.assertRaisesRegex(RuntimeError, "fixture SQLite snapshot check failed"):
                        lifecycle.checked_fixture_schema(snapshot, checker)
                else:
                    self.assertEqual(lifecycle.checked_fixture_schema(snapshot, checker), version)
                run.assert_called_once_with(checker, snapshot, check=False, timeout=25)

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
        prefix = ["apt-get", "-y", "--no-download", "--no-install-recommends", "--no-remove"]
        content = b"reviewed-deb-fixture"
        with TemporaryDirectory() as directory:
            root = Path(directory)
            artifact = root / "prior.deb"
            artifact.write_bytes(content)
            package = {"architecture": "arm64", "version": "0.1.0", "package_version": "0.1.0-1",
                       "path": artifact, "sha256": lifecycle.digest(content)}
            for action, options in (("install", []), ("upgrade", ["--only-upgrade"])):
                stderr, stdout = io.StringIO(), io.StringIO()
                def apt_status(arguments, *, timeout, **_kwargs):
                    self.assertEqual(arguments[:len(prefix + options)], prefix + options)
                    self.assertEqual(arguments[-2:], ["install", str(artifact)])
                    self.assertEqual(timeout, 180)
                    index = len(prefix + options)
                    self.assertEqual(arguments[index], "-o")
                    key, value = arguments[index + 1].split("=", 1)
                    archive = Path(value)
                    self.assertEqual(key, "Dir::Cache::Archives")
                    self.assertEqual(archive.parent, root)
                    self.assertEqual((archive / "ovs-webui_0.1.0-1_arm64.deb").read_bytes(), content)
                    return SimpleNamespace(returncode=100, stdout=b"private output", stderr=(
                        b"W: incidental private path or permission denied\n"
                        b"E: Packages need to be removed but remove is disabled.\n"
                    ))
                with redirect_stderr(stderr), redirect_stdout(stdout), \
                        patch.dict(lifecycle.os.environ, {"OVS_WEBUI_PACKAGE_VM": "0"}), \
                        patch.object(lifecycle, "ROOT", root), \
                        patch.object(lifecycle, "approved_package", side_effect=Path), \
                        patch.object(lifecycle.subprocess, "run", side_effect=apt_status) as command:
                    with self.assertRaisesRegex(RuntimeError, "apt-get failed with status 100"):
                        lifecycle.package_change("deb", action, package, progress=lifecycle.exercise_stage)
                command.assert_called_once()
                self.assertEqual(list(root.iterdir()), [artifact])
                self.assertEqual(stdout.getvalue(), "")
                self.assertEqual(stderr.getvalue().splitlines(), ["package fixture stage: prior-apt-removal-disabled"])
            artifact.write_bytes(b"unreviewed bytes")
            with patch.object(lifecycle, "ROOT", root), \
                    patch.object(lifecycle, "approved_package", side_effect=Path), \
                    patch.object(lifecycle.subprocess, "run") as command:
                with self.assertRaisesRegex(RuntimeError, "reviewed DEB cache input changed"):
                    lifecycle.package_change("deb", "install", package)
            command.assert_not_called()
            self.assertEqual(list(root.iterdir()), [artifact])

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
                    lifecycle.apt_package_change(["apt-get"], lifecycle.exercise_stage)
            command.assert_called_once()
            self.assertEqual(stderr.getvalue().splitlines(), ["package fixture stage: prior-apt-" + label])

    def test_guest_fatal_details_redact_paths_urls_and_opaque_values(self):
        bad = (
            b"W: warning from /private/ignored\n"
            b"E: contains a control character \x1b[31m\n"
            b"E: contains non-ASCII content \xff\n"
            b"E: package request authentication token is abcde\n"
            b"E: Problem executing scripts DPkg::Post-Invoke 'sh -c '/private/hook path' secret=private'\n"
            b"dpkg: error processing archive /private/app.deb at https://example.invalid/private\n"
            b"E: rejected %2Fprivate%2Ffile 93e1212345abcdef934212341ba for " + b"abc " * 60 + b"\n"
            b"E: fourth line must not be forwarded\n"
        )
        details = lifecycle.apt_failure_details(bad)
        self.assertEqual(details[:2], [
            "E: Problem executing scripts DPkg::Post-Invoke [redacted]",
            "dpkg: error processing archive [redacted] at [redacted]",
        ])
        self.assertEqual(len(details), 3)
        self.assertTrue(details[2].startswith("E: rejected [redacted] [redacted] for "))
        for line in details:
            self.assertRegex(line, r"^[A-Za-z0-9 .,:;()!?=+_%\-\[\]]{1,160}$")
        self.assertEqual(lifecycle.apt_failure_details(b"z" * (16 << 10) + b"E: partial line"), [])

    def test_guarded_apt_status_survives_empty_stderr_without_forwarding_stdout(self):
        for opt_in, result, details in (
            ("1", SimpleNamespace(returncode=-9, stderr=b"", stdout=b"E: private stdout"), [
                "package fixture apt status: -9",
            ]),
            ("1", SimpleNamespace(returncode=100, stderr=b"E: bad option\n", stdout=b"E: private stdout"), [
                "package fixture apt status: 100", "package fixture apt error: E: bad option",
            ]),
            ("0", SimpleNamespace(returncode=100, stderr=b"E: bad option\n", stdout=b"E: private stdout"), []),
        ):
            stderr, stdout = io.StringIO(), io.StringIO()
            with redirect_stderr(stderr), redirect_stdout(stdout), \
                    patch.dict(lifecycle.os.environ, {"OVS_WEBUI_PACKAGE_VM": opt_in}), \
                    patch.object(lifecycle.subprocess, "run", return_value=result):
                with self.assertRaisesRegex(RuntimeError, "apt-get failed with status"):
                    lifecycle.apt_package_change(["apt-get"], lifecycle.exercise_stage)
            self.assertEqual(stdout.getvalue(), "")
            self.assertEqual(stderr.getvalue().splitlines(), ["package fixture stage: prior-apt-failed", *details])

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
