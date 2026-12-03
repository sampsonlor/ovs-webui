import json
import unittest
from types import SimpleNamespace

import qualify_stp_port_runtime as qualification


NONCE = "a" * 64
PORT_UUID = "1eaa07b2-586d-44f0-b401-456bde5dcc35"
IFACE_UUID = "914efcdd-2359-4ecf-b939-5d84fcb946c1"
RUNTIME_UUID = "1249da6f-dba1-450c-9c56-30b59d40d900"
OTHER_UUID = "b2529797-6c0d-4ec3-a7b0-c35a951f4b21"
ANCHORS = {name: "recorded-" + name for name in qualification.ANCHORS}
TARGET = {"ovs_uuid": PORT_UUID, "interface_uuid": IFACE_UUID, "ofport": 2, "ifindex": 11}


def observed():
    return {"schema_version": qualification.SCHEMA, "nonce": NONCE, "state": "known",
            "fence": dict(ANCHORS), "port": {**TARGET, "runtime_instance_id": RUNTIME_UUID,
                                           "protocol": "rstp", "configured_path_cost": 1234,
                                           "installed_path_cost": 1234}}


def parse(report):
    return qualification.load_port_reply(json.dumps(report), NONCE)


class PortWitnessContract(unittest.TestCase):
    def test_accepts_only_matching_port_and_runtime_install(self):
        value = parse(observed())
        self.assertEqual(qualification.port_observation(value, ANCHORS, TARGET, 1234), RUNTIME_UUID)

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
