#!/usr/bin/env python3
"""Exercise the fixed OpenFlow CAS on the disposable hosted fixture only."""

import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import secrets
import select
import socket
import subprocess
import tempfile

from flow_authority_native import EXACT_IDENTITIES, configured_controller, connection_epoch, context_sample
from flow_authority_native import management_read_peer, sample_when
from flow_slot_native import BRIDGE, COOKIE, RULE, SELECTOR, TOOLS, WRONG_COOKIE, WRONG_UUID, Fixture
from flow_slot_native import require_fixture, sha

COMMAND = "ovs-webui/lab-flow-cas-v1"
RECEIPT = "ovs-webui/lab-flow-cas-receipt-v1"
EPOCHS = ("binding_epoch", "configuration_epoch", "idl_authority_epoch")
IDLE = dict(connections_present=False, controller_rows_present=False, services="1")


def snapshot(f, identity):
    value = sample_when(f, identity, **IDLE)
    assert value["selector"] == SELECTOR
    assert (value["state"], value["rule"]) in (("empty", None), ("present", RULE))
    return value


def params_for(before, expected_present=None):
    if expected_present is None:
        expected_present = before["state"] == "present"
    return [
        *(before[field] for field in EXACT_IDENTITIES),
        secrets.token_hex(32),
        "drop-to-empty" if expected_present else "empty-to-drop",
        *(before[field] for field in EPOCHS),
        before["connection_context"]["epoch"],
        before["tables_version"],
    ]


def expected_ack(args, before):
    return {
        "schema_version": "ovs-webui.lab-flow-cas.v1",
        "nonce": args[5],
        "status": "commit-ack",
        "tables_version": str(int(before["tables_version"]) + 1),
    }


def cas(f, before):
    args = params_for(before)
    reply = f.control(COMMAND, args)
    assert reply["error"] is None, reply
    assert json.loads(reply["result"]) == expected_ack(args, before)


def refuse(f, args, expected="LAB_FLOW_CAS_REFUSED", *, command=COMMAND):
    reply = f.control(command, args)
    assert reply.get("result") is None and reply["error"] == expected + "\n", reply


def observed_result(before, after):
    if after is None:
        return "recovery-required"
    combined = EXACT_IDENTITIES + EPOCHS + ("selector", "connection_context")
    if any(before[field] != after[field] for field in combined):
        return "recovery-required"
    if before["connection_context"] != dict(
            IDLE, epoch=before["connection_context"]["epoch"], ownership="unknown"):
        return "recovery-required"
    old = (before["state"], before["rule"])
    if old not in (("empty", None), ("present", RULE)):
        return "recovery-required"
    post = ("empty", None) if old[0] == "present" else ("present", RULE)
    actual = (after["state"], after["rule"])
    original_version = int(before["tables_version"])
    version = int(after["tables_version"])
    if actual == old and version == original_version:
        return "pre-image-observed"
    if actual == post and version == original_version + 1:
        return "post-image-observed"
    return "recovery-required"


def lose_reply(f, args):
    # Send once and discard the reply once readable. Do not retry the write.
    assert f.ready_peer(f.db_socket, f.database, f.database_start, "ovsdb-server")
    with socket.socket(socket.AF_UNIX) as peer:
        peer.settimeout(3)
        peer.connect(str(f.ctl))
        f.check_peer(peer, f.switch, f.switch_start, "ovs-vswitchd")
        peer.sendall(json.dumps(dict(method=COMMAND, params=args, id=1)).encode() + b"\n")
        ready, _, _ = select.select([peer], [], [], 3)
        assert ready, "No reply boundary reached before the fixture deadline"
        f.check_peer(peer, f.switch, f.switch_start, "ovs-vswitchd")


def recover_reply(f, args, before):
    reply = f.control(RECEIPT, args)
    if reply.get("error") is not None:
        assert reply["error"] in ("LAB_FLOW_CAS_RECEIPT_UNAVAILABLE\n",
                                  "FLOW_SOURCE_UNAVAILABLE\n"), reply
        assert reply.get("result") is None
        return "recovery-required"
    assert json.loads(reply["result"]) == expected_ack(args, before)
    after = context_sample(f, [before[field] for field in EXACT_IDENTITIES])
    if observed_result(before, after) != "post-image-observed":
        return "recovery-required"
    return "fixture-commit-observed"


def exercise(f, cases, mode):
    f.env["OVS_WEBUI_FLOW_CONTEXT_WITNESS"] = "1"
    f.restart_switch(f.bridge_uuid)
    available = f.control("list-commands", [])["result"]
    assert COMMAND not in available and RECEIPT not in available
    cases.append("startup_separate_opt_in_required")
    f.env["OVS_WEBUI_LAB_FLOW_CAS"] = "1"
    f.restart_switch(f.bridge_uuid)
    if mode == "read-only":
        available = f.control("list-commands", [])["result"]
        assert COMMAND not in available and RECEIPT not in available
        cases.append("compile_time_gate_ignores_write_startup_flag")
        return
    available = f.control("list-commands", [])["result"]
    assert COMMAND in available and RECEIPT in available
    identity = f.witness_identity()

    f.seed("198.51.100.43", COOKIE, "drop")
    unrelated = f.flows()
    empty = snapshot(f, identity)
    assert empty["state"] == "empty"
    assert observed_result(empty, snapshot(f, identity)) == "pre-image-observed"
    cas(f, empty)
    drop = snapshot(f, identity)
    assert observed_result(empty, drop) == "post-image-observed"
    cases.append("create_ack_requires_exact_independent_post_image")
    refuse(f, params_for(empty))
    refuse(f, params_for(drop, expected_present=False))
    assert observed_result(drop, snapshot(f, identity)) == "pre-image-observed"
    cases.append("stale_table_revision_and_wrong_pre_image_refused")
    for field in EXACT_IDENTITIES:
        replacement = "0000000000000001" if field == "datapath_id" else WRONG_UUID
        wrong_identity = {**drop, field: replacement}
        refuse(f, params_for(wrong_identity), expected="FLOW_SOURCE_UNAVAILABLE")
    for field in EPOCHS:
        wrong_epoch = {**drop, field: str(int(drop[field]) + 1)}
        refuse(f, params_for(wrong_epoch))
    connection = drop["connection_context"]
    wrong_connection = {**connection, "epoch": str(int(connection["epoch"]) + 1)}
    refuse(f, params_for({**drop, "connection_context": wrong_connection}))
    wrong_encoding = {**drop, "tables_version": "0" + drop["tables_version"]}
    refuse(f, params_for(wrong_encoding), expected="INVALID_LAB_FLOW_CAS_ARGUMENT")
    assert observed_result(drop, snapshot(f, identity)) == "pre-image-observed"
    cases.append("single_identity_or_epoch_change_refused_at_current_table_revision")
    cas(f, drop)
    deleted = snapshot(f, identity)
    assert observed_result(drop, deleted) == "post-image-observed"
    assert f.flows() == unrelated
    cases.append("strict_delete_preserves_same_cookie_unrelated_rule")

    # Successful deletion can be reversed using the reviewed successor image.
    deleted = snapshot(f, identity)
    lost_attempt = params_for(deleted)
    assert recover_reply(f, lost_attempt, deleted) == "recovery-required"
    lose_reply(f, lost_attempt)
    restored = snapshot(f, identity)
    assert observed_result(deleted, restored) == "post-image-observed"
    assert recover_reply(f, lost_attempt, deleted) == "fixture-commit-observed"
    assert recover_reply(f, lost_attempt, deleted) == "fixture-commit-observed"
    assert observed_result(deleted, snapshot(f, identity)) == "post-image-observed"
    cases.append("lost_restore_ack_bound_to_exact_attempt_and_post_image_without_replay")
    unmatched_attempt = list(lost_attempt)
    unmatched_attempt[5] = secrets.token_hex(32)
    assert recover_reply(f, unmatched_attempt, deleted) == "recovery-required"
    changed_attempt = list(lost_attempt)
    changed_attempt[7] = str(int(changed_attempt[7]) + 1)
    assert recover_reply(f, changed_attempt, deleted) == "recovery-required"
    cases.append("identical_post_image_without_matching_native_receipt_remains_unknown")
    with management_read_peer(f):
        active = sample_when(f, identity, **dict(IDLE, connections_present=True))
        assert connection_epoch(active) > connection_epoch(restored)
        assert active["tables_version"] == restored["tables_version"] and active["rule"] == restored["rule"]
        refuse(f, lost_attempt, expected="LAB_FLOW_CAS_RECEIPT_UNAVAILABLE", command=RECEIPT)
        refuse(f, params_for(active))
    idle = snapshot(f, identity)
    assert connection_epoch(idle) > connection_epoch(active)
    assert idle["tables_version"] == restored["tables_version"] and idle["rule"] == restored["rule"]
    refuse(f, lost_attempt, expected="LAB_FLOW_CAS_RECEIPT_UNAVAILABLE", command=RECEIPT)
    assert recover_reply(f, lost_attempt, deleted) == "recovery-required"
    cases.append("receipt_read_withholds_after_management_connection_epoch_changes")
    refuse(f, params_for(restored))
    assert observed_result(restored, idle) == "recovery-required"
    assert idle["state"] == "present"
    cases.append("admitted_management_and_open_close_aba_refuse_cas")
    cas(f, idle)
    successor = snapshot(f, identity)
    assert observed_result(idle, successor) == "post-image-observed"
    assert recover_reply(f, lost_attempt, deleted) == "recovery-required"
    cases.append("reviewed_inverse_restore_after_create")

    f.seed("198.51.100.42", WRONG_COOKIE, "drop")
    wrong = f.flows()
    # The typed reader must withhold an unsupported value independently
    # of the stale write request also being refused.
    assert context_sample(f, identity) is None
    refuse(f, params_for(idle))
    assert f.flows() == wrong
    cases.append("different_cookie_exact_match_is_untouched")

    f.restart_switch(f.bridge_uuid)
    identity = f.witness_identity()
    empty = snapshot(f, identity)
    assert empty["state"] == "empty"
    with configured_controller(f):
        assert context_sample(f, identity) is None
        refuse(f, params_for(empty), expected="FLOW_SOURCE_UNAVAILABLE")
    detached = snapshot(f, identity)
    assert detached["state"] == "empty"
    assert connection_epoch(detached) > connection_epoch(empty)
    refuse(f, params_for(empty))
    assert observed_result(empty, detached) == "recovery-required"
    cases.append("native_controller_withholds_cas_and_retired_scope_refuses_old_epoch")

    f.seed("198.51.100.43", COOKIE, "drop")
    before = f.flows()
    assert len(before) == 1 and "nw_dst=198.51.100.43" in before[0]
    uncapped = snapshot(f, identity)
    assert uncapped["state"] == "empty"
    capacity_row = f.vsctl("--", "--id=@cap", "create", "Flow_Table", "flow_limit=1",
                           "overflow_policy=evict", "--", "set", "Bridge", BRIDGE,
                           "flow_tables:231=@cap")
    try:
        assert f.vsctl("get", "Bridge", BRIDGE, "flow_tables:231") == capacity_row
        policy = f.vsctl("get", "Flow_Table", capacity_row, "flow_limit", "overflow_policy")
        assert [value.strip('[]" ') for value in policy.splitlines()] == ["1", "evict"]
        assert context_sample(f, identity) is None
        refuse(f, params_for(uncapped), expected="FLOW_SOURCE_UNAVAILABLE")
        assert f.flows() == before
    finally:
        f.vsctl("clear", "Bridge", BRIDGE, "flow_tables")
    assert f.vsctl("--if-exists", "get", "Bridge", BRIDGE, "flow_tables:231") == ""
    assert f.flows() == before
    restored_scope = snapshot(f, identity)
    assert restored_scope["state"] == "empty"
    refuse(f, params_for(uncapped))
    assert observed_result(uncapped, restored_scope) == "recovery-required"
    cases.append("configured_capacity_withholds_cas_without_eviction")

    f.restart_switch(f.bridge_uuid)
    refuse(f, params_for(restored_scope), expected="FLOW_SOURCE_UNAVAILABLE")
    assert context_sample(f, identity) is None
    new_identity = f.witness_identity()
    assert recover_reply(f, lost_attempt, deleted) == "recovery-required"
    assert observed_result(restored_scope, snapshot(f, new_identity)) == "recovery-required"
    assert new_identity[1] != identity[1] and new_identity[2] != identity[2]
    cases.append("restart_requires_fresh_identity_and_reconciliation")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--build", type=Path, required=True)
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--machine", choices=("x86_64", "aarch64"), required=True)
    parser.add_argument("--report", type=Path, required=True)
    parser.add_argument("--mode", choices=("read-only", "cas"), required=True)
    args = parser.parse_args()
    if os.getenv("OVS_FLOW_CAS_QUALIFICATION") != "1" or os.getenv("GITHUB_EVENT_NAME") != "workflow_dispatch":
        raise SystemExit("Flow CAS requires an explicitly enabled hosted manual dispatch")
    require_fixture(args.machine)
    paths = {name: (args.build / path).resolve(strict=True) for name, path in TOOLS.items()}
    schema = (args.source / "vswitchd/vswitch.ovsschema").resolve(strict=True)
    report = {"version": "3.3.9", "platform": args.machine, "mode": args.mode,
              "authority": "disposable-fixture-only", "cases": [],
              "ovs_vswitchd_sha256": sha(paths["ovs-vswitchd"])}
    try:
        subprocess.run(["/usr/sbin/ip", "link", "set", "lo", "up"], check=True, timeout=5)
        with tempfile.TemporaryDirectory(prefix="ofcas-", dir="/tmp") as temp, ExitStack() as cleanup:
            fixture = Fixture(Path(temp), paths, cleanup)
            fixture.init(schema)
            exercise(fixture, report["cases"], args.mode)
            assert fixture.launch_evidence() == report["ovs_vswitchd_sha256"]
        report["status"] = "pass"
    except BaseException as failure:
        report["status"] = "fail"
        report["error"] = f"{type(failure).__name__}: {failure}"[:1024]
        raise
    finally:
        args.report.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
