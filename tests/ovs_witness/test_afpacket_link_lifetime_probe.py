from contextlib import nullcontext
import ctypes
import json
import unittest
from unittest.mock import Mock, patch

import afpacket_link_lifetime_probe as probe


linux_family = 17


def sockaddr(index, protocol=0, address_length=None):
    address_length = (6 if index > 0 else 0) if address_length is None else address_length
    buffer = (ctypes.c_ubyte * 128)()
    address = probe.SockaddrLL.from_buffer(buffer)
    address.family = linux_family
    address.protocol = protocol
    address.ifindex = index
    address.halen = address_length
    return buffer, probe.SockaddrLL.address.offset + address_length


class BindingLifetime(unittest.TestCase):
    def test_reads_numeric_kernel_index_and_detachment(self):
        self.assertEqual(ctypes.sizeof(probe.SockaddrLL), 20)
        for index in (2, probe.DETACHED):
            address, length = sockaddr(index)
            with self.subTest(index=index):
                self.assertEqual(probe.binding_index(address, length, linux_family), index)

    def test_refuses_nonzero_protocol_and_unbound_or_truncated_codes(self):
        for index, protocol, trim in ((2, 1, 0), (0, 0, 0), (2, 0, 1)):
            buffer, length = sockaddr(index, protocol)
            with self.subTest(index=index, protocol=protocol, trim=trim), self.assertRaises(probe.ProbeError):
                probe.binding_index(buffer, length - trim, linux_family)

    def test_requires_down_synthetic_veth_with_positive_numeric_index(self):
        valid = {"ifname": probe.SUBJECT, "flags": [], "ifindex": 2, "linkinfo": {"info_kind": "veth"}}
        self.assertEqual(probe.link_index(json.dumps([valid])), 2)
        for key, bad in (("flags", ["UP"]), ("ifindex", True), ("ifname", "another-port"),
                         ("linkinfo", {"info_kind": "dummy"})):
            with self.subTest(key=key), self.assertRaises(probe.ProbeError):
                probe.link_index(json.dumps([{**valid, key: bad}]))

    def test_old_handle_must_stay_detached_after_same_ifindex_is_reused(self):
        handles = Mock()
        handles.attach.side_effect = lambda _: nullcontext(object())
        handles.index.side_effect = [2, 2, 2, probe.DETACHED, 2]
        report = {"cases": []}
        with (patch.object(probe, "isolated_namespace") as isolate,
              patch.object(probe, "destination_namespace", return_value=nullcontext(777)),
              patch.object(probe, "PacketBinding", return_value=handles),
              patch.object(probe, "add_veth", side_effect=[2, 2]) as add,
              patch.object(probe, "ip") as commands,
              patch.object(probe, "address_present", side_effect=[True, False]),
              patch.object(probe, "require_absent")):
            with self.assertRaisesRegex(probe.ProbeError, "OLD_BINDING_REATTACHED_ON_IFINDEX_REUSE"):
                probe.run_probe(report)
        isolate.assert_called_once_with()
        add.assert_called_with(2)
        self.assertEqual(report["phase"], "exact_ifindex_reuse")
        self.assertEqual(len(report["cases"]), 2)
        self.assertEqual(commands.call_count, 3)
        self.assertEqual(handles.attach.call_count, 1)

    def test_namespace_move_uses_only_the_held_destination_descriptor(self):
        link = {"ifname": probe.SUBJECT, "flags": [], "ifindex": 2, "linkinfo": {"info_kind": "veth"}}
        with (patch.object(probe, "run", side_effect=[b"", json.dumps([link]).encode()]) as commands,
              patch.object(probe, "require_absent") as absent):
            probe.move_private_veth(42)
        first, inspect = commands.call_args_list
        self.assertEqual(first.args[-1], "/proc/self/fd/42")
        self.assertEqual(inspect.args[1], "--net=/proc/self/fd/42")
        self.assertEqual(first.kwargs, {"pass_fds": (42,)})
        self.assertEqual(inspect.kwargs, {"pass_fds": (42,)})
        absent.assert_called_once_with()


if __name__ == "__main__":
    unittest.main()
