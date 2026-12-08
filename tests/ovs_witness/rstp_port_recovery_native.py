#!/usr/bin/env python3
"""Prove explicit recovery from a stale RSTP Port capture in a disposable VM."""

import argparse
from contextlib import redirect_stdout
import io
import json
import os
from pathlib import Path
import platform
import sys
import time

# Python's optional -I omits the script directory. Both modules come from the
# same reviewed scratch tree and no environment-provided modules are loaded.
sys.path.insert(0, str(Path(__file__).resolve().parent))
import qualify_stp_port_runtime as qual


TARGET, SIBLING = "owp-a", "owp-b"
ADDRESS_EVENTS = {
    "ipv4": (("192.0.2.1/32", "dev", TARGET, "scope", "link", "noprefixroute", "label", TARGET),
             "RTNL_IPV4_ADDRESS"),
    "ipv6": (("2001:db8::1/128", "dev", TARGET, "scope", "link", "noprefixroute", "nodad"),
             "RTNL_IPV6_ADDRESS"),
}
PORT_COSTS = {TARGET: qual.COST_BEFORE, SIBLING: qual.COST_SIBLING}
EXPECTED_REFINEMENT = "6986c782472289596446cf4daa60f5d5c6df7fe69c3d5e5a234072b8f598d8ed"
STALE_REASON = "PORT_BINDING_UNPROVEN"
STALE_DIAGNOSTIC = "CAPTURE_NETDEV_SEQ_CHANGED"
PROBE_CHECKS = {
    "this probe requires the exact refined diagnostic patch",
    "private fixture graph or kernel Port identities changed",
    "private fixture installed costs changed",
    "Bridge source advanced before the stale capture was observed",
    "sibling runtime identity changed during the address event",
    "target runtime identity rotated without a withheld stale capture",
    "target was withheld for a different diagnostic reason",
    "stale capture did not identify the injected address event",
    "address notification did not prove stale capture before the deadline",
    "sync advanced something besides the reviewed counters",
    "sync did not advance the root next_cfg exactly once",
    "sync did not produce a fresh configuration epoch",
    "sync replaced the independently observed sibling incarnation",
    "fresh target proof reused the stale incarnation",
    "stale evidence was accepted by the proof verifier",
}


def require_rejected(verification, message):
    try:
        verification()
    except qual.QualificationError as error:
        if str(error) != message:
            raise
    else:
        raise qual.QualificationError("stale evidence was accepted by the proof verifier")


def require_exact_sync(before, after):
    unaffected = qual.ANCHORS - qual.SAMPLING_EPOCHS.keys() - {"root_next_cfg"}
    qual.require(all(after[key] == before[key] for key in unaffected),
                 "sync advanced something besides the reviewed counters")
    # The legacy Go decoder already checked both root counters on the wire.
    qual.require(int(after["root_next_cfg"]) == int(before["root_next_cfg"]) + 1,
                 "sync did not advance the root next_cfg exactly once")
    qual.require(qual.sampling_epoch(after, "configuration_epoch") > qual.sampling_epoch(before, "configuration_epoch")
                 and qual.sampling_epoch(after, "idl_seqno") >= qual.sampling_epoch(before, "idl_seqno"),
                 "sync did not produce a fresh configuration epoch")


def observe_stale_capture(fixture, module, source, targets, previous, sequence_source, report):
    deadline = time.monotonic() + 6
    while time.monotonic() < deadline:
        qual.require(qual.fence(qual.settled_bridge(fixture)) == source,
                     "Bridge source advanced before the stale capture was observed")
        diagnostics = {}
        replies = qual.collect_port_samples(fixture, module, targets, diagnostics)
        qual.require(qual.fence(qual.settled_bridge(fixture)) == source,
                     "Bridge source advanced before the stale capture was observed")
        sibling = qual.port_observation(replies[SIBLING], source, targets[SIBLING][0], PORT_COSTS[SIBLING])
        qual.require(sibling == previous[SIBLING], "sibling runtime identity changed during the address event")

        response = replies[TARGET]
        if response["state"] == "withheld":
            diagnostic = diagnostics.get(TARGET, {"code": "DIAGNOSTIC_MISSING"})
            code = diagnostic["code"]
            # The collector exports only allow-listed diagnostic values.
            report["stale_diagnostic"] = code
            if "sequence_source" in diagnostic:
                report["stale_sequence_source"] = diagnostic["sequence_source"]
            qual.require(response["reason"] == STALE_REASON and code == STALE_DIAGNOSTIC,
                         "target was withheld for a different diagnostic reason")
            qual.require(diagnostic.get("sequence_source") == sequence_source,
                         "stale capture did not identify the injected address event")
            return response
        instance = qual.port_observation(response, source, targets[TARGET][0], PORT_COSTS[TARGET])
        qual.require(instance == previous[TARGET], "target runtime identity rotated without a withheld stale capture")
        # Kernel ACK confirms the address operation. Only the actual diagnosed
        # refused read proves consumption of the asynchronous notification.
        time.sleep(0.03)
    raise qual.QualificationError("address notification did not prove stale capture before the deadline")


def read_targets(fixture, module):
    return {name: qual.tuple_for(fixture, module, name) for name in qual.PORTS}


def run_probe(args, module, report):
    report["phase"] = "private-fixture"
    with module.Fixture(args.build, args.source, decoder=str(args.decoder)) as fixture:
        qual.prepare_rstp_ports(fixture)

        report["phase"] = "initial-strict-proof"
        source = qual.fence(qual.settled_bridge(fixture))
        targets = read_targets(fixture, module)
        qual.require(all(targets[name][1] == str(PORT_COSTS[name]) for name in qual.PORTS)
                     and qual.installed_costs(fixture, module) == PORT_COSTS,
                     "private fixture installed costs changed")
        old_instances, _, old_fence, old_proofs, _ = qual.sample_ports(
            fixture, module, source, targets, PORT_COSTS, None, diagnose=True,
        )

        report["phase"] = "private-address-notification"
        address_arguments, sequence_source = ADDRESS_EVENTS[args.family]
        fixture.network("address", "add", *address_arguments)
        refused = observe_stale_capture(fixture, module, old_fence, targets, old_instances, sequence_source, report)
        qual.require(read_targets(fixture, module) == targets, "private fixture graph or kernel Port identities changed")
        qual.require(qual.installed_costs(fixture, module) == PORT_COSTS, "private fixture installed costs changed")
        require_rejected(lambda: qual.load_port_reply(json.dumps(old_proofs[TARGET]), refused["nonce"]),
                         "wrong reply capability or nonce")
        report["strict_stale_withholding"] = True
        report["prior_nonce_replay_rejected"] = True

        report["phase"] = "exact-reviewed-sync"
        # Performs an OVSDB wait on the old next_cfg, sets exactly old+1, and
        # waits for cur_cfg to consume that generation in this private fixture.
        fixture.sync()
        new_source = qual.fence(qual.settled_bridge(fixture))
        require_exact_sync(old_fence, new_source)
        qual.require(read_targets(fixture, module) == targets, "private fixture graph or kernel Port identities changed")
        qual.require(qual.installed_costs(fixture, module) == PORT_COSTS, "private fixture installed costs changed")

        report["phase"] = "fresh-strict-proof"
        current, _, fresh_fence, _, _ = qual.sample_ports(
            fixture, module, new_source, targets, PORT_COSTS, None, diagnose=True,
        )
        require_exact_sync(old_fence, fresh_fence)
        qual.require(current[TARGET] != old_instances[TARGET], "fresh target proof reused the stale incarnation")
        qual.require(current[SIBLING] == old_instances[SIBLING], "sync replaced the independently observed sibling incarnation")
        for name, old in old_proofs.items():
            qual.port_observation(old, old_fence, targets[name][0], PORT_COSTS[name])
            require_rejected(lambda: qual.port_observation(old, fresh_fence, targets[name][0], PORT_COSTS[name]),
                             qual.SOURCE_FENCE_MISMATCH)
        report["previous_proofs_rejected_after_sync"] = len(old_proofs)
        report["next_cfg_delta"] = 1
        report["installed_path_costs"] = {"target": PORT_COSTS[TARGET], "sibling": PORT_COSTS[SIBLING]}
        report["target_runtime_id_rotated"] = True
        report["sibling_runtime_id_rotated"] = False
        report["phase"] = "fixture-cleanup"


def describe_failure(error):
    failure = {"type": type(error).__name__}
    if isinstance(error, qual.QualificationError):
        if str(error) in (PROBE_CHECKS | qual.REPORTABLE_CHECKS):
            failure["assertion"] = str(error)
        if error.withheld_reason in qual.PUBLIC_WITHHELD_REASONS:
            failure["withheld_reason"] = error.withheld_reason
        if error.binding_diagnostic is not None:
            failure["binding_diagnostic"] = error.binding_diagnostic
    return failure


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--disposable-vm", action="store_true", required=True)
    parser.add_argument("--family", choices=ADDRESS_EVENTS, default="ipv4")
    for name in ("repo", "source", "build", "manifest", "decoder", "report"):
        parser.add_argument("--" + name, type=Path, required=True)
    parser.add_argument("--manifest-sha256", required=True)
    parser.add_argument("--build-commit", required=True)
    args = parser.parse_args()
    for name in ("repo", "source", "build", "manifest", "decoder", "report"):
        setattr(args, name, getattr(args, name).resolve())
    if (not __debug__ or sys.platform != "linux" or os.geteuid() != 0
            or platform.machine() not in {"x86_64", "aarch64"}
            or os.stat("/proc/self/ns/net").st_ino == os.stat("/proc/1/ns/net").st_ino):
        parser.exit(1, "Recovery probe requires root in an outer network namespace on a disposable native Linux VM.\n")
    if args.report.exists():
        parser.exit(1, "Recovery report path already exists.\n")

    args.version = "3.3.9"
    args.variant = "sanitized"
    report = {"build_commit": args.build_commit, "architecture": platform.machine(), "phase": "build-provenance",
              "result": "failed", "manager_write_admission": False, "independent_recovery_probe": True,
              "address_family": args.family}
    try:
        qual.require(qual.sha256(args.repo / "extensions/ovs-witness/3.3.9/rstp-port-witness-3.3.9.patch")
                     == EXPECTED_REFINEMENT, "this probe requires the exact refined diagnostic patch")
        qual.approved_build(args)
        module = qual.load_fixture(args.repo, args.version)
        # Fixture cleanup emits its private daemon logs. Export only the report
        # fields declared here, even when a native proof or sanitizer fails.
        with redirect_stdout(io.StringIO()):
            run_probe(args, module, report)
        report["phase"] = "completed"
        report["result"] = "explicit_read_only_recovery_proven"
    except Exception as error:
        report["failure"] = describe_failure(error)
    with args.report.open("x", encoding="utf-8") as output:
        json.dump(report, output, indent=2)
        output.write("\n")
    print(json.dumps(report))
    return 1 if report["result"] == "failed" else 0


if __name__ == "__main__":
    sys.exit(main())
