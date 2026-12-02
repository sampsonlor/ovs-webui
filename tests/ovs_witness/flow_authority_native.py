#!/usr/bin/env python3
"""Observe native connection-context transitions in the hosted private fixture."""

import argparse
from contextlib import contextmanager, ExitStack
import json
from pathlib import Path
import secrets
import socket
import struct
import subprocess
import tempfile

from flow_slot_native import BRIDGE, COOKIE, DPID, Fixture, RULE, TOOLS
from flow_slot_native import eventually, re_ascii_integer, require_fixture, sha

CONTEXT = "ovs-webui/flow-context-v1"
EXACT_IDENTITIES = ("bridge_uuid", "daemon_instance_id", "bridge_runtime_id",
                    "ovsdb_root_uuid", "datapath_id")
HEADER = struct.Struct("!BBHI")


def recv_exact(peer, count):
    data = bytearray()
    while len(data) < count:
        chunk = peer.recv(count - len(data))
        if not chunk:
            raise AssertionError("Private OpenFlow stream closed")
        data.extend(chunk)
    return bytes(data)


def read_openflow_envelope(peer):
    version, message, length, transaction = HEADER.unpack(recv_exact(peer, HEADER.size))
    assert version == 4 and HEADER.size <= length <= 4096
    return message, transaction, recv_exact(peer, length - HEADER.size)


@contextmanager
def management_read_peer(f):
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as peer:
        peer.settimeout(5)
        peer.connect(str(f.management))
        f.check_peer(peer, f.switch, f.switch_start, "ovs-vswitchd")
        peer.sendall(HEADER.pack(4, 0, HEADER.size, 1))
        message, _, _ = read_openflow_envelope(peer)
        assert message == 0, "Expected OpenFlow HELLO on the bound management socket"
        marker = b"ovs-webui-private-observation"
        peer.sendall(HEADER.pack(4, 2, HEADER.size + len(marker), 2) + marker)
        assert read_openflow_envelope(peer) == (3, 2, marker), "Expected exact ECHO reply"
        f.check_peer(peer, f.switch, f.switch_start, "ovs-vswitchd")
        yield


@contextmanager
def configured_controller(f):
    # The listener is in the already verified private namespace. The native
    # daemon must connect to it after acknowledging the exact DB configuration.
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
        listener.settimeout(5)
        listener.bind(("127.0.0.1", 0))
        listener.listen(1)
        target = "tcp:127.0.0.1:" + str(listener.getsockname()[1])
        f.vsctl("set-controller", BRIDGE, target)
        try:
            assert f.vsctl("--no-wait", "get-controller", BRIDGE) == target
            connection, address = listener.accept()
            with connection:
                assert address[0] == "127.0.0.1"
                assert connection.getsockname() == listener.getsockname()
                yield
        finally:
            f.vsctl("del-controller", BRIDGE)
            assert f.vsctl("--no-wait", "get-controller", BRIDGE) == ""


def context_sample(f, identities):
    nonce = secrets.token_hex(32)
    frame = f.control(CONTEXT, [*identities, nonce])
    if frame.get("error") is not None:
        assert frame["error"] == "FLOW_SOURCE_UNAVAILABLE\n" and frame.get("result") is None
        return None
    observed = json.loads(frame["result"])
    assert observed["schema_version"] == "ovs-webui.flow-context.v1"
    assert observed["nonce"] == nonce
    assert [observed[name] for name in EXACT_IDENTITIES] == identities
    ctx = observed["connection_context"]
    assert set(ctx) == {"epoch", "connections_present", "services",
                        "controller_rows_present", "ownership"}
    assert ctx["ownership"] == "unknown"
    assert re_ascii_integer(ctx["epoch"]) and 1 <= int(ctx["epoch"]) < 2**64 - 1
    assert re_ascii_integer(ctx["services"])
    assert type(ctx["connections_present"]) is bool and type(ctx["controller_rows_present"]) is bool
    return observed


def sample_when(f, identities, **expected):
    def matches():
        sample = context_sample(f, identities)
        if sample and all(sample["connection_context"][key] == value for key, value in expected.items()):
            return sample
        return None
    return eventually(matches)


def connection_epoch(sample):
    return int(sample["connection_context"]["epoch"])


def exact_test(f, cases):
    f.restart_switch(f.bridge_uuid)
    assert CONTEXT not in f.control("list-commands", [])["result"]
    cases.append("context_is_opt_in_even_on_slot_qualified_build")

    f.env["OVS_WEBUI_FLOW_CONTEXT_WITNESS"] = "1"
    f.restart_switch(f.bridge_uuid)
    assert CONTEXT in f.control("list-commands", [])["result"]
    identity = f.witness_identity()
    f.seed("198.51.100.42", COOKIE, "drop")
    flows_before = f.flows()
    idle = dict(connections_present=False, controller_rows_present=False, services="1")
    before = sample_when(f, identity, **idle)
    assert before["rule"] == RULE
    cases.append("implicit_management_service_with_unknown_ownership")

    with management_read_peer(f):
        active = sample_when(f, identity, **dict(idle, connections_present=True))
        assert connection_epoch(active) > connection_epoch(before)
        assert active["rule"] == before["rule"]
    after = sample_when(f, identity, **idle)
    assert connection_epoch(after) > connection_epoch(active)
    assert after["rule"] == before["rule"]
    cases.append("held_local_management_connection_advances_epoch_on_open_and_close")

    # The native peer explicitly received an Echo reply, proving admission.
    # No unixctl sample is taken while it is alive.
    with management_read_peer(f):
        pass
    transient = sample_when(f, identity, **idle)
    assert connection_epoch(transient) >= connection_epoch(after) + 2
    assert transient["rule"] == before["rule"] and f.flows() == flows_before
    cases.append("local_connection_aba_advances_epoch_with_unchanged_rule_and_idle_snapshot")

    # Start with an empty slot. Controller policy changes can natively flush
    # flow entries on a primary-service transition, independently of this read.
    f.restart_switch(f.bridge_uuid)
    identity = f.witness_identity()
    settled = sample_when(f, identity, **idle)
    assert settled["state"] == "empty"
    with configured_controller(f):
        # The shared native witness withholds the entire Bridge scope while
        # an explicit controller is configured, even if that service is live.
        assert context_sample(f, identity) is None
        cases.append("native_controller_connected_context_unavailable")
    removed = sample_when(f, identity, **idle)
    assert removed["state"] == "empty"
    assert connection_epoch(removed) > connection_epoch(settled)
    cases.append("controller_removed_same_idle_image_new_connection_epoch")

    f.restart_switch(f.bridge_uuid)
    assert context_sample(f, identity) is None, "Old daemon/runtime identities were accepted"
    replacement = f.witness_identity()
    assert replacement[0] == identity[0] and replacement[3:] == identity[3:] == [f.root_uuid, DPID]
    assert replacement[1] != identity[1] and replacement[2] != identity[2]
    assert sample_when(f, replacement, **idle)["state"] == "empty"
    cases.append("restart_fences_numeric_epoch_with_new_daemon_and_bridge_runtime_ids")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--build", required=True, type=Path)
    parser.add_argument("--source", required=True, type=Path)
    parser.add_argument("--machine", choices=["x86_64", "aarch64"], required=True)
    parser.add_argument("--report", type=Path, required=True)
    args = parser.parse_args()
    require_fixture(args.machine)
    paths = {name: (args.build / path).resolve(strict=True) for name, path in TOOLS.items()}
    schema = (args.source / "vswitchd/vswitch.ovsschema").resolve(strict=True)
    report = {"version": "3.3.9", "platform": args.machine, "mode": "connection-context-read-only",
              "ownership": "unknown", "cases": [],
              "ovs_vswitchd_sha256": sha(paths["ovs-vswitchd"])}
    subprocess.run(["/usr/sbin/ip", "link", "set", "lo", "up"], check=True, timeout=5)
    try:
        with tempfile.TemporaryDirectory(prefix="ofc-", dir="/tmp") as temp, ExitStack() as cleanup:
            f = Fixture(Path(temp), paths, cleanup)
            f.init(schema)
            exact_test(f, report["cases"])
            assert f.launch_evidence() == report["ovs_vswitchd_sha256"]
        report["status"] = "pass"
    except BaseException as failure:
        report["status"] = "fail"
        report["error"] = f"{type(failure).__name__}: {failure}"[:1024]
        raise
    finally:
        args.report.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
