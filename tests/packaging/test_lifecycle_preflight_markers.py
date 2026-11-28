"""Verify guest startup markers without package installs or host operations."""

from contextlib import redirect_stderr, redirect_stdout
import io
from pathlib import Path
import sys
from types import ModuleType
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
