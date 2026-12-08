import json
from pathlib import Path
import tempfile
import unittest
from types import SimpleNamespace
from unittest.mock import patch

import qualify_stp_port_runtime as qualification


NONCE = "a" * 64
PORT_UUID = "1eaa07b2-586d-44f0-b401-456bde5dcc35"
IFACE_UUID = "914efcdd-2359-4ecf-b939-5d84fcb946c1"
RUNTIME_UUID = "1249da6f-dba1-450c-9c56-30b59d40d900"
OTHER_UUID = "b2529797-6c0d-4ec3-a7b0-c35a951f4b21"
KNOWN_BRIDGE = Path(__file__).resolve().parents[2] / "internal/ovswitness/testdata/known.json"
ANCHORS = qualification.fence(json.loads(KNOWN_BRIDGE.read_text(encoding="utf-8")))
TARGET = {"ovs_uuid": PORT_UUID, "interface_uuid": IFACE_UUID, "ofport": 2, "ifindex": 11}


def observed():
    return {"schema_version": qualification.SCHEMA, "nonce": NONCE, "state": "known",
            "fence": dict(ANCHORS), "port": {**TARGET, "runtime_instance_id": RUNTIME_UUID,
                                           "protocol": "rstp", "configured_path_cost": 1234,
                                           "installed_path_cost": 1234}}


def parse(report):
    return qualification.load_port_reply(json.dumps(report), NONCE)


class BindingDiagnosticLog(unittest.TestCase):
    def setUp(self):
        temp = self.enterContext(tempfile.TemporaryDirectory())
        self.log = Path(temp) / "ovs-vswitchd.log"

    def test_collects_only_one_fixed_code_after_the_rpc_offset(self):
        old = b"2026-12-03T00:00:00Z|00001|bridge|INFO|ovs-webui-rstp-port-diagnostic=LIVE_PORT_RELATION\n"
        ignored = b"2026-12-03T00:00:01Z|00002|bridge|INFO|ovs-webui-rstp-port-diagnostic=/private/path\n"
        current = b"2026-12-03T00:00:01Z|00003|bridge|INFO|ovs-webui-rstp-port-diagnostic=CAPTURE_NETDEV_SEQ_CHANGED\n"
        self.log.write_bytes(old + ignored + current)
        self.assertEqual(qualification.binding_diagnostic(self.log, len(old)),
                         {"code": "CAPTURE_NETDEV_SEQ_CHANGED"})

    def test_accepts_only_allowlisted_sequence_sources_on_stale_capture(self):
        prefix = b"2026-12-03T00:00:01Z|00003|bridge|INFO|ovs-webui-rstp-port-diagnostic="
        for code, source, expected in (
            (b"CAPTURE_NETDEV_SEQ_CHANGED", b"RTNL_IPV4_ADDRESS", "RTNL_IPV4_ADDRESS"),
            (b"CAPTURE_NETDEV_SEQ_CHANGED", b"UNATTRIBUTED", "UNATTRIBUTED"),
            (b"CAPTURE_NETDEV_SEQ_CHANGED", b"MULTIPLE_TRACKED", "MULTIPLE_TRACKED"),
            (b"CAPTURE_NETDEV_SEQ_CHANGED", b"10.0.0.8", None),
            (b"CAPTURE_NETDEV_SEQ_CHANGED", b"RTNL_IPV4_ADDRESS address=10.0.0.8", None),
            (b"CAPTURE_IFINDEX_CHANGED", b"RTNL_IPV4_ADDRESS", None),
        ):
            with self.subTest(code=code, source=source):
                self.log.write_bytes(prefix + code + b" sequence_source=" + source + b"\n")
                entry = {"code": code.decode("ascii")}
                if expected is not None:
                    entry["sequence_source"] = expected
                self.assertEqual(qualification.binding_diagnostic(self.log, 0), entry)

    def test_discards_truncated_and_unknown_entries_and_does_not_guess(self):
        prefix = b"2026-12-03T00:00:00Z|00001|bridge|INFO|ovs-webui-rstp-port-diagnostic="
        self.log.write_bytes(prefix + b"CAPTURE_NETDEV_SEQ_CHANGED")
        self.assertEqual(qualification.binding_diagnostic(self.log, 0), {"code": "DIAGNOSTIC_MISSING"})
        self.log.write_bytes(prefix + b"UNKNOWN_TOKEN\n")
        self.assertEqual(qualification.binding_diagnostic(self.log, 0), {"code": "DIAGNOSTIC_MISSING"})
        self.log.write_bytes((prefix + b"CAPTURE_NETDEV_SEQ_CHANGED\n") * 2)
        self.assertEqual(qualification.binding_diagnostic(self.log, 0), {"code": "DIAGNOSTIC_AMBIGUOUS"})

    def test_caps_reads_and_missing_logs(self):
        self.assertEqual(qualification.binding_diagnostic(self.log, 0), {"code": "DIAGNOSTIC_UNAVAILABLE"})
        self.log.write_bytes(b"x" * 8193)
        self.assertEqual(qualification.binding_diagnostic(self.log, 0), {"code": "DIAGNOSTIC_LOG_LIMIT"})

    def test_known_read_can_supply_an_incarnation_reason_without_accepting_rotation(self):
        self.log.write_bytes(
            b"2026-12-03T00:00:00Z|00001|bridge|INFO|ovs-webui-rstp-port-diagnostic=ROTATION_IFINDEX_CHANGED\n",
        )
        diagnostic = qualification.binding_diagnostic(self.log, 0)
        with self.assertRaises(qualification.QualificationError) as raised:
            qualification.require_same_incarnation(
                "owp-a", {"owp-a": OTHER_UUID}, {"owp-a": RUNTIME_UUID}, {"owp-a": diagnostic},
            )
        self.assertEqual(raised.exception.binding_diagnostic, {"slot": "target", "code": "ROTATION_IFINDEX_CHANGED"})


class RetiredPortProof(unittest.TestCase):
    def setUp(self):
        self.proof = parse(observed())
        self.current = {**ANCHORS, "configuration_epoch": "13", "idl_seqno": "18",
                        "root_next_cfg": "6", "runtime_input_digest": "f" * 64}
        self.previous = {"owp-b": self.proof}
        self.targets = {"owp-b": (TARGET, "1234")}
        self.costs = {"owp-b": 1234}

    def reject_retired(self):
        return qualification.reject_retired_port_proofs(
            self.previous, self.current, self.targets, self.costs,
        )

    def test_rejects_fresh_epoch_reuse_of_a_formerly_valid_port_proof(self):
        self.assertEqual(self.reject_retired(), 1)

    def test_requires_a_real_reconfiguration_on_the_same_authority(self):
        for key in ("root_next_cfg", "runtime_input_digest", "configuration_epoch"):
            with self.subTest(key=key):
                updated = self.current
                self.current = {**updated, key: ANCHORS[key]}
                with self.assertRaisesRegex(qualification.QualificationError, "did not retire"):
                    self.reject_retired()
                self.current = updated
        self.current["authority_epoch"] = "10"
        with self.assertRaisesRegex(qualification.QualificationError, "changed source authority"):
            self.reject_retired()

    def test_rejects_a_nonmatching_independent_sibling_identity(self):
        self.targets["owp-b"] = ({**TARGET, "ofport": 3}, "1234")
        with self.assertRaisesRegex(qualification.QualificationError, "wrong target ofport"):
            self.reject_retired()

    def test_holds_if_the_validator_accepts_an_old_proof_under_a_new_fence(self):
        with patch.object(qualification, "port_observation", return_value=RUNTIME_UUID):
            with self.assertRaisesRegex(qualification.QualificationError, "was accepted under a fresh source fence"):
                self.reject_retired()


class PortWitnessSampleWindow(unittest.TestCase):
    def setUp(self):
        self.before = {**ANCHORS, "configuration_epoch": "9", "idl_seqno": "12"}
        self.reply = observed()
        self.reply["fence"] = dict(self.before)
        self.targets = {"owp-a": (TARGET, "1234")}
        self.costs = {"owp-a": 1234}

    def check(self, end, expected_denial=None):
        return qualification.check_sample_window(
            self.before, end, {"owp-a": parse(self.reply)}, self.targets, self.costs, expected_denial,
        )

    def test_accepts_stable_bracketing_around_exact_port_proof(self):
        self.assertEqual(self.check(self.before), {"owp-a": RUNTIME_UUID})

    def test_recollects_after_a_proven_same_source_epoch_advance(self):
        after = {**self.before, "configuration_epoch": "10", "idl_seqno": "13"}
        self.assertIsNone(self.check(after))
        self.reply["fence"] = after
        self.assertIsNone(self.check(after))

    def test_rejects_changed_immutable_source_during_epoch_advance(self):
        for key in qualification.ANCHORS - qualification.SAMPLING_EPOCHS.keys():
            with self.subTest(key=key):
                after = {**self.before, "configuration_epoch": "10", key: "other"}
                with self.assertRaisesRegex(qualification.QualificationError, "source identity"):
                    self.check(after)

    def test_rejects_out_of_window_reply_or_reversed_epoch(self):
        self.reply["fence"]["configuration_epoch"] = "11"
        with self.assertRaisesRegex(qualification.QualificationError, "outside"):
            self.check({**self.before, "configuration_epoch": "10"})
        with self.assertRaisesRegex(qualification.QualificationError, "backwards"):
            self.check({**self.before, "idl_seqno": "11"})

    def test_rejects_noncanonical_or_out_of_range_wire_counters(self):
        for bad in (12, True, "", "012", "+12", "-1", "１２", "12\n"):
            with self.subTest(counter=bad):
                self.reply["fence"]["idl_seqno"] = bad
                with self.assertRaisesRegex(qualification.QualificationError, "canonical decimal string"):
                    self.check(self.before)
        self.reply["fence"]["idl_seqno"] = "12"
        for key, invalid in (("idl_seqno", "4294967296"), ("configuration_epoch", "18446744073709551615")):
            with self.subTest(counter=key):
                with self.assertRaisesRegex(qualification.QualificationError, "native range"):
                    self.check({**self.before, key: invalid})

    def test_known_wrong_native_value_or_denial_cannot_be_retried(self):
        after = {**self.before, "configuration_epoch": "10"}
        with self.assertRaisesRegex(qualification.QualificationError, "unqualified Port"):
            self.check(after, qualification.UNAPPLIED)
        self.reply["port"]["installed_path_cost"] = 4321
        with self.assertRaisesRegex(qualification.QualificationError, "installed cost"):
            self.check(after)

    def test_transient_denial_requires_a_proven_crossed_epoch(self):
        self.reply = {"schema_version": qualification.SCHEMA, "nonce": NONCE,
                      "state": "withheld", "reason": "PORT_BINDING_UNPROVEN"}
        with self.assertRaises(qualification.QualificationError) as raised:
            self.check(self.before)
        self.assertEqual(raised.exception.withheld_reason, "PORT_BINDING_UNPROVEN")
        self.assertIsNone(self.check({**self.before, "configuration_epoch": "10"}))

    def test_diagnostic_does_not_accept_stable_withholding(self):
        denied = {"schema_version": qualification.SCHEMA, "nonce": NONCE,
                  "state": "withheld", "reason": "PORT_BINDING_UNPROVEN"}
        with self.assertRaises(qualification.QualificationError) as raised:
            qualification.check_sample_window(
                self.before, self.before, {"owp-a": parse(denied)}, self.targets, self.costs, None,
                {"owp-a": {"code": "CAPTURE_NETDEV_SEQ_CHANGED", "sequence_source": "RTNL_IPV6_ADDRESS"}},
            )
        self.assertEqual(raised.exception.withheld_reason, "PORT_BINDING_UNPROVEN")
        self.assertEqual(raised.exception.binding_diagnostic, {
            "slot": "target", "code": "CAPTURE_NETDEV_SEQ_CHANGED", "sequence_source": "RTNL_IPV6_ADDRESS",
        })


class PortWitnessContract(unittest.TestCase):
    def test_accepts_only_matching_port_and_runtime_install(self):
        value = parse(observed())
        self.assertEqual(qualification.port_observation(value, ANCHORS, TARGET, 1234), RUNTIME_UUID)

    def test_v2_requires_typed_installed_parameters_without_changing_v1(self):
        value = observed()
        value["schema_version"] = qualification.PARAMETER_SCHEMA
        value["port"].update(configured_priority=0, installed_priority=0,
                             configured_admin_edge=False, installed_admin_edge=False)
        decoded = qualification.load_port_reply(json.dumps(value), NONCE, schema=qualification.PARAMETER_SCHEMA)
        self.assertEqual(qualification.port_observation(decoded, ANCHORS, TARGET, 1234), RUNTIME_UUID)
        qualification.check_port_parameters(decoded["port"], (0, False))
        with self.assertRaisesRegex(qualification.QualificationError, "parameters differed"):
            qualification.check_port_parameters(decoded["port"], (0, True))
        with self.assertRaisesRegex(qualification.QualificationError, "capability"):
            parse(value)
        for field, invalid in (("installed_priority", True), ("configured_priority", 17),
                               ("installed_priority", 256), ("configured_admin_edge", 0),
                               ("installed_admin_edge", "false")):
            with self.subTest(field=field, invalid=invalid):
                port = {**value["port"], field: invalid}
                with self.assertRaisesRegex(qualification.QualificationError, "invalid RSTP Port"):
                    qualification.load_port_reply(json.dumps({**value, "port": port}), NONCE,
                                                  schema=qualification.PARAMETER_SCHEMA)
        port = {k: v for k, v in value["port"].items() if k != "installed_priority"}
        with self.assertRaisesRegex(qualification.QualificationError, "port observation shape"):
            qualification.load_port_reply(json.dumps({**value, "port": port}), NONCE,
                                          schema=qualification.PARAMETER_SCHEMA)

    def test_rejects_wrong_nonce_or_schema(self):
        for field in ("nonce", "schema_version"):
            with self.subTest(field=field):
                value = observed()
                value[field] = "unexpected"
                with self.assertRaises(qualification.QualificationError):
                    parse(value)

    def test_rejects_wrong_bridge_authority_or_digest(self):
        for field in ("bridge_uuid", "authority_epoch", "runtime_input_digest"):
            with self.subTest(field=field):
                value = observed()
                value["fence"][field] = "different"
                with self.assertRaises(qualification.QualificationError):
                    qualification.port_observation(parse(value), ANCHORS, TARGET, 1234)

    def test_rejects_replacement_ofport_and_unapplied_value(self):
        for field, wrong in (("ovs_uuid", OTHER_UUID), ("interface_uuid", OTHER_UUID), ("ofport", 3),
                             ("ifindex", 12), ("installed_path_cost", 4321), ("protocol", "stp")):
            with self.subTest(field=field):
                value = observed()
                value["port"][field] = wrong
                with self.assertRaises(qualification.QualificationError):
                    qualification.port_observation(parse(value), ANCHORS, TARGET, 1234)

    def test_refuses_bool_index_and_noncanonical_identity(self):
        for field, wrong in (("ofport", True), ("runtime_instance_id", RUNTIME_UUID.upper())):
            with self.subTest(field=field):
                value = observed()
                value["port"][field] = wrong
                with self.assertRaises(qualification.QualificationError):
                    qualification.port_observation(parse(value), ANCHORS, TARGET, 1234)

    def test_accepts_withheld_reason_and_rejects_hidden_payload(self):
        report = {"schema_version": qualification.SCHEMA, "nonce": NONCE,
                  "state": "withheld", "reason": "PORT_BINDING_UNPROVEN"}
        self.assertEqual(parse(report), report)
        for field, wrong in (("port", TARGET), ("reason", "unbounded debug text")):
            with self.subTest(field=field), self.assertRaises(qualification.QualificationError):
                parse({**report, field: wrong})

    def test_rejects_duplicate_open_and_oversized_frames(self):
        raw = json.dumps(observed())
        with self.assertRaises(qualification.QualificationError):
            qualification.load_port_reply('{"nonce":"other",' + raw[1:], NONCE)
        with self.assertRaises(qualification.QualificationError):
            parse({**observed(), "debug": "unexpected field"})
        with self.assertRaises(qualification.QualificationError):
            qualification.load_port_reply(raw + " " * qualification.MAX_REPLY, NONCE)

    def test_oracle_uses_exact_lab_names_and_rejects_duplicate_rows(self):
        fixture = SimpleNamespace(root=qualification.Path("synthetic-fixture"))
        row = "owp-a  Designated Forwarding 1234 128.1\n"
        table = "Interface Role State Cost Pri.Nbr\n" + row + "owp-b Designated Forwarding 2345 128.2\n"
        module = SimpleNamespace(control=lambda *_: {"error": None, "result": table})
        self.assertEqual(qualification.installed_costs(fixture, module), {"owp-a": 1234, "owp-b": 2345})
        module.control = lambda *_: {"error": None, "result": table + row}
        with self.assertRaises(qualification.QualificationError):
            qualification.installed_costs(fixture, module)


if __name__ == "__main__":
    unittest.main()
