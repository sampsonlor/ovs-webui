import errno
import unittest
from unittest.mock import Mock, patch

import ovs_vport_lifetime_probe as probe


VPORT = probe.Vport(5, probe.PORT_NUMBER, b"owl-a\0", 2)
FAMILY = 36
DATAPATH_FAMILY = 35


def envelope(command, *, seq=1, portid=50, ifindex=True, extra=b""):
    body = (probe.GENL_HEADER.pack(command, 1, 0) + probe.SIGNED.pack(VPORT.datapath)
            + probe.number(1, VPORT.port) + probe.number(2, 1) + probe.attr(3, VPORT.name)
            + (probe.number(8, VPORT.ifindex) if ifindex else b"") + extra)
    return probe.Message(FAMILY, seq, portid, body)


def datapath_delete(*, seq=1, name=probe.DP_NAME):
    body = (probe.GENL_HEADER.pack(probe.OVS_DEL, 2, 0) + probe.SIGNED.pack(VPORT.datapath)
            + probe.attr(1, name + b"\0"))
    return probe.Message(DATAPATH_FAMILY, seq, 50, body)


class VportLifetimeProbe(unittest.TestCase):
    def setUp(self):
        self.device = Mock()
        self.device.fileno.return_value = 3
        self.handles = Mock()
        self.handles.index.return_value = 2
        self.scope = probe.VportScope(Mock(), FAMILY, VPORT.datapath)
        self.proof = probe.Attachment(VPORT, 0, self.device)
        self.scope.active = self.proof

    def test_kernel_echo_requires_exact_local_system_vport_with_ifindex(self):
        self.assertEqual(probe.decode_vport(envelope(probe.OVS_NEW), probe.OVS_NEW), VPORT)
        for raw in (envelope(probe.OVS_NEW, ifindex=False),
                    envelope(probe.OVS_NEW, extra=probe.number(8, 2)),
                    envelope(probe.OVS_NEW, extra=probe.number(9, 1))):
            with self.assertRaises(probe.link.ProbeError):
                probe.decode_vport(raw, probe.OVS_NEW)

    def test_parser_refuses_truncated_attributes_and_multipart_messages(self):
        with self.assertRaisesRegex(probe.link.ProbeError, "INVALID_NETLINK_ATTRIBUTE_LENGTH"):
            probe.attributes(probe.ATTR_HEADER.pack(8, 1))
        with self.assertRaisesRegex(probe.link.ProbeError, "OVERRUN_OR_MULTIPART"):
            list(probe.messages(probe.NL_HEADER.pack(16, FAMILY, 2, 1, 0)))

    def test_same_device_same_kernel_numbers_cannot_replace_old_attachment_witness(self):
        with patch.object(probe, "receive", return_value=[envelope(probe.OVS_DEL), envelope(probe.OVS_NEW, seq=2)]):
            self.scope.next_event(probe.OVS_DEL, VPORT, (50, 1))
            self.scope.next_event(probe.OVS_NEW, VPORT, (50, 2))
        with patch.object(probe, "receive", side_effect=BlockingIOError):
            with self.assertRaisesRegex(probe.link.ProbeError, "STALE_OVS_VPORT_LIFETIME"):
                self.scope.assert_current(self.proof, self.handles, self.device, VPORT)
        self.assertEqual(self.scope.revision, 2)

    def test_new_packet_descriptor_is_not_the_held_device_even_if_ifindex_matches(self):
        different = Mock()
        different.fileno.return_value = self.device.fileno()
        with patch.object(probe, "receive", side_effect=BlockingIOError):
            with self.assertRaisesRegex(probe.link.ProbeError, "DEVICE_HANDLE_REPLACED_OR_CLOSED"):
                self.scope.assert_current(self.proof, self.handles, different, VPORT)
        self.handles.index.assert_not_called()

    def test_lost_notifications_retire_active_proof(self):
        with patch.object(probe, "receive", side_effect=OSError(errno.ENOBUFS, "fixture loss")):
            with self.assertRaises(OSError):
                self.scope.assert_current(self.proof, self.handles, self.device, VPORT)
        self.assertIsNone(self.scope.active)
        self.assertEqual(self.scope.revision, 0)
        with self.assertRaisesRegex(probe.link.ProbeError, "VPORT_NOTIFICATION_STREAM_UNPROVEN"):
            self.scope.quiet()

    def test_foreign_create_origin_cannot_establish_attachment(self):
        with patch.object(probe, "receive", return_value=[envelope(probe.OVS_NEW, portid=99)]):
            with self.assertRaisesRegex(probe.link.ProbeError, "VPORT_NOTIFICATION_ORIGIN_MISMATCH"):
                self.scope.next_event(probe.OVS_NEW, VPORT, (50, 1))
        self.assertIsNone(self.scope.active)

    def test_out_of_order_events_cannot_establish_a_daemon_attachment(self):
        self.scope.active = None
        get = Mock(return_value=VPORT)
        with patch.object(probe, "receive", return_value=[envelope(probe.OVS_DEL), envelope(probe.OVS_NEW, seq=2)]):
            with self.assertRaisesRegex(probe.link.ProbeError, "UNEXPECTED_GENERIC_NETLINK_COMMAND"):
                self.scope.confirm_new(self.handles, self.device, VPORT, get)
        get.assert_not_called()
        self.assertTrue(self.scope.broken)
        self.assertIsNone(self.scope.active)

    def test_datapath_delete_retires_proof_without_a_vport_event(self):
        deleted = datapath_delete()
        with patch.object(probe, "receive", return_value=[deleted]):
            self.scope.datapath_destroyed(DATAPATH_FAMILY, probe.DP_NAME, (50, 1))
        with self.assertRaisesRegex(probe.link.ProbeError, "VPORT_NOTIFICATION_STREAM_UNPROVEN"):
            self.scope.assert_current(self.proof, self.handles, self.device, VPORT)
        self.assertIsNone(self.scope.active)

    def test_unproven_datapath_delete_also_retires_the_proof(self):
        for events in ([datapath_delete(seq=2)], [datapath_delete(name=b"foreign")], []):
            self.scope.active, self.scope.broken = self.proof, False
            with patch.object(probe, "receive", return_value=events):
                with self.assertRaises(probe.link.ProbeError):
                    self.scope.datapath_destroyed(DATAPATH_FAMILY, probe.DP_NAME, (50, 1))
            self.assertIsNone(self.scope.active)
            self.assertTrue(self.scope.broken)

    def test_successful_transaction_requires_kernel_echo_and_ack(self):
        endpoint = Mock()
        endpoint.getsockname.return_value = (50, 0)
        owner = probe.Requests(endpoint)
        real = envelope(probe.OVS_NEW)
        ack = probe.Message(probe.NLMSG_ERROR, 1, 50, probe.SIGNED.pack(0))
        with patch.object(probe, "receive", side_effect=[[ack], [real]]) as read:
            self.assertIs(owner.transaction(FAMILY, 1, probe.OVS_NEW, b"", mutate=True), real)
        self.assertEqual(read.call_count, 2)
        request = endpoint.sendto.call_args.args[0]
        self.assertEqual(probe.NL_HEADER.unpack_from(request)[2], probe.NLM_REQUEST | probe.NLM_ACK | probe.NLM_ECHO)


if __name__ == "__main__":
    unittest.main()
