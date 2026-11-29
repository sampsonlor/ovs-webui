from contextlib import redirect_stderr
import io
import json
from pathlib import Path
import stat
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

import provision_dummy_ovs as fixture


class DummyOVSFixtureTests(unittest.TestCase):
    def test_marker_binds_purpose_machine_hostname_and_nonce(self):
        nonce, machine = "a" * 32, "b" * 32
        hostname = "ovs-webui-package-ci-aaaaaaaa"
        marker = {"nonce": nonce, "machine_id": machine, "purpose": "ovs-webui-package-lifecycle"}
        self.assertTrue(fixture.marker_matches(marker, nonce, machine, hostname))
        for wrong in (dict(marker, machine_id="c" * 32), dict(marker, purpose="other"), dict(marker, extra=True)):
            self.assertFalse(fixture.marker_matches(wrong, nonce, machine, hostname))
        self.assertFalse(fixture.marker_matches(marker, "c" * 32, machine, hostname))
        self.assertFalse(fixture.marker_matches(marker, nonce, machine, "normal-guest"))

    def test_unit_holds_start_order_in_private_namespace(self):
        unit = fixture.unit_text("/usr/bin/python3.11", "a" * 32)
        self.assertIn("ConditionVirtualization=vm", unit)
        self.assertIn("PrivateNetwork=yes", unit)
        self.assertIn("NoNewPrivileges=yes\n", unit)
        self.assertIn("ProtectSystem=strict\n", unit)
        self.assertIn("PrivateTmp=yes\n", unit)
        self.assertIn("RuntimeDirectoryMode=0700", unit)
        self.assertIn(f"ReadWritePaths={fixture.DATABASE.parent}", unit)
        self.assertIn("Before=ovs-mgrd.service ovs-webd.service", unit)
        self.assertIn(f"ExecStart=/usr/bin/python3.11 -I -B {fixture.SCRIPT} serve --nonce ", unit)
        self.assertIn(f"ExecStartPost=/usr/bin/python3.11 -I -B {fixture.SCRIPT} ready --nonce ", unit)
        alma_unit = fixture.unit_text("/usr/bin/python3.11", "a" * 32, confined_alma=True)
        self.assertEqual(alma_unit, unit.replace("NoNewPrivileges=yes\n", "NoNewPrivileges=no\n"))
        for bad in ("/tmp/python3", "/usr/bin/python3 --unsafe", "python3"):
            with self.assertRaises(RuntimeError):
                fixture.unit_text(bad, "a" * 32)
        with self.assertRaises(RuntimeError):
            fixture.unit_text("/usr/bin/python3", "a" * 32 + "\nExecStart=")

    def test_daemons_and_topology_are_fixed_to_private_ovs(self):
        database, switch = fixture.daemon_commands()
        self.assertIn(str(fixture.DATABASE), database)
        self.assertIn(f"--remote=punix:{fixture.RUN}/db.sock", database)
        self.assertIn(f"unix:{fixture.RUN}/db.sock", switch)
        self.assertIn("--enable-dummy", switch)
        self.assertNotIn("--detach", database + switch)
        self.assertEqual(fixture.OVS_ENV["OVS_RUNDIR"], str(fixture.RUN))
        self.assertIn("datapath_type=dummy", fixture.TOPOLOGY)
        self.assertIn("ofport_request=1", fixture.TOPOLOGY)
        self.assertIn("ofport_request=2", fixture.TOPOLOGY)
        self.assertNotIn("/run/openvswitch", " ".join(database + switch))

    def test_guest_fixture_relays_only_classified_unit_diagnostic(self):
        messages = (
            fixture.STAGE_PREFIX + "ovs-fixture-database-prepared",
            fixture.STAGE_PREFIX + "ovs-fixture-db-listening",
            fixture.STAGE_PREFIX + "ovs-fixture-db-listening /sensitive/private/path",
            "/sensitive/private/tool: error while loading shared libraries: libtest.so: cannot open shared object file",
            "main process exited, code=exited, status=203/EXEC",
        )
        raw = "\n".join(json.dumps({"MESSAGE": message}) for message in messages).encode()
        with patch.object(fixture, "command", return_value=Mock(stdout=raw, returncode=0)) as command:
            captured = io.StringIO()
            with redirect_stderr(captured):
                fixture.diagnose_unit_start("fixture-unit-failed")
            command.assert_called_once_with("journalctl", "--boot=0", f"--unit={fixture.UNIT}", "--lines=40",
                                            "--no-pager", "--output=json", "--output-fields=MESSAGE",
                                            check=False, timeout=5)
        self.assertEqual(captured.getvalue().splitlines(), [
            fixture.STAGE_PREFIX + "ovs-fixture-db-listening",
            fixture.CATEGORY_PREFIX + "fixture-tool-loader-missing-library",
        ])

    def test_unit_result_timeout_and_over_bound_journal(self):
        for raw in (b"x" * (fixture.MAX_JOURNAL_BYTES + 1), b"{}\n" * (fixture.MAX_JOURNAL_LINES + 1)):
            self.assertEqual(fixture.unit_journal_evidence(raw), (None, None))
        with patch.object(fixture, "command", side_effect=[
            Mock(stdout=b"invalid JSON", returncode=0), Mock(stdout=b"timeout\n", returncode=0),
        ]):
            captured = io.StringIO()
            with redirect_stderr(captured):
                fixture.diagnose_unit_start("fixture-unit-failed")
        self.assertEqual(captured.getvalue(), fixture.CATEGORY_PREFIX + "fixture-unit-timeout\n")

    def test_ovsdb_temporary_storage_failure_has_a_fixed_category(self):
        log = json.dumps({"MESSAGE": "ovsdb-server: failed to create temporary file (Read-only file system)"}).encode()
        self.assertEqual(fixture.unit_journal_evidence(log), (None, "fixture-ovsdb-temporary-storage"))

    def test_alma_label_uses_only_pinned_new_private_inode_and_preserves_context(self):
        old = b"system_u:object_r:var_lib_t:s0"
        updated = b"system_u:object_r:openvswitch_rw_t:s0"
        directory_flags = {"O_RDONLY": 0, "O_NOFOLLOW": 1, "O_CLOEXEC": 2, "O_NONBLOCK": 4, "O_DIRECTORY": 8}
        with patch.multiple(fixture.os, create=True, **directory_flags), \
                patch.object(fixture.os, "open", return_value=7) as opened, patch.object(fixture.os, "close") as close, \
                patch.object(fixture.os, "fstat", return_value=SimpleNamespace(
                    st_mode=stat.S_IFDIR | 0o700, st_uid=0, st_gid=0)), \
                patch.object(fixture.os, "getxattr", side_effect=[old, updated], create=True) as getxattr, \
                patch.object(fixture.os, "setxattr", create=True) as setxattr:
            for unexpected in (fixture.STATE, fixture.RUN.parent, Path("/usr/sbin/ovs-vswitchd")):
                with self.assertRaisesRegex(RuntimeError, "new private OVS fixture"):
                    fixture.label_new_alma_fixture_inode(unexpected)
            opened.assert_not_called()
            fixture.label_new_alma_fixture_inode(fixture.DATABASE.parent)
        opened.assert_called_once_with(fixture.DATABASE.parent, 15)
        self.assertEqual(getxattr.call_count, 2)
        setxattr.assert_called_once_with(7, "security.selinux", updated + b"\0")
        close.assert_called_once_with(7)

    def test_alma_process_requires_native_private_child_with_confined_selinux_type(self):
        executable = Path("/usr/sbin/ovs-vswitchd")
        child = Mock(pid=24, poll=Mock(return_value=None))
        for expected, context in ((True, b"system_u:system_r:openvswitch_t:s0\n"),
                                  (False, b"system_u:system_r:init_t:s0\n")):
            captured = io.StringIO()
            with redirect_stderr(captured), patch.object(Path, "open", side_effect=lambda *_: io.BytesIO(context)), \
                    patch.object(fixture.os.path, "samefile", return_value=True) as matches:
                if expected:
                    fixture.require_alma_child(child, executable)
                else:
                    with self.assertRaisesRegex(RuntimeError, "did not enter its SELinux domain"):
                        fixture.require_alma_child(child, executable)
            self.assertEqual(matches.call_args_list[0].args, (Path("/proc/24/exe"), executable))
            self.assertEqual(matches.call_args_list[1].args, (Path("/proc/24/ns/net"), "/proc/self/ns/net"))
            diagnostic = "" if expected else fixture.CATEGORY_PREFIX + "fixture-selinux-domain-init-to-init\n"
            self.assertEqual(captured.getvalue(), diagnostic)
        journal = json.dumps({"MESSAGE": fixture.CATEGORY_PREFIX + "fixture-selinux-domain-initrc-to-init"}).encode()
        self.assertEqual(fixture.unit_journal_evidence(journal), (None, "fixture-selinux-domain-initrc-to-init"))

    def test_alma_child_failures_distinguish_exit_identity_and_domain_reads(self):
        executable = Path("/usr/sbin/ovs-vswitchd")
        for status, matches, category in ((9, True, "fixture-selinux-child-exited"),
                                          (None, False, "fixture-selinux-child-identity"),
                                          (None, True, "fixture-selinux-child-domain-unavailable")):
            captured = io.StringIO()
            with redirect_stderr(captured), patch.object(fixture.os.path, "samefile", return_value=matches), \
                    patch.object(fixture, "alma_process_domain", side_effect=PermissionError("/private/proc")):
                with self.assertRaises((OSError, RuntimeError)):
                    fixture.require_alma_child(Mock(pid=24, poll=Mock(return_value=status)), executable)
            self.assertEqual(captured.getvalue(), fixture.CATEGORY_PREFIX + category + "\n")

    def test_command_categorizes_loader_errors_from_checked_fixture_tools_only(self):
        error = b"/private/bin/tool: /private/lib/libc.so.6: version `GLIBC_2.41' not found (required by /private/bin/tool)"
        with patch.object(fixture, "runtime_command", side_effect=lambda args: (args, {})), patch.object(
            fixture.subprocess, "run", return_value=Mock(stdout=b"", stderr=error, returncode=1)
        ):
            captured = io.StringIO()
            with redirect_stderr(captured):
                with self.assertRaisesRegex(RuntimeError, "ovsdb-tool failed with status 1"):
                    fixture.command("ovsdb-tool", "create")
                fixture.command("systemctl", "show", check=False)
        self.assertEqual(captured.getvalue(), fixture.CATEGORY_PREFIX + "fixture-tool-loader-abi\n")

    def test_same_namespace_cannot_start_any_ovs_command(self):
        with patch.object(fixture.os.path, "samefile", return_value=True), patch.object(fixture, "command") as command:
            with self.assertRaisesRegex(RuntimeError, "separate fixture network namespace"):
                fixture.serve("a" * 32)
            command.assert_not_called()

    def test_alma_domain_refusal_stops_before_ovs_topology_or_readiness(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            database, runtime = root / "db", root / "ovs"
            database.write_text("existing fixture")
            child = Mock(poll=Mock(return_value=1))
            with (patch.object(fixture, "DATABASE", database), patch.object(fixture, "RUN", runtime),
                  patch.object(fixture.os.path, "samefile", return_value=False),
                  patch.object(fixture, "private_dir", return_value=True), patch.object(fixture, "regular", return_value=True),
                  patch.object(fixture.os, "umask"), patch.object(fixture.signal, "signal"),
                  patch.object(fixture, "label_new_alma_fixture_inode") as label_new,
                  patch.object(fixture, "require_alma_inode_type"),
                  patch.object(fixture, "require_alma_child", side_effect=RuntimeError("domain change denied")),
                  patch.object(fixture, "vsctl") as vsctl, patch.object(fixture, "command") as command,
                  patch.object(fixture.subprocess, "Popen", return_value=child) as execute):
                with self.assertRaisesRegex(RuntimeError, "domain change denied"):
                    fixture.serve("a" * 32, confined_alma=True)
                self.assertEqual(execute.call_args.args, (fixture.daemon_commands()[0],))
                self.assertEqual(execute.call_args.kwargs["executable"], Path("/usr/sbin/ovsdb-server"))
            label_new.assert_called_once_with(runtime)
            command.assert_not_called()
            vsctl.assert_not_called()
            self.assertFalse((runtime / "ready.json").exists())

    def test_only_first_boot_seeds_topology_and_each_boot_proves_the_flow(self):
        for new_database in (True, False):
            with self.subTest(new_database=new_database), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                database, runtime = root / "db", root / "ovs"
                if not new_database:
                    database.write_text("existing fixture")
                child = Mock()
                child.poll.return_value = 1
                ovs = Mock()
                with (patch.object(fixture, "DATABASE", database), patch.object(fixture, "RUN", runtime),
                      patch.object(fixture.os.path, "samefile", return_value=False),
                      patch.object(fixture, "private_dir", return_value=True), patch.object(fixture, "regular", return_value=True),
                      patch.object(fixture.os, "umask"), patch.object(fixture.signal, "signal"),
                      patch.object(fixture, "wait_for"), patch.object(fixture, "boot_witness", return_value={"boot_id": "boot"}),
                      patch.object(fixture, "vsctl") as vsctl, patch.object(fixture, "command") as command,
                      patch.object(fixture.subprocess, "Popen", return_value=child),
                      patch.dict(sys.modules, {"lifecycle_vm": ovs}), patch.object(sys, "path", list(sys.path))):
                    actual_ports = [Mock(stdout=b"1"), Mock(stdout=b"2")]
                    vsctl.side_effect = ([None] if new_database else []) + actual_ports
                    with self.assertRaisesRegex(RuntimeError, "private OVS child exited"):
                        fixture.serve("a" * 32)
                self.assertEqual(any(call.args == fixture.TOPOLOGY for call in vsctl.call_args_list), new_database)
                self.assertEqual(any(call.args[0] == "ovsdb-tool" for call in command.call_args_list), new_database)
                self.assertEqual(command.call_args.args, ("ovs-ofctl", "add-flow", f"unix:{runtime / 'ci-pkg.mgmt'}",
                                                          "priority=100,in_port=1,actions=output:2"))
                ovs.ovs_identity.assert_called_once()
                ovs.ovs_config.assert_called_once()
                ovs.forwarding.assert_called_once()
                self.assertTrue((runtime / "ready.json").is_file())


if __name__ == "__main__":
    unittest.main()
