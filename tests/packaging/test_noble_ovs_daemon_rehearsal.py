"""Portable orchestration tests for the isolated native daemon rehearsal."""

from contextlib import nullcontext
from pathlib import Path
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, call, patch

import noble_ovs_daemon_rehearsal as rehearsal


class NetworkNamespaceProofTests(unittest.TestCase):
    def test_inherited_handle_must_identify_a_different_network_namespace(self):
        initial = SimpleNamespace(st_dev=4, st_ino=10)
        private = SimpleNamespace(st_dev=4, st_ino=11)
        cases = (
            (private, "net:[10]", None),
            (private, "mnt:[10]", "invalid PID 1 network namespace handle"),
            (initial, "net:[10]", "private network namespace distinct from PID 1"),
        )
        for current, target, error in cases:
            fake_os = Mock(wraps=rehearsal.os)
            fake_os.fstat.return_value = initial
            fake_os.stat.return_value = current
            fake_os.readlink.return_value = target
            fake_os.close.return_value = None
            with self.subTest(target=target, network=current.st_ino), patch.object(rehearsal, "os", fake_os):
                if error is None:
                    rehearsal.verify_private_network_namespace(3)
                else:
                    with self.assertRaisesRegex(RuntimeError, error):
                        rehearsal.verify_private_network_namespace(3)
            fake_os.close.assert_called_once_with(3)


class OVSProcessHandoffTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()
        self.calls = []
        self.slots = {}
        for name, version in (("prior", "8.5.0"), ("candidate", "8.5.1")):
            schema = self.root / f"{name}.schema"
            schema.write_bytes(version.encode("ascii"))
            self.slots[name] = {"tool": self.root / f"{name}-tool", "schema": schema,
                                "identity": {"version": version, "name": "Open_vSwitch", "ovsdb_cksum": "3 4",
                                             "sha256": rehearsal.checksum(schema.read_bytes())}}

    def run_tool(self, root, tool, action, database, *args):
        self.assertEqual(root, self.root)
        if action == "create":
            self.assertEqual(tool, self.slots["prior"]["tool"])
            database.write_bytes(b"prior bytes")
        elif action == "convert":
            self.assertEqual((database.name, tool, args), ("converted.db", self.slots["candidate"]["tool"], (self.slots["candidate"]["schema"],)))
            self.assertEqual(database.read_bytes(), (root / "seal/old.db").read_bytes())
            database.write_bytes(b"candidate schema")
        elif action == "transact":
            self.assertEqual(database.name, "converted.db")
            database.write_bytes(b"candidate schema with new value")
            return '[{"count":1}]'
        else:
            slot = "candidate" if tool == self.slots["candidate"]["tool"] else "prior"
            field = {"db-name": "name", "db-version": "version", "db-cksum": "ovsdb_cksum"}[action]
            return self.slots[slot]["identity"][field]

    def observe(self, root, slot, database, phase, marker, *, seed=False, prefix_capacity):
        self.calls.append((phase, database.name, prefix_capacity, seed))
        if phase == "prior":
            self.assertEqual(database.read_bytes(), b"prior bytes")
            database.write_bytes(b"prior bytes from the stopped daemon pair")
        elif phase == "candidate":
            self.assertEqual(database.read_bytes(), b"candidate schema with new value")
        else:
            self.assertEqual(database.read_bytes(), (root / "seal/old.db").read_bytes())
        self.assertEqual(slot["identity"]["version"], "8.5.1" if phase == "candidate" else "8.5.0")
        data = {"Bridge": [{"name": "noble-ci", "_uuid": ["uuid", "00000000-0000-4000-8000-000000000001"]}],
                "Flow_Table": [{"prefixes": ["set", list(rehearsal.PREFIXES[:prefix_capacity])],
                                "_uuid": ["uuid", "00000000-0000-4000-8000-000000000002"]}]}
        return {"rows": data, "schema": slot["identity"]["version"],
                "forwarding": {"before": 0, "after": 1},
                "processes": {name: {"pid": 10 * len(self.calls) + index, "start_ticks": 10}
                              for index, name in enumerate(rehearsal.DAEMON_NAMES)}}

    def test_native_handoff_orders_stopped_copy_recovery_and_new_process_observations(self):
        with patch.object(rehearsal, "run_tool", side_effect=self.run_tool):
            report = rehearsal.handoff(self.root, self.slots, "fixture", self.observe)
        self.assertEqual(self.calls, [("prior", "original.db", 3, True), ("candidate", "converted.db", 4, False),
                                      ("restored", "restored.db", 3, False)])
        self.assertTrue(report["original_bytes_restored_before_start"])
        self.assertFalse(report["guest_reboot_observed"])
        self.assertEqual((self.root / "original.db").read_bytes(), (self.root / "restored.db").read_bytes())
        self.assertNotEqual(report["sealed_database_sha256"], report["candidate_database_sha256"])

    def test_changed_candidate_configuration_prevents_restore_start(self):
        def observe(*args, **kwargs):
            result = self.observe(*args, **kwargs)
            if self.calls[-1][0] == "candidate":
                result["rows"]["Bridge"][0]["name"] = "unexpected"
            return result

        with (patch.object(rehearsal, "run_tool", side_effect=self.run_tool),
              self.assertRaisesRegex(RuntimeError, "candidate did not keep fixture configuration")):
            rehearsal.handoff(self.root, self.slots, "fixture", observe)
        self.assertEqual(len(self.calls), 2)
        self.assertFalse((self.root / "restored.db").exists())

    def test_corrupted_seal_prevents_restore_start(self):
        def observe(*args, **kwargs):
            result = self.observe(*args, **kwargs)
            if self.calls[-1][0] == "candidate":
                path = self.root / "seal/old.db"
                path.chmod(0o600)
                path.write_bytes(b"corrupted")
            return result

        with (patch.object(rehearsal, "run_tool", side_effect=self.run_tool),
              self.assertRaisesRegex(RuntimeError, "sealed old database or schema differs")):
            rehearsal.handoff(self.root, self.slots, "fixture", observe)
        self.assertEqual(len(self.calls), 2)
        self.assertFalse((self.root / "restored.db").exists())

    def test_candidate_hash_is_taken_after_shutdown_and_tamper_blocks_restore(self):
        def observe(*args, **kwargs):
            result = self.observe(*args, **kwargs)
            if self.calls[-1][0] == "candidate":
                (self.root / "converted.db").write_bytes(b"candidate checkpoint from daemon shutdown")
            return result

        with patch.object(rehearsal, "run_tool", side_effect=self.run_tool):
            pending = rehearsal.prepare_handoff(self.root, self.slots, "fixture", observe)
            self.assertEqual(pending["candidate_database_sha256"],
                             rehearsal.checksum(b"candidate checkpoint from daemon shutdown"))
            (self.root / "converted.db").write_bytes(b"unexpected candidate")
            with self.assertRaisesRegex(RuntimeError, "candidate database differs"):
                rehearsal.restore_handoff(self.root, self.root, self.slots["prior"], pending, observe)
        self.assertEqual(len(self.calls), 2)
        self.assertFalse((self.root / "restored.db").exists())

    def test_startup_failure_reaps_both_known_children(self):
        children = [Mock(pid=14), Mock(pid=15)]
        runtime = {name: {"path": self.root / name, "sha256": "a" * 64} for name in rehearsal.DAEMON_NAMES}
        with (patch.object(rehearsal.subprocess, "Popen", side_effect=children),
              patch.object(rehearsal, "stop_child") as stop,
              patch.object(rehearsal, "connect_peer", return_value=nullcontext()),
              patch.object(rehearsal, "wait_for", side_effect=[None, RuntimeError("fixture switch socket unavailable")])):
            with self.assertRaisesRegex(RuntimeError, "fixture switch socket unavailable"):
                with rehearsal.running_pair(self.root, runtime, self.root / "private.db", "prior"):
                    self.fail("start succeeded without both sockets")
        self.assertEqual(stop.call_args_list, [call(children[1]), call(children[0])])

    def test_child_stop_reaps_after_bounded_termination(self):
        child = Mock()
        child.poll.return_value = None
        child.wait.side_effect = [subprocess.TimeoutExpired("fixture", 4), 0]
        self.assertFalse(rehearsal.stop_child(child))
        self.assertEqual(child.mock_calls, [call.poll(), call.terminate(), call.wait(timeout=4), call.kill(), call.wait(timeout=4)])

    def test_rpc_requires_exact_response_id_and_bounds_partial_reads(self):
        connection = Mock()
        connection.recv.side_effect = [b'{"id":"fixture",', b'"result":{"version":"8.5.1"},"error":null}']
        with patch.object(rehearsal, "connect_peer", return_value=nullcontext(connection)):
            self.assertEqual(rehearsal.ovsdb_rpc(self.root / "db.sock", SimpleNamespace(pid=1), "get_schema", ["Open_vSwitch"]),
                             {"version": "8.5.1"})
            connection.recv.side_effect = [b'{"id":"other","result":null,"error":null}']
            with self.assertRaisesRegex(RuntimeError, "fixture OVSDB RPC response differs"):
                rehearsal.ovsdb_rpc(self.root / "db.sock", SimpleNamespace(pid=1), "get_schema", ["Open_vSwitch"])


if __name__ == "__main__":
    unittest.main()
