from pathlib import Path
import errno
import tempfile
import unittest
from unittest.mock import Mock

import owned_vport_attach_probe as probe


def entry(module, code):
    return f"2026-12-04T00:00:00Z|00001|{module}|INFO|ovs-webui-owned-vport-diagnostic={code}\n".encode()


class OwnedAttachReceipt(unittest.TestCase):
    def setUp(self):
        self.path = Path(self.enterContext(tempfile.TemporaryDirectory())) / "ovs-vswitchd.log"

    def test_only_exact_new_receipt_in_requested_daemon_log_window_counts(self):
        old = entry("ofproto_dpif", "ADOPTED_NO_OWNED_NEW")
        self.path.write_bytes(old + entry("dpif_netlink", "OWNED_NEW_HELD_LIVE")
                              + b"unrelated diagnostic and raw fixture data\n")
        probe.require_phase(probe.attach_codes(self.path, len(old)), "OWNED_NEW_HELD_LIVE")
        with self.assertRaisesRegex(probe.qual.QualificationError, "ATTACH_OWNERSHIP_NOT_PROVEN"):
            probe.require_phase(probe.attach_codes(self.path, 0), "OWNED_NEW_HELD_LIVE")

    def test_adoption_is_not_fresh_and_needs_its_actual_provider(self):
        self.path.write_bytes(entry("ofproto_dpif", "ADOPTED_NO_OWNED_NEW"))
        codes = probe.attach_codes(self.path, 0)
        probe.require_phase(codes, "ADOPTED_NO_OWNED_NEW")
        with self.assertRaisesRegex(probe.qual.QualificationError, "ATTACH_OWNERSHIP_NOT_PROVEN"):
            probe.require_phase(codes, "OWNED_NEW_HELD_LIVE")
        self.path.write_bytes(entry("dpif_netlink", "ADOPTED_NO_OWNED_NEW"))
        with self.assertRaisesRegex(probe.qual.QualificationError, "ATTACH_DIAGNOSTIC_WRONG_PROVIDER"):
            probe.attach_codes(self.path, 0)

    def test_failed_or_duplicated_receipt_does_not_count(self):
        for raw in (entry("dpif_netlink", "INITIAL_DEVICE_UNPROVEN"),
                    entry("dpif_netlink", "OWNED_NEW_HELD_LIVE") * 2):
            self.path.write_bytes(raw)
            with self.assertRaisesRegex(probe.qual.QualificationError, "ATTACH_OWNERSHIP_NOT_PROVEN"):
                probe.require_phase(probe.attach_codes(self.path, 0), "OWNED_NEW_HELD_LIVE")

    def test_only_an_exact_missing_vport_proves_the_initial_fixture_state(self):
        probe.require_vport_absent(Mock(side_effect=OSError(errno.ENODEV, "no device")))
        with self.assertRaisesRegex(probe.qual.QualificationError, "PRIVATE_VPORT_ABSENCE_UNPROVEN"):
            probe.require_vport_absent(Mock(side_effect=OSError(errno.ENOBUFS, "lost evidence")))
        with self.assertRaisesRegex(probe.qual.QualificationError, "FIXTURE_PORT_ALREADY_ATTACHED"):
            probe.require_vport_absent(Mock(return_value=object()))


if __name__ == "__main__":
    unittest.main()
