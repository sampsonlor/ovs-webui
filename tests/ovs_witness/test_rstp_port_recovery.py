import json
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import rstp_port_recovery_native as probe
import qualify_stp_port_runtime as qual


KNOWN_BRIDGE = Path(__file__).resolve().parents[2] / "internal/ovswitness/testdata/known.json"
KNOWN = json.loads(KNOWN_BRIDGE.read_text(encoding="utf-8"))
SOURCE = qual.fence(KNOWN)
TARGETS = {
    probe.TARGET: ({"ovs_uuid": "1eaa07b2-586d-44f0-b401-456bde5dcc35", "interface_uuid": "914efcdd-2359-4ecf-b939-5d84fcb946c1",
                    "ofport": 2, "ifindex": 11}, str(probe.PORT_COSTS[probe.TARGET])),
    probe.SIBLING: ({"ovs_uuid": "a722e86f-d8fa-4d1c-96fb-92e8854969a1", "interface_uuid": "0a8fdd0e-6982-4bd4-b66f-d2f1c33b7f39",
                     "ofport": 3, "ifindex": 12}, str(probe.PORT_COSTS[probe.SIBLING])),
}
INSTANCES = {probe.TARGET: "14868503-ee62-407a-9673-59db9bb315d2", probe.SIBLING: "bb3e0db9-35a7-4e58-ad48-1d656df83dd8"}
REPLY = {
    probe.TARGET: {"state": "withheld", "reason": probe.STALE_REASON, "nonce": "b" * 64},
    probe.SIBLING: {"state": "known", "fence": SOURCE, "port": {
        **TARGETS[probe.SIBLING][0], "runtime_instance_id": INSTANCES[probe.SIBLING], "protocol": "rstp",
        "configured_path_cost": probe.PORT_COSTS[probe.SIBLING], "installed_path_cost": probe.PORT_COSTS[probe.SIBLING],
    }},
}


class RecoveryProbe(unittest.TestCase):
    def verify_stale(self, code, source=None, expected_source="RTNL_IPV4_ADDRESS"):
        def read(fixture, _module, port_uuid, *, command):
            self.assertEqual(command, qual.COMMAND)
            if port_uuid == TARGETS[probe.SIBLING][0]["ovs_uuid"]:
                return REPLY[probe.SIBLING]
            self.assertEqual(port_uuid, TARGETS[probe.TARGET][0]["ovs_uuid"])
            if code != "DIAGNOSTIC_MISSING":
                suffix = "" if source is None else f" sequence_source={source}"
                log = fixture.root / "ovs-vswitchd.log"
                line = f"2026-12-03T00:00:01Z|00001|bridge|INFO|ovs-webui-rstp-port-diagnostic={code}{suffix}\n"
                log.write_bytes(line.encode("ascii"))
            return REPLY[probe.TARGET]

        report = {}
        with (tempfile.TemporaryDirectory() as directory, patch.object(qual, "settled_bridge", return_value=KNOWN),
              patch.object(qual, "port_reply", side_effect=read)):
            fixture = SimpleNamespace(root=Path(directory))
            (fixture.root / "ovs-vswitchd.log").touch()
            refused = probe.observe_stale_capture(fixture, None, SOURCE, TARGETS, INSTANCES, expected_source, report)
        return refused, report

    def test_requires_exact_witness_of_netdev_sequence_advance(self):
        refused, report = self.verify_stale(probe.STALE_DIAGNOSTIC, "RTNL_IPV4_ADDRESS")
        self.assertEqual(refused["state"], "withheld")
        self.assertEqual(report["stale_diagnostic"], "CAPTURE_NETDEV_SEQ_CHANGED")
        self.assertEqual(report["stale_sequence_source"], "RTNL_IPV4_ADDRESS")
        _, ipv6 = self.verify_stale(probe.STALE_DIAGNOSTIC, "RTNL_IPV6_ADDRESS", "RTNL_IPV6_ADDRESS")
        self.assertEqual(ipv6["stale_sequence_source"], "RTNL_IPV6_ADDRESS")
        for source in (None, "RTNL_IPV6_ADDRESS", "UNATTRIBUTED"):
            with self.subTest(source=source), self.assertRaisesRegex(qual.QualificationError, "injected address event"):
                self.verify_stale(probe.STALE_DIAGNOSTIC, source)
        for code in ("CAPTURE_IFINDEX_CHANGED", "CAPTURE_ENGINE_CHANGED", "DIAGNOSTIC_MISSING"):
            with self.subTest(code=code), self.assertRaisesRegex(qual.QualificationError, "different diagnostic reason"):
                self.verify_stale(code)

    def test_refuses_when_legacy_bridge_fence_already_advanced(self):
        replaced = {**KNOWN, "configuration": {**KNOWN["configuration"], "epoch": "13"}}
        with patch.object(qual, "settled_bridge", return_value=replaced):
            with self.assertRaisesRegex(qual.QualificationError, "Bridge source advanced"):
                probe.observe_stale_capture(None, None, SOURCE, TARGETS, INSTANCES, "RTNL_IPV4_ADDRESS", {})

    def test_requires_exact_single_idempotent_source_sync(self):
        updated = {**SOURCE, "root_next_cfg": "6", "configuration_epoch": "13"}
        probe.require_exact_sync(SOURCE, updated)
        for key, value in (("root_next_cfg", "7"), ("runtime_input_digest", "different"),
                           ("configuration_epoch", SOURCE["configuration_epoch"]), ("authority_epoch", "999")):
            with self.subTest(key=key), self.assertRaises(qual.QualificationError):
                probe.require_exact_sync(SOURCE, {**updated, key: value})

    def test_old_reply_must_reject_with_the_expected_reason(self):
        old = json.dumps({"schema_version": qual.SCHEMA, "nonce": "a" * 64, **REPLY[probe.SIBLING]})
        probe.require_rejected(lambda: qual.load_port_reply(old, "b" * 64), "wrong reply capability or nonce")
        with self.assertRaisesRegex(qual.QualificationError, "stale evidence was accepted"):
            probe.require_rejected(lambda: None, qual.SOURCE_FENCE_MISMATCH)


if __name__ == "__main__":
    unittest.main()
