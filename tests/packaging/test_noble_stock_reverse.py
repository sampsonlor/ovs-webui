from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import noble_stock_reverse as reverse
import noble_stock_transition as forward
import noble_stock_transition_planner as planner


BOOT = "9f6f378b-21cf-43c5-9d08-438e1f9b5fa8"
PINS = {"intent_sha256": "1" * 64, "prior_database_sha256": "2" * 64, "candidate_status_sha256": "3" * 64}


def identity(arch="amd64"):
    return {"architecture": arch, "machine_id": "4" * 32, "boot_id": BOOT, "overlay_sha256": "5" * 64,
            "input_manifest_sha256": "6" * 64}


def downgraded(arch):
    version = planner.PRIOR[arch][1]
    rows = {name: {"version": version, "architecture": arch, "sha256": "a" * 64} for name in forward.apt.OVS}
    output = ["Reading package lists...", "Building dependency tree...", "Reading state information...",
              "Suggested packages:", "  openvswitch-doc", "The following packages will be DOWNGRADED:",
              "  " + " ".join(rows), "0 upgraded, 0 newly installed, 3 downgraded, 0 to remove and 0 not upgraded."]
    for op in ("Inst", "Conf"):
        for name in rows:
            previous = f" [{forward.apt.TARGET}]" if op == "Inst" else ""
            broken = " [openvswitch-switch]" if op == "Inst" else ""
            output.append(f"{op} {name}{previous} ({version} local-deb [{arch}]){broken}")
    return rows, ("\n".join(output) + "\n").encode()


def admitted_plan():
    arch = "amd64"
    rows, raw = downgraded(arch)
    paths = dict.fromkeys(rows, "/unused")
    actions = planner.parse_downgrade(raw, arch, rows, paths)
    doc = {**identity(arch), "scope": planner.PLAN_SCOPE, "direction": "rollback", "snapshot": forward.apt.SNAPSHOT,
           "daemon_manifest_sha256": identity(arch)["input_manifest_sha256"], "stock_receipt_sha256": forward.apt.STOCK_PINS[arch],
           "dpkg_status_sha256": PINS["candidate_status_sha256"], "native_output_sha256": "b" * 64, "apt": "apt 2.8.3 (amd64)",
           "actions_sha256": forward.apt.digest(forward.admission.canonical(actions)), "actions": actions,
           "input_sha256": {name: row["sha256"] for name, row in rows.items()}}
    return rows, doc


class ReverseAPTTest(unittest.TestCase):
    def test_admit_exact_three_downgrades_on_both_pinned_architectures(self):
        for arch in planner.PRIOR:
            with self.subTest(arch=arch):
                rows, raw = downgraded(arch)
                actions = planner.parse_downgrade(raw, arch, rows, dict.fromkeys(rows, "/unused"))
                self.assertEqual(len(actions), 6)
                self.assertEqual({(a["package"], a["version"], a["architecture"]) for a in actions},
                                 {(name, planner.PRIOR[arch][1], arch) for name in rows})

    def test_refuse_stale_candidate_wrong_direction_and_external_breaks(self):
        rows, raw = downgraded("amd64")
        for bad in (raw.replace(b"DOWNGRADED", b"upgraded"), raw.replace(b"3 downgraded", b"2 downgraded"),
                    raw.replace(b"[openvswitch-switch]", b"[libc6]"),
                    raw.replace(forward.apt.TARGET.encode(), b"3.3.0-1ubuntu1"),
                    raw + b"Remv openvswitch-common [3.3.9]\n"):
            with self.subTest(data=bad[:90]), self.assertRaises(ValueError):
                planner.parse_downgrade(bad, "amd64", rows, dict.fromkeys(rows, "/unused"))

    def test_reverse_args_only_point_to_prior_media(self):
        rows, _ = downgraded("amd64")
        sources = forward.archive_paths("rollback", rows)
        self.assertEqual(set(sources), set(rows))
        self.assertTrue(all(path.parent.name == "prior" for path in sources.values()))


class ReverseClassificationTest(unittest.TestCase):
    def test_refused_plan_does_not_call_a_package_action(self):
        rows, _ = admitted_plan()
        prior = {"prior_database_sha256": PINS["prior_database_sha256"]}
        candidate = {"intent_sha256": PINS["intent_sha256"], "transaction": {"after_status_sha256": PINS["candidate_status_sha256"]}}
        with patch.object(forward, "call_guest", side_effect=ValueError("bad plan")) as call:
            report = reverse.run_reverse(Path("/work"), None, "a"*32, identity(), rows, prior, candidate)
            self.assertEqual(report, reverse.failure("plan-refused", "not-started"))
            self.assertEqual(call.call_count, 1)
            self.assertEqual(call.call_args.args[4], "plan-rollback")

    def test_distinguish_before_marker_after_marker_and_ambiguous_transport(self):
        for stage, status in ((reverse.ADMISSION_REFUSED, "admission-refused"),
                              (reverse.DISPATCH_RECORDED, "post-dispatch-failure"),
                              (reverse.AFTER_DISPATCH, "post-dispatch-failure"),
                              (reverse.CHECKPOINT_UNKNOWN, "dispatch-unknown")):
            output = f"package fixture stage: {stage}\n".encode()
            error = forward.qemu.guest_failure("stock-noble-transition", output, exit_status=1)
            self.assertEqual(reverse.dispatch_failure(RuntimeError(error))["status"], status)
        self.assertEqual(reverse.dispatch_failure(RuntimeError("SSH lost"))["status"], "dispatch-unknown")

    def test_post_dispatch_failure_records_checkpoint_before_closing_guest(self):
        _, plan = admitted_plan()
        approved = {"pins":PINS,"plan":forward.plan_pin(plan)}
        intent = {"prior_witness_sha256":"d"*64,"prior_database_sha256":PINS["prior_database_sha256"]}
        with (tempfile.TemporaryDirectory() as work, patch.object(forward, "ROOT", Path(work)),
              patch.object(forward, "STATE", Path(work)), patch.object(reverse, "verify_start", return_value=(intent, {})),
              patch.object(reverse, "check_unchanged_target"), patch.object(forward, "read_prior"),
              patch.object(forward, "progress") as progress, patch.object(reverse, "record") as record):
            def dispatch(*args, before_effect, **kwargs):
                before_effect(plan)
                raise OSError("test dispatch failed")
            with patch.object(forward, "dispatch", side_effect=dispatch):
                with self.assertRaises(OSError):
                    reverse.guest_reverse("rollback", identity(), approved)
            self.assertEqual(record.call_count, 1)
            self.assertEqual(record.call_args.args[0].name, "reverse-dispatch.json")
            self.assertEqual([entry.args[0] for entry in progress.call_args_list],
                             [reverse.DISPATCH_RECORDED, reverse.AFTER_DISPATCH])

    def test_torn_checkpoint_is_explicitly_uncertain(self):
        _, plan = admitted_plan()
        args = {"pins":PINS,"plan":forward.plan_pin(plan)}
        intent = {"prior_witness_sha256":"d"*64,"prior_database_sha256":PINS["prior_database_sha256"]}
        with (tempfile.TemporaryDirectory() as work, patch.object(forward, "ROOT", Path(work)),
              patch.object(forward, "STATE", Path(work)), patch.object(reverse, "verify_start", return_value=(intent, {})),
              patch.object(reverse, "check_unchanged_target"), patch.object(forward, "read_prior"),
              patch.object(forward, "progress") as progress):
            def record(path, _):
                path.write_bytes(b"partial")
                raise OSError("test interrupted sync")

            def dispatch(*args, before_effect, **kwargs):
                before_effect(plan)

            with patch.object(reverse, "record", side_effect=record), patch.object(forward, "dispatch", side_effect=dispatch):
                with self.assertRaises(OSError):
                    reverse.guest_reverse("rollback", identity(), args)
            self.assertEqual([entry.args[0] for entry in progress.call_args_list], [reverse.CHECKPOINT_UNKNOWN])

    def test_fresh_prior_output_remains_exact_while_only_runtime_copy_changes(self):
        with tempfile.TemporaryDirectory() as work, patch.object(forward, "STATE", Path(work)):
            paths = reverse.state_paths()
            seal = Path(work) / "seal"
            seal.mkdir()
            old, schema = b"exact prior sealed database", b"old schema"
            (seal / "old.db").write_bytes(old)
            (seal / "schema").write_bytes(schema)
            paths["candidate"].write_bytes(b"candidate remains unchanged")
            manifest = {"database_sha256":forward.apt.digest(old), "schema_sha256":forward.apt.digest(schema),
                        "marker":"native-demo"}
            (seal / "manifest.json").write_bytes(forward.json_bytes(manifest))
            row = {"_uuid":["uuid", BOOT]}
            phase = {"rows":{"Flow_Table":[row]}, "schema":"8.5.0", "processes":{},
                     "forwarding":{"before":1,"after":2}}
            prior = {"phase":phase,"seal":manifest}

            def observe(path):
                return {"inode":path.stat().st_ino,"sha256":forward.apt.digest(path.read_bytes())}

            def runtime(root, native, database, *args, **kwargs):
                self.assertEqual(database, root / "runtime.db")
                self.assertEqual(database.read_bytes(), old)
                database.write_bytes(old + b"working runtime changes")
                return phase

            intent = {"prior_database_sha256":manifest["database_sha256"], "candidate_stamp":observe(paths["candidate"])}
            with (patch.object(forward, "observed_db", side_effect=observe), patch.object(forward, "installed_slot", return_value={}),
                  patch.object(reverse.boot, "fsync_path"), patch.object(reverse.daemon, "database_schema"),
                  patch.object(reverse.daemon, "observe_pair", side_effect=runtime)):
                recovered = reverse.restore_private(identity(), paths, intent, prior)
            self.assertEqual(recovered["fresh_file_sha256"], manifest["database_sha256"])
            self.assertEqual((paths["outputs"] / "prior.db").read_bytes(), old)
            self.assertEqual(paths["candidate"].read_bytes(), b"candidate remains unchanged")
            self.assertNotEqual((paths["outputs"] / "runtime.db").read_bytes(), old)
            self.assertEqual((seal / "old.db").read_bytes(), old)

    def test_stale_target_leaves_no_recovery_file_or_package_write(self):
        with (patch.object(forward, "fence_status"), patch.object(forward, "confirm_closed_native_db"),
              patch.object(forward, "observed_db", return_value={"sha256":"candidate","inode":2})):
            before = {"candidate_stamp":{"sha256":"candidate","inode":1}}
            with self.assertRaisesRegex(ValueError, "moved or drifted"):
                reverse.check_unchanged_target({"candidate":Path("/unused")}, before)

    def test_durable_dispatch_checkpoint_refuses_a_second_execution(self):
        with tempfile.TemporaryDirectory() as work, patch.object(forward, "STATE", Path(work)):
            paths = reverse.state_paths()
            paths["dispatch"].write_text("recorded", encoding="ascii")
            with patch.object(forward.media, "private_directory"):
                with self.assertRaisesRegex(ValueError, "requires reconciliation"):
                    reverse.verify_start(identity(), PINS, paths)


if __name__ == "__main__":
    unittest.main()
