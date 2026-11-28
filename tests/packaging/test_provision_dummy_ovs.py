from pathlib import Path
import sys
import tempfile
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
        self.assertIn("RuntimeDirectoryMode=0700", unit)
        self.assertIn(f"ReadWritePaths={fixture.DATABASE.parent}", unit)
        self.assertIn("Before=ovs-mgrd.service ovs-webd.service", unit)
        self.assertIn(f"ExecStart=/usr/bin/python3.11 -I -B {fixture.SCRIPT} serve --nonce ", unit)
        self.assertIn(f"ExecStartPost=/usr/bin/python3.11 -I -B {fixture.SCRIPT} ready --nonce ", unit)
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

    def test_same_namespace_cannot_start_any_ovs_command(self):
        with patch.object(fixture.os.path, "samefile", return_value=True), patch.object(fixture, "command") as command:
            with self.assertRaisesRegex(RuntimeError, "separate fixture network namespace"):
                fixture.serve("a" * 32)
            command.assert_not_called()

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
