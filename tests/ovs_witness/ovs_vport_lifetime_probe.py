#!/usr/bin/env python3
"""Prove separate Linux device and OVS vport lifetimes in a disposable namespace."""

import argparse
from contextlib import ExitStack
from dataclasses import dataclass
import errno
import json
import os
from pathlib import Path
import platform
import socket
import struct
import subprocess
import sys
import time

sys.path.insert(0, str(Path(__file__).resolve().parent))
import afpacket_link_lifetime_probe as link


# The target is a new datapath and one down veth in this process's private netns.
DP_NAME = b"owldp"
PORT_NUMBER = 17
NETLINK_GENERIC, SOL_NETLINK, ADD_MEMBERSHIP = 16, 270, 1
CTRL_FAMILY, CTRL_GET, CTRL_NEW = 16, 3, 1
OVS_NEW, OVS_DEL, OVS_GET = 1, 2, 3
NLM_REQUEST, NLM_ACK, NLM_ECHO = 1, 4, 8
NLMSG_ERROR, NLMSG_OVERRUN = 2, 4
NL_HEADER = struct.Struct("=IHHII")
ATTR_HEADER = struct.Struct("=HH")
GENL_HEADER = struct.Struct("=BBH")
WORD = struct.Struct("=I")
SIGNED = struct.Struct("=i")
FRAME_LIMIT = 16 * 1024


@dataclass(frozen=True)
class Message:
    family: int
    seq: int
    portid: int
    body: bytes


@dataclass(frozen=True)
class Vport:
    datapath: int
    port: int
    name: bytes
    ifindex: int


@dataclass(frozen=True)
class Attachment:
    vport: Vport
    revision: int
    device: socket.socket


def pad(length):
    return (-length) % 4


def attr(key, payload):
    length = ATTR_HEADER.size + len(payload)
    return ATTR_HEADER.pack(length, key) + payload + bytes(pad(length))


def number(key, value):
    return attr(key, WORD.pack(value))


def attributes(raw):
    result = {}
    while raw:
        link.require(len(raw) >= ATTR_HEADER.size, "TRUNCATED_NETLINK_ATTRIBUTE")
        length, key = ATTR_HEADER.unpack_from(raw)
        link.require(ATTR_HEADER.size <= length <= len(raw) and length + pad(length) <= len(raw),
                     "INVALID_NETLINK_ATTRIBUTE_LENGTH")
        result.setdefault(key & 0x3fff, []).append(raw[ATTR_HEADER.size:length])
        raw = raw[length + pad(length):]
    return result


def one(fields, key):
    values = fields.get(key, ())
    link.require(len(values) == 1, "MISSING_OR_AMBIGUOUS_NETLINK_ATTRIBUTE")
    return values[0]


def unpack_word(raw, layout=WORD):
    link.require(len(raw) == layout.size, "INVALID_NETLINK_NUMBER")
    return layout.unpack(raw)[0]


def genl(message, version, command):
    link.require(len(message.body) >= GENL_HEADER.size, "TRUNCATED_GENERIC_NETLINK_HEADER")
    actual, actual_version, reserved = GENL_HEADER.unpack_from(message.body)
    link.require(actual == command and actual_version == version and reserved == 0,
                 "UNEXPECTED_GENERIC_NETLINK_COMMAND")
    return message.body[GENL_HEADER.size:]


def messages(raw):
    count = 0
    while raw:
        link.require(len(raw) >= NL_HEADER.size, "TRUNCATED_NETLINK_HEADER")
        size, family, flags, seq, portid = NL_HEADER.unpack_from(raw)
        link.require(NL_HEADER.size <= size <= len(raw) and size + pad(size) <= len(raw),
                     "INVALID_NETLINK_MESSAGE_LENGTH")
        link.require(family != NLMSG_OVERRUN and not flags & 2, "OVERRUN_OR_MULTIPART_NETLINK_REPLY")
        yield Message(family, seq, portid, raw[NL_HEADER.size:size])
        raw = raw[size + pad(size):]
        count += 1
        link.require(count <= 8, "NETLINK_DATAGRAM_MESSAGE_LIMIT")


def open_socket(stack):
    endpoint = stack.enter_context(socket.socket(socket.AF_NETLINK, socket.SOCK_RAW | socket.SOCK_CLOEXEC, NETLINK_GENERIC))
    endpoint.bind((0, 0))
    return endpoint


def receive(endpoint, timeout):
    endpoint.settimeout(timeout)
    raw, _, flags, sender = endpoint.recvmsg(FRAME_LIMIT)
    link.require(raw and sender[0] == 0 and not flags & (socket.MSG_TRUNC | socket.MSG_CTRUNC),
                 "TRUNCATED_OR_NONKERNEL_NETLINK_DATAGRAM")
    return list(messages(raw))


class Requests:
    def __init__(self, endpoint):
        self.socket = endpoint
        self.portid = endpoint.getsockname()[0]
        self.seq = 0

    def transaction(self, family, version, command, payload, *, mutate=False):
        self.seq += 1
        flags = NLM_REQUEST | NLM_ACK | (NLM_ECHO if mutate else 0)
        body = GENL_HEADER.pack(command, version, 0) + payload
        request = NL_HEADER.pack(NL_HEADER.size + len(body), family, flags, self.seq, self.portid) + body
        self.socket.sendto(request, (0, 0))  # Generic Netlink only. No frames.
        acknowledged, reply = False, None
        deadline = time.monotonic() + 5
        while not (acknowledged and reply is not None):
            remaining = deadline - time.monotonic()
            link.require(remaining > 0, "NETLINK_TRANSACTION_DEADLINE")
            for message in receive(self.socket, remaining):
                link.require(message.seq == self.seq, "NETLINK_SEQUENCE_MISMATCH")
                if message.family == NLMSG_ERROR:
                    link.require(len(message.body) >= SIGNED.size and not acknowledged, "AMBIGUOUS_NETLINK_ACK")
                    error = SIGNED.unpack_from(message.body)[0]
                    if error < 0:
                        raise OSError(-error, "kernel rejected Generic Netlink transaction")
                    link.require(error == 0, "INVALID_NETLINK_ACK")
                    acknowledged = True
                else:
                    link.require(message.family == family and reply is None, "AMBIGUOUS_NETLINK_REPLY")
                    reply = message
        return reply


def family(requests, name, *, multicast=False):
    response = requests.transaction(CTRL_FAMILY, 2, CTRL_GET, attr(2, name + b"\0"))
    fields = attributes(genl(response, 2, CTRL_NEW))
    link.require(one(fields, 2) == name + b"\0", "GENERIC_NETLINK_FAMILY_NAME_MISMATCH")
    raw_id = one(fields, 1)
    link.require(len(raw_id) == 2, "INVALID_GENERIC_NETLINK_FAMILY_ID")
    family_id = struct.unpack("=H", raw_id)[0]
    group = None
    if multicast:
        group_choices = []
        for group_fields in attributes(one(fields, 7)).values():
            link.require(len(group_fields) == 1, "AMBIGUOUS_MULTICAST_GROUP")
            parsed = attributes(group_fields[0])
            if one(parsed, 1) == name + b"\0":
                group_choices.append(unpack_word(one(parsed, 2)))
        link.require(len(group_choices) == 1 and group_choices[0] > 0, "MISSING_OVS_VPORT_MULTICAST_GROUP")
        group = group_choices[0]
    return family_id, group


def decode_vport(message, command):
    raw = genl(message, 1, command)
    link.require(len(raw) >= SIGNED.size, "TRUNCATED_OVS_VPORT_HEADER")
    datapath = SIGNED.unpack_from(raw)[0]
    fields = attributes(raw[SIGNED.size:])
    link.require(unpack_word(one(fields, 2)) == 1 and 9 not in fields, "NONLOCAL_OR_NONSYSTEM_VPORT")
    name = one(fields, 3)
    ifindex = unpack_word(one(fields, 8))
    link.require(name == link.SUBJECT.encode() + b"\0" and datapath > 0 and ifindex > 0,
                 "INVALID_FIXTURE_VPORT_IDENTITY")
    return Vport(datapath, unpack_word(one(fields, 1)), name, ifindex)


def decode_datapath(message, command, name):
    raw = genl(message, 2, command)
    link.require(len(raw) >= SIGNED.size, "TRUNCATED_OVS_DATAPATH_HEADER")
    datapath = SIGNED.unpack_from(raw)[0]
    fields = attributes(raw[SIGNED.size:])
    link.require(datapath > 0 and one(fields, 1) == name + b"\0", "DATAPATH_NOT_PRIVATE")
    return datapath


class VportScope:
    """Local generation for a private, continuously observed vport attachment."""

    def __init__(self, monitor, family_id, datapath):
        self.socket = monitor
        self.family_id = family_id
        self.datapath = datapath
        self.revision = 0
        self.pending = []
        self.active = None
        self.broken = False

    def next_event(self, command, expected, origin=None):
        # All observed or ambiguous changes revoke any old attachment first.
        self.active = None
        link.require(not self.broken, "VPORT_NOTIFICATION_STREAM_UNPROVEN")
        try:
            if not self.pending:
                self.pending.extend(receive(self.socket, 5))
            link.require(self.pending, "MISSING_VPORT_NOTIFICATION")
            message = self.pending.pop(0)
            link.require(message.family == self.family_id and decode_vport(message, command) == expected,
                         "UNEXPECTED_VPORT_NOTIFICATION")
            if origin is not None:
                link.require((message.portid, message.seq) == origin, "VPORT_NOTIFICATION_ORIGIN_MISMATCH")
        except (OSError, link.ProbeError):
            self.broken = True
            raise
        self.revision += 1

    def quiet(self):
        link.require(not self.broken, "VPORT_NOTIFICATION_STREAM_UNPROVEN")
        if self.pending:
            self.active = None
            self.broken = True
            raise link.ProbeError("UNACCOUNTED_VPORT_NOTIFICATION")
        try:
            receive(self.socket, 0)
        except BlockingIOError:
            return
        except (OSError, link.ProbeError):
            self.active = None
            self.broken = True
            raise
        self.active = None
        self.broken = True
        raise link.ProbeError("UNACCOUNTED_VPORT_NOTIFICATION")

    def request(self, requests, command):
        arguments = number(1, PORT_NUMBER)
        if command == OVS_NEW:
            arguments += number(2, 1) + attr(3, link.SUBJECT.encode() + b"\0") + number(5, 0)
        response = requests.transaction(self.family_id, 1, command, SIGNED.pack(self.datapath) + arguments,
                                        mutate=command != OVS_GET)
        return decode_vport(response, command)

    def confirm_new(self, handles, held, expected, read, origin=None):
        link.require(self.active is None, "DEVICE_OR_ATTACHMENT_ALREADY_UNPROVEN")
        self.next_event(OVS_NEW, expected, origin)
        try:
            link.require(read() == expected and handles.index(held) == expected.ifindex,
                         "VPORT_OR_DEVICE_CHANGED_DURING_ATTACHMENT")
            self.quiet()
        except (OSError, link.ProbeError):
            self.broken = True
            raise
        self.active = Attachment(expected, self.revision, held)
        return self.active

    def create(self, requests, handles, held, expected):
        link.require(handles.index(held) == expected.ifindex and self.active is None,
                     "DEVICE_OR_ATTACHMENT_ALREADY_UNPROVEN")
        self.quiet()
        link.require(self.request(requests, OVS_NEW) == expected, "NEW_VPORT_ECHO_MISMATCH")
        return self.confirm_new(handles, held, expected, lambda: self.request(requests, OVS_GET),
                                (requests.portid, requests.seq))

    def datapath_destroyed(self, family_id, name, origin):
        self.active = None
        self.broken = True
        events = self.pending or receive(self.socket, 5)
        link.require(len(events) == 1, "AMBIGUOUS_DATAPATH_DELETE_NOTIFICATION")
        message = events[0]
        link.require(message.family == family_id and (message.portid, message.seq) == origin
                     and decode_datapath(message, OVS_DEL, name) == self.datapath,
                     "UNEXPECTED_DATAPATH_DELETE_NOTIFICATION")

    def assert_current(self, proof, handles, held, current_vport):
        self.quiet()
        link.require(held is proof.device and held.fileno() >= 0, "DEVICE_HANDLE_REPLACED_OR_CLOSED")
        link.require(handles.index(proof.device) == proof.vport.ifindex, "STALE_LINUX_DEVICE_LIFETIME")
        link.require(self.active is proof and proof.revision == self.revision and current_vport == proof.vport,
                     "STALE_OVS_VPORT_LIFETIME")


def require_rejected(check, reason):
    try:
        check()
    except link.ProbeError as error:
        if str(error) != reason:
            raise
    else:
        raise link.ProbeError("FORMER_ATTACHMENT_PROOF_WAS_ACCEPTED")


def create_fixture_datapath(owner, datapath_family):
    new = owner.transaction(datapath_family, 2, OVS_NEW,
                            SIGNED.pack(0) + attr(1, DP_NAME + b"\0") + number(2, 0) + number(5, 0),
                            mutate=True)
    return decode_datapath(new, OVS_NEW, DP_NAME)


def run_probe(report):
    report["phase"] = "private-namespace"
    link.isolated_namespace()
    # Keep module management outside the probe on the disposable host.
    link.require(Path("/sys/module/openvswitch").is_dir(), "PRELOADED_KERNEL_OVS_REQUIRED")
    with ExitStack() as stack:
        owner = Requests(open_socket(stack))
        other = Requests(open_socket(stack))
        datapath_family, datapath_group = family(owner, b"ovs_datapath", multicast=True)
        vport_family, group = family(owner, b"ovs_vport", multicast=True)
        report["phase"] = "private-datapath"
        datapath = create_fixture_datapath(owner, datapath_family)
        monitor = open_socket(stack)
        monitor.setsockopt(SOL_NETLINK, ADD_MEMBERSHIP, WORD.pack(group))
        monitor.setsockopt(SOL_NETLINK, ADD_MEMBERSHIP, WORD.pack(datapath_group))
        scope = VportScope(monitor, vport_family, datapath)
        handles = link.PacketBinding()
        index = link.add_veth()
        wanted = Vport(datapath, PORT_NUMBER, link.SUBJECT.encode() + b"\0", index)

        report["phase"] = "fresh-attach-with-held-device"
        with handles.attach(index) as held:
            first = scope.create(owner, handles, held, wanted)
            scope.assert_current(first, handles, held, scope.request(owner, OVS_GET))
            report["cases"].append("fresh_vport_echo_and_observation_matched_held_linux_device")

            report["phase"] = "same-device-vport-aba"
            link.require(scope.request(other, OVS_DEL) == wanted, "EXTERNAL_VPORT_DELETE_MISMATCH")
            deleted = (other.portid, other.seq)
            link.require(scope.request(other, OVS_NEW) == wanted, "EXTERNAL_VPORT_RECREATE_MISMATCH")
            recreated = (other.portid, other.seq)
            equivalent = scope.request(owner, OVS_GET)
            link.require(equivalent == wanted and handles.index(held) == index, "EXPECTED_VPORT_ABA_ON_LIVE_DEVICE")
            scope.next_event(OVS_DEL, wanted, deleted)
            scope.next_event(OVS_NEW, wanted, recreated)
            require_rejected(lambda: scope.assert_current(first, handles, held, equivalent),
                             "STALE_OVS_VPORT_LIFETIME")
            scope.quiet()
            report["cases"].append("same_device_and_ovs_numbers_did_not_preserve_old_vport_proof")

            report["phase"] = "explicit-new-owned-attachment"
            link.require(scope.request(other, OVS_DEL) == wanted, "EXTERNAL_VPORT_DELETE_MISMATCH")
            scope.next_event(OVS_DEL, wanted, (other.portid, other.seq))
            next_proof = scope.create(owner, handles, held, wanted)
            scope.assert_current(next_proof, handles, held, scope.request(owner, OVS_GET))
            require_rejected(lambda: scope.assert_current(first, handles, held, wanted),
                             "STALE_OVS_VPORT_LIFETIME")
            report["cases"].append("only_fresh_owned_create_established_a_new_vport_proof")

            report["phase"] = "same-ifindex-linux-device-aba"
            link.ip("link", "delete", "dev", link.SUBJECT)
            link.require_absent()
            scope.next_event(OVS_DEL, wanted)
            link.require(handles.index(held) == link.DETACHED, "OLD_DEVICE_HANDLE_SURVIVED_DELETE")
            link.require(link.add_veth(index) == index, "LINUX_IFINDEX_REUSE_NOT_ESTABLISHED")
            require_rejected(lambda: scope.assert_current(next_proof, handles, held, wanted),
                             "STALE_LINUX_DEVICE_LIFETIME")
            with handles.attach(index) as new_handle:
                current = scope.create(owner, handles, new_handle, wanted)
                scope.assert_current(current, handles, new_handle, scope.request(owner, OVS_GET))
                require_rejected(lambda: scope.assert_current(next_proof, handles, new_handle, wanted),
                                 "DEVICE_HANDLE_REPLACED_OR_CLOSED")
                link.require(handles.index(held) == link.DETACHED, "OLD_DEVICE_HANDLE_REATTACHED")
                scope.quiet()
                report["cases"].append("same_netdev_ifindex_and_vport_numbers_required_both_fresh_proofs")

                report["phase"] = "datapath-teardown"
                deleted = other.transaction(datapath_family, 2, OVS_DEL, SIGNED.pack(datapath), mutate=True)
                link.require(decode_datapath(deleted, OVS_DEL, DP_NAME) == datapath, "DATAPATH_DELETE_ECHO_MISMATCH")
                scope.datapath_destroyed(datapath_family, DP_NAME, (other.portid, other.seq))
                link.require(handles.index(new_handle) == index, "DATAPATH_TEARDOWN_CHANGED_DEVICE")
                require_rejected(lambda: scope.assert_current(current, handles, new_handle, wanted),
                                 "VPORT_NOTIFICATION_STREAM_UNPROVEN")
                report["cases"].append("datapath_delete_retired_held_live_device_and_vport_proof")
    report["phase"] = "completed"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--disposable-vm", action="store_true", required=True)
    parser.add_argument("--report", type=Path, required=True)
    args = parser.parse_args()
    if (sys.platform != "linux" or platform.machine() not in {"x86_64", "aarch64"}
            or not hasattr(os, "unshare") or os.geteuid() != 0):
        parser.exit(1, "Requires native Linux amd64/arm64, Python 3.12+ and root in a disposable VM.\n")
    if args.report.exists():
        parser.exit(1, "A fresh report path is required.\n")
    report = {"architecture": platform.machine(), "kernel_release": platform.release(),
              "result": "failed", "cases": [], "manager_write_admission": False}
    try:
        run_probe(report)
        report["result"] = "both_lifetimes_observed_in_private_fixture"
    except link.ProbeError as error:
        report["failure"] = str(error)
    except OSError as error:
        report["failure"] = errno.errorcode.get(error.errno, "OS_ERROR")
    except (subprocess.SubprocessError, ValueError, struct.error) as error:
        report["failure"] = type(error).__name__
    with args.report.open("x", encoding="utf-8") as output:
        json.dump(report, output, indent=2)
        output.write("\n")
    print(json.dumps(report))
    return 1 if report["result"] == "failed" else 0


if __name__ == "__main__":
    sys.exit(main())
