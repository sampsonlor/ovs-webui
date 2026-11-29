import json
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import noble_ovs_conversion_rehearsal as rehearsal


class FileTool:
    """Only verifies that the scaffold sends the right file operations."""

    def __init__(self, test, stages, sabotage=None):
        self.test = test
        self.stages = stages
        self.sabotage = sabotage
        self.events = []
        self.ids = {name: f"00000000-0000-4000-8000-00000000000{index}"
                    for index, name in enumerate(("Open_vSwitch", "Bridge", "Flow_Table"), start=1)}

    def __call__(self, root, tool, command, db, *rest):
        self.test.assertEqual(db.parent, root)
        slot = "prior" if tool == self.stages["prior"]["tool"] else "candidate"
        self.events.append((command, db.name, slot))
        if command == "create":
            self.test.assertEqual(db.name, "original.db")
            self.test.assertEqual(rest, (self.stages["prior"]["schema"],))
            self.test.assertFalse(db.exists())
            db.write_bytes(rehearsal.json_bytes({"slot": "prior"}))
            return ""
        data = json.loads(db.read_bytes())
        if command == "convert":
            self.test.assertEqual((db.name, rest, slot), ("converted-copy.db", (self.stages["candidate"]["schema"],), "candidate"))
            self.test.assertEqual(db.read_bytes(), (root / "original.db").read_bytes())
            self.test.assertEqual(db.read_bytes(), (root / "seal/old.db").read_bytes())
            self.test.assertTrue((root / "seal/manifest.json").is_file())
            self.test.assertEqual((root / "seal/schema").read_bytes(), self.stages["prior"]["schema"].read_bytes())
            if self.sabotage:
                self.sabotage(root)
            data["slot"] = "candidate"
            db.write_bytes(rehearsal.json_bytes(data))
            return ""
        if db.name == "recovered.db":
            self.test.assertFalse((root / "original.db").exists())
            self.test.assertEqual(db.read_bytes(), (root / "seal/old.db").read_bytes())
        if command.startswith("db-"):
            field = {"db-name": "name", "db-version": "version", "db-cksum": "ovsdb_cksum"}[command]
            return self.stages[data["slot"]]["identity"][field]
        scope, *operations = json.loads(rest[0])
        self.test.assertEqual(scope, "Open_vSwitch")
        if command == "transact" and db.name == "original.db":
            self.test.assertEqual([row["table"] for row in operations], ["Flow_Table", "Bridge", "Open_vSwitch"])
            data["prefixes"] = operations[0]["row"]["prefixes"]
            data["marker"] = operations[-1]["row"]["external_ids"]
            db.write_bytes(rehearsal.json_bytes(data))
            return json.dumps([{"uuid": ["uuid", self.ids[row["table"]]]} for row in operations])
        if command == "transact":
            self.test.assertEqual((db.name, slot, len(operations)), ("converted-copy.db", "candidate", 1))
            self.test.assertEqual(operations[0]["where"], [["_uuid", "==", ["uuid", self.ids["Flow_Table"]]]])
            data["prefixes"] = operations[0]["row"]["prefixes"]
            db.write_bytes(rehearsal.json_bytes(data))
            return '[{"count":1}]'
        self.test.assertEqual(command, "query")
        values = {"Open_vSwitch": data["marker"], "Bridge": "rehearsal0", "Flow_Table": data["prefixes"]}
        return json.dumps([{"rows": [{"_uuid": ["uuid", self.ids[row["table"]]], row["columns"][1]: values[row["table"]]}]}
                           for row in operations])


class OVSDBConversionRehearsalTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()
        self.stages = {}
        for slot, version, cksum in (("prior", "8.5.0", "123 456"), ("candidate", "8.5.1", "234 567")):
            schema = self.root / (slot + ".schema")
            schema.write_bytes(slot.encode())
            self.stages[slot] = {"tool": self.root / f"{slot}-tool", "schema": schema, "tool_sha256": "a" * 64,
                                 "identity": {"name": "Open_vSwitch", "version": version, "ovsdb_cksum": cksum,
                                              "sha256": rehearsal.checksum(schema.read_bytes())}}

    def test_rehearsal_converts_only_copy_and_reopens_recovered_exact_old_bytes(self):
        tool = FileTool(self, self.stages)
        report = rehearsal.rehearse(self.root, self.stages, "fixed-local-marker", "amd64", tool)
        self.assertEqual(report["architecture"], "amd64")
        self.assertTrue(report["independent_old_byte_recovery"])
        self.assertNotEqual(report["sealed_database_sha256"], report["converted_database_sha256"])
        self.assertNotEqual(report["converted_database_sha256"], report["candidate_four_prefix_database_sha256"])
        self.assertEqual((self.root / "held-original.db").read_bytes(), (self.root / "recovered.db").read_bytes())
        self.assertEqual([event for event in tool.events if event[0] == "convert"], [("convert", "converted-copy.db", "candidate")])

    def test_corrupted_seal_cannot_fall_back_to_original(self):
        def corrupt(root):
            path = root / "seal/old.db"
            path.chmod(0o600)
            path.write_bytes(b"changed outside sealed state")

        with self.assertRaisesRegex(RuntimeError, "sealed old database or schema differs"):
            rehearsal.rehearse(self.root, self.stages, "fixed-local-marker", "amd64", FileTool(self, self.stages, corrupt))
        self.assertFalse((self.root / "recovered.db").exists())
        self.assertTrue((self.root / "held-original.db").is_file())

    def test_detects_changed_original_and_refuses_existing_destination(self):
        def corrupt(root):
            (root / "original.db").write_bytes(b"unexpected changed original")

        with self.assertRaisesRegex(RuntimeError, "original database changed"):
            rehearsal.rehearse(self.root, self.stages, "fixed-local-marker", "amd64", FileTool(self, self.stages, corrupt))
        untouched = FileTool(self, self.stages)
        with self.assertRaisesRegex(RuntimeError, "must be new"):
            rehearsal.rehearse(self.root, self.stages, "fixed-local-marker", "amd64", untouched)
        self.assertEqual(untouched.events, [])

    def test_native_tool_uses_only_the_fixture_runtime_environment(self):
        tool = self.root / "ovsdb-tool"
        database = self.root / "exact.db"
        with patch.object(rehearsal.subprocess, "run", return_value=SimpleNamespace(returncode=0, stdout=b"Open_vSwitch\n")) as run:
            self.assertEqual(rehearsal.run_tool(self.root, tool, "db-name", database), "Open_vSwitch")
        self.assertEqual(run.call_args.args[0], [str(tool), "db-name", str(database)])
        self.assertEqual(run.call_args.kwargs["cwd"], self.root)
        self.assertEqual(run.call_args.kwargs["env"], {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C",
                                                     "HOME": str(self.root), "TMPDIR": str(self.root),
                                                     "LD_LIBRARY_PATH": str(self.root / "lib")})

    def test_native_tool_library_identity_mismatch_refuses_extraction(self):
        metadata = {name: dict(value) for name, value in rehearsal.TOOL_LIBRARIES["amd64"].items()}
        metadata["libunbound8"]["sha256"] = "0" * 64
        with (patch.object(rehearsal, "download_archive_packages", return_value=metadata) as fetch,
              patch.object(rehearsal, "open_deb_payload") as extract):
            with self.assertRaisesRegex(RuntimeError, "reviewed OVSDB tool library archive identity differs"):
                rehearsal.stage_tool_libraries(self.root, "amd64")
        self.assertEqual(fetch.call_args.args[1:3], ("amd64", "ubuntu"))
        extract.assert_not_called()
        self.assertFalse((self.root / "lib").exists())

    def test_arm64_refuses_amd64_runtime_libraries_and_signed_input_metadata(self):
        with (patch.object(rehearsal, "download_archive_packages", return_value=rehearsal.TOOL_LIBRARIES["amd64"]) as fetch,
              patch.object(rehearsal, "open_deb_payload") as extract):
            with self.assertRaisesRegex(RuntimeError, "reviewed OVSDB tool library archive identity differs"):
                rehearsal.stage_tool_libraries(self.root, "arm64")
        self.assertEqual(fetch.call_args.args[1:3], ("arm64", "ubuntu"))
        extract.assert_not_called()
        manifest = rehearsal.json_bytes({"scope": "signed-ovs-rehearsal-inputs-only", "snapshot": rehearsal.REVIEWED_SNAPSHOT,
                                         "architecture": "amd64", "schema_bytes_equal": False,
                                         "slots": {"prior": {}, "candidate": {}}})
        (self.root / "manifest.json").write_bytes(manifest)
        with self.assertRaisesRegex(RuntimeError, "signed-input manifest scope differs"):
            rehearsal.stage_inputs(self.root, rehearsal.checksum(manifest), self.root, "arm64")
        self.assertFalse((self.root / "prior").exists())


if __name__ == "__main__":
    unittest.main()
