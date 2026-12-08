#!/usr/bin/env python3
"""Qualify an isolated RSTP Port witness without adding a Manager writer."""

import argparse
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import platform
import re
import sys
import time
import uuid

FIXTURE_SHA256 = "bf090f9fc1ec0a0df1a18e9a76163d1683708fa639a204f979e643464f40a92a"
COMMAND = "ovs-webui/stp-port-witness-v1"
SCHEMA = "ovs-webui.stp-port-witness.v1"
PARAMETER_COMMAND = "ovs-webui/stp-port-witness-v2"
PARAMETER_SCHEMA = "ovs-webui.stp-port-witness.v2"
BRIDGE = "br-witness"
PORTS = {"owp-a": "owp-pa", "owp-b": "owp-pb"}
COST_BEFORE, COST_AFTER, COST_SIBLING = 1234, 4321, 2345
MAX_REPLY = 16 * 1024
ANCHORS = {
    "daemon_instance_id", "database_root_uuid", "authority_epoch", "idl_seqno",
    "bridge_uuid", "bridge_runtime_instance_id", "bridge_binding_epoch",
    "configuration_epoch", "root_next_cfg", "runtime_input_digest",
}
SAMPLING_EPOCHS = {"configuration_epoch": (1 << 64) - 2, "idl_seqno": (1 << 32) - 1}
TRANSIENT_PORT_REASONS = {"CONFIGURATION_IN_PROGRESS", "PORT_BINDING_UNPROVEN", "PORT_NOT_PARTICIPATING"}
SOURCE_FENCE_MISMATCH = "source fence differs from the settled Bridge witness"
BINDING_DIAGNOSTICS = {
    "CAPTURE_PRECONDITIONS", "CAPTURE_PROVIDER_UNAVAILABLE", "CAPTURE_COST_MISMATCH",
    "DUPLICATE_PORT_RELATION", "INTERFACE_RELATION", "LIVE_PORT_RELATION",
    "PROVIDER_ENGINE_MISSING", "PROVIDER_NETDEV_ASSOCIATION", "PROVIDER_ENGINE_NO_INCARNATION",
    "PROVIDER_NETDEV_UNAVAILABLE", "PROVIDER_ENGINE_OWNER", "PROVIDER_NETDEV_SEQ_CHANGED",
    "PROVIDER_IFINDEX_CHANGED", "PROVIDER_UNAVAILABLE", "CAPTURE_EPOCH_MISMATCH",
    "CAPTURE_IFINDEX_CHANGED", "CAPTURE_NETDEV_SEQ_CHANGED",
    "CAPTURE_ENGINE_CHANGED", "CAPTURE_IDENTITY_MISMATCH", "CAPTURE_NO_INCARNATION",
    "POSTREAD_SOURCE_CHANGED", "POSTREAD_NETDEV_SEQ_CHANGED", "POSTREAD_IFINDEX_CHANGED",
    "DIAGNOSTIC_UNAVAILABLE", "ROTATION_INITIAL", "ROTATION_ATTACHMENT_CHANGED",
    "ROTATION_IFINDEX_CHANGED", "ROTATION_ENGINE_CHANGED", "ROTATION_NETDEV_SEQ_CHANGED",
}
SEQUENCE_SOURCES = {
    "RTNL_IPV4_ADDRESS", "RTNL_IPV6_ADDRESS", "RTNL_OTHER_ADDRESS",
    "RTNL_LINK_UPDATED", "RTNL_LINK_REMOVED", "RTNL_OVERFLOW",
    "MII_CARRIER", "RTNL_GETLINK", "MULTIPLE_TRACKED", "UNATTRIBUTED",
}
REPORTABLE_CHECKS = {
    "the existing Bridge witness did not settle",
    "disposable Port table did not contain the exact fixture configuration",
    "native lab oracle unavailable",
    "native lab oracle had unexpected participants",
    "local installed RSTP costs differed",
    "local installed RSTP priorities differed",
    "disposable Port table did not contain exact RSTP parameters",
    "installed RSTP Port parameters differed",
    "unqualified RSTP parameters were not withheld",
    "eligible Port was withheld",
    SOURCE_FENCE_MISMATCH,
    "source identity, authority or inputs changed during Port samples",
    "source sampling counter is not a canonical decimal string",
    "source sampling counter exceeds its native range",
    "source epochs moved backwards",
    "Port reply was outside the verified Bridge epochs",
    "no stable Bridge epoch covered the complete Port observation",
    "candidate returned trusted evidence for an unqualified Port",
    "wrong captured Port configuration",
    "installed cost differs from native lab oracle",
    "sibling runtime identity changed",
    "unchanged Port acquired a different runtime identity",
    "previous Port proofs did not share one source fence",
    "intentional reconfiguration changed source authority or Bridge identity",
    "intentional reconfiguration did not retire the previous source fence",
    "previous Port proof was accepted under a fresh source fence",
    "missing independently verified prior sibling proof",
}
PORT_FIELDS = {
    "ovs_uuid", "interface_uuid", "ofport", "ifindex", "runtime_instance_id",
    "protocol", "configured_path_cost", "installed_path_cost",
}
PORT_PARAMETER_FIELDS = {
    "configured_priority", "installed_priority", "configured_admin_edge", "installed_admin_edge",
}
GONE = {"PORT_NOT_CONFIGURED", "PORT_BINDING_UNPROVEN"}
NONPARTICIPATING = {"PORT_NOT_PARTICIPATING", "PORT_BINDING_UNPROVEN"}
UNAPPLIED = {"PORT_COST_UNPROVEN", "PORT_COST_UNQUALIFIED", "SETTER_REPORTED_ERROR"}
PUBLIC_WITHHELD_REASONS = TRANSIENT_PORT_REASONS | UNAPPLIED | GONE | {
    "BRIDGE_NOT_CONFIGURED", "EPOCH_EXHAUSTED", "IDL_NOT_CONNECTED", "IDL_LOCK_CONTENDED",
    "IDL_LOCK_UNOWNED", "BINDING_UNPROVEN", "PORT_PROTOCOL_UNSUPPORTED",
    "PORT_PARAMETERS_UNQUALIFIED", "PORT_PARAMETERS_UNPROVEN",
}
MODES = {
    "baseline": ("v1-gap", True, False),
    "default": ("default-denial", False, False),
    "legacy": ("legacy-only", True, False),
    "enabled": ("port-witness", True, True),
    "sanitized": ("port-witness", True, True),
}
BINARIES = {
    "ovsdb/ovsdb-client", "ovsdb/ovsdb-server", "ovsdb/ovsdb-tool",
    "utilities/ovs-appctl", "utilities/ovs-vsctl", "vswitchd/ovs-vswitchd",
}


class QualificationError(Exception):
    """A proof was missing, ambiguous, or contradicted by native evidence."""

    def __init__(self, message, withheld_reason=None):
        super().__init__(message)
        self.withheld_reason = withheld_reason
        self.binding_diagnostic = None


def require(ok, message):
    if not ok:
        raise QualificationError(message)


def strict_object(pairs):
    result = {}
    for key, value in pairs:
        require(key not in result, "duplicate JSON field: " + key)
        result[key] = value
    return result


def strict_json(text):
    try:
        return json.loads(text, object_pairs_hook=strict_object,
                          parse_constant=lambda _: require(False, "non-finite JSON number"))
    except json.JSONDecodeError as exc:
        raise QualificationError("invalid JSON reply") from exc


def match_keys(value, fields, label):
    require(isinstance(value, dict) and set(value) == fields, "invalid " + label + " shape")


def valid_uuid(value):
    try:
        return isinstance(value, str) and str(uuid.UUID(value)) == value and uuid.UUID(value).int != 0
    except (ValueError, AttributeError):
        return False


def load_port_reply(raw, nonce, *, schema=SCHEMA):
    require(isinstance(raw, str) and len(raw.encode("utf-8")) <= MAX_REPLY, "reply exceeds byte ceiling")
    data = strict_json(raw)
    require(isinstance(data, dict), "reply must be an object")
    require(data.get("schema_version") == schema and data.get("nonce") == nonce,
            "wrong reply capability or nonce")
    base = {"schema_version", "nonce", "state"}
    if data.get("state") == "withheld":
        match_keys(data, base | {"reason"}, "withheld reply")
        reason = data["reason"]
        require(isinstance(reason, str) and bool(re.fullmatch(r"[A-Z][A-Z_0-9]{0,63}", reason)),
                "invalid withheld reason")
        return data
    require(data.get("state") == "known", "invalid reply state")
    match_keys(data, base | {"fence", "port"}, "known reply")
    match_keys(data["fence"], ANCHORS, "source fence")
    fields = PORT_FIELDS | PORT_PARAMETER_FIELDS if schema == PARAMETER_SCHEMA else PORT_FIELDS
    match_keys(data["port"], fields, "port observation")
    if schema == PARAMETER_SCHEMA:
        port = data["port"]
        for field in ("configured_priority", "installed_priority"):
            value = port[field]
            require(type(value) is int and 0 <= value <= 240 and value % 16 == 0,
                    "invalid RSTP Port priority")
        for field in ("configured_admin_edge", "installed_admin_edge"):
            require(type(port[field]) is bool, "invalid RSTP Port admin edge")
    return data


def port_observation(data, expected_fence, expected_port, expected_cost):
    if data["state"] != "known":
        raise QualificationError("eligible Port was withheld", data.get("reason"))
    require(all(type(data["fence"][key]) is type(expected_fence[key])
                and data["fence"][key] == expected_fence[key] for key in ANCHORS),
            SOURCE_FENCE_MISMATCH)
    port = data["port"]
    for key in ("ovs_uuid", "interface_uuid", "runtime_instance_id"):
        require(valid_uuid(port[key]), "invalid " + key)
    for key in ("ofport", "ifindex", "configured_path_cost", "installed_path_cost"):
        require(type(port[key]) is int, "invalid numeric " + key)
    for key, expected in expected_port.items():
        require(port[key] == expected, "wrong target " + key)
    require(port["protocol"] == "rstp", "exclusive RSTP required")
    require(1 <= expected_cost <= 200_000_000, "expected cost outside native range")
    require(port["configured_path_cost"] == expected_cost, "wrong captured Port configuration")
    require(port["installed_path_cost"] == expected_cost, "installed cost differs from native lab oracle")
    return port["runtime_instance_id"]


def check_port_parameters(port, expected):
    priority, admin_edge = expected
    require(port["configured_priority"] == port["installed_priority"] == priority and
            port["configured_admin_edge"] is port["installed_admin_edge"] is admin_edge,
            "installed RSTP Port parameters differed")


def fence(witness):
    db, bridge, config = witness["database"], witness["bridge"], witness["configuration"]
    return {
        "daemon_instance_id": witness["daemon_instance_id"],
        "database_root_uuid": db["root_uuid"],
        "authority_epoch": db["authority_epoch"],
        "idl_seqno": config["idl_seqno"],
        "bridge_uuid": bridge["ovs_uuid"],
        "bridge_runtime_instance_id": bridge["runtime_instance_id"],
        "bridge_binding_epoch": bridge["binding_epoch"],
        "configuration_epoch": config["epoch"],
        "root_next_cfg": config["root_next_cfg"],
        "runtime_input_digest": config["runtime_input_digest"],
    }


def sha256(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def approved_build(args):
    manifest_raw = args.manifest.read_bytes()
    require(len(manifest_raw) <= 512 * 1024 and hashlib.sha256(manifest_raw).hexdigest() == args.manifest_sha256,
            "wrong build manifest digest")
    manifest = strict_json(manifest_raw.decode("utf-8"))
    pinned = strict_json((args.repo / "extensions" / "ovs-witness" / args.version / "upstream.json").read_text())
    require(manifest["upstream"] == pinned and pinned["version"] == args.version, "wrong upstream pin")
    require(manifest["source_commit"] == args.build_commit, "wrong witness build source commit")
    require(manifest["architecture"] == platform.machine(), "witness build must match the native runner")
    require(manifest["status"] == "isolated-prototype" and manifest["manager_write_admission"] is False,
            "build is missing its qualification scope")
    require(manifest["witness_abi"] == "ovs-webui.stp-witness.v1" and manifest["port_witness_abi"] == SCHEMA,
            "build ABIs differ")
    require(manifest["fixture_sha256"] == FIXTURE_SHA256, "manifest fixture differs from the reviewed fixture")
    require(sha256(args.decoder) == manifest["decoder_sha256"], "wrong legacy witness decoder binary")
    extension = args.repo / "extensions" / "ovs-witness" / args.version
    require(sha256(extension / "witness.patch") == manifest["base_patch_sha256"], "wrong Bridge witness patch")
    require(sha256(extension / "rstp-port-witness-3.3.9.patch") == manifest["patch_sha256"],
            "wrong Port witness patch")
    modes = manifest["variants"]
    match_keys(modes, set(MODES), "build variants")
    variant = modes[args.variant]
    source = "baseline" if args.variant == "baseline" else "patched"
    require(variant["source"] == source and args.source.name == source + "-source", "wrong source tree for variant")
    _, bridge_witness, port_witness = MODES[args.variant]
    require(variant["bridge_witness"] is bridge_witness and variant["port_witness"] is port_witness,
            "wrong witness build configuration")
    require(variant["sanitizers"] == (["address", "undefined"] if args.variant == "sanitized" else []),
            "wrong sanitizer build mode")
    require(variant["port_binding_diagnostics"] is (args.variant == "sanitized"),
            "port binding diagnostics require the isolated sanitizer build")
    inputs = manifest[source + "_inputs"]
    expected_inputs = strict_json((extension / "rstp-port-witness-3.3.9-inputs.json").read_text())
    names = set(expected_inputs)
    if source == "patched":
        names.add("vswitchd/ovs-webui-stp-port-witness.inc")
    else:
        require(inputs == expected_inputs, "wrong base v1 witness inputs")
    match_keys(inputs, names, "source inputs")
    for name, digest in inputs.items():
        require(sha256(args.source / name) == digest, "source input differs from build provenance")
    require(sha256(args.source / "vswitchd" / "vswitch.ovsschema") == pinned["inputs"]["vswitchd/vswitch.ovsschema"],
            "OVSDB schema differs from pinned upstream")
    match_keys(variant["binaries"], BINARIES, "build executables")
    for name, digest in variant["binaries"].items():
        require(sha256(args.build / name) == digest, "wrong fixture executable")


def load_fixture(repo, version):
    os.chdir(repo)
    os.environ["OVS_WITNESS_VERSION"] = version
    path = repo / "tests" / "ovs_witness" / "prototype.py"
    require(hashlib.sha256(path.read_bytes().replace(b"\r\n", b"\n")).hexdigest() == FIXTURE_SHA256,
            "isolation fixture differs from the archived base")
    spec = importlib.util.spec_from_file_location("isolated_ovs_fixture", path)
    require(spec is not None and spec.loader is not None, "missing archived isolation fixture")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def settled_bridge(fixture):
    deadline = time.monotonic() + 6
    while time.monotonic() < deadline:
        sample = fixture.witness()
        if sample["state"] == "known":
            require(sample["native"]["rstp"]["enabled"] is True and sample["native"]["stp"]["enabled"] is False,
                    "fixture is not running exclusive RSTP")
            return sample
        time.sleep(0.05)
    raise QualificationError("the existing Bridge witness did not settle")


def tuple_for(fixture, module, name):
    inputs = fixture.independent_inputs()
    ports = [p for p in inputs["Port"] if p["name"] == name]
    require(len(ports) == 1, "fixture Port name is missing or ambiguous")
    port = ports[0]
    refs = module.members(port["interfaces"])
    require(len(refs) == 1, "fixture Port requires exactly one Interface")
    matching = [row for row in inputs["Interface"] if row["_uuid"] == refs[0]]
    require(len(matching) == 1 and matching[0]["name"] == name, "fixture Interface binding differs")
    ofport = module.members(matching[0]["ofport"])
    native = strict_json(fixture.network("-j", "link", "show", "dev", name).decode())
    require(len(ofport) == 1 and type(ofport[0]) is int and 1 <= ofport[0] < 0xFF00,
            "fixture requires a live, non-reserved ofport")
    require(len(native) == 1 and type(native[0]["ifindex"]) is int and native[0]["ifindex"] > 0,
            "fixture requires one existing Linux netdev")
    other_config = dict(port["other_config"][1])
    return {"ovs_uuid": port["_uuid"][1], "interface_uuid": refs[0][1],
            "ofport": ofport[0], "ifindex": native[0]["ifindex"]}, other_config.get("rstp-path-cost")


def installed_port_details(fixture, module, participants):
    # Oracle for short, unique synthetic names in this disposable lab only.
    # The upstream text truncates names and carries no native Port UUID.
    outer = module.control(fixture.root / "vsd.ctl", "rstp/show", [BRIDGE])
    require(outer.get("error") is None and isinstance(outer.get("result"), str), "native lab oracle unavailable")
    details = {}
    for line in outer["result"].splitlines():
        columns = line.split()
        if not columns or columns[0] not in PORTS:
            continue
        require(columns[0] not in details and len(columns) == 5 and columns[3].isdigit() and
                re.fullmatch(r"[0-9]{1,3}\.[0-9]{1,4}", columns[4]), "ambiguous lab oracle row")
        details[columns[0]] = (int(columns[3]), int(columns[4].split(".")[0]))
    require(set(details) == set(participants), "native lab oracle had unexpected participants")
    return details


def installed_costs(fixture, module, participants=PORTS):
    return {name: values[0] for name, values in installed_port_details(fixture, module, participants).items()}


def port_reply(fixture, module, port_uuid, bridge_uuid=None, *, command=COMMAND):
    fixture.attest()
    nonce = os.urandom(32).hex()
    outer = module.control(fixture.root / "vsd.ctl", command, [bridge_uuid or fixture.bridge_uuid, port_uuid, nonce])
    fixture.attest()
    require(outer.get("error") is None, "the experimental Port witness command is not available")
    return load_port_reply(outer.get("result"), nonce, schema=PARAMETER_SCHEMA if command == PARAMETER_COMMAND else SCHEMA)


def check_fence_scope(expected, actual):
    require(all(type(actual[key]) is type(expected[key]) and actual[key] == expected[key]
                for key in ANCHORS - SAMPLING_EPOCHS.keys()),
            "source identity, authority or inputs changed during Port samples")


def sampling_epoch(source, key):
    # Both C witnesses serialize the counters as strings, and the existing
    # Go decoder bounds them to these same native widths.
    raw = source[key]
    require(isinstance(raw, str) and re.fullmatch(r"0|[1-9][0-9]{0,19}", raw),
            "source sampling counter is not a canonical decimal string")
    number = int(raw)
    require(number <= SAMPLING_EPOCHS[key], "source sampling counter exceeds its native range")
    return number


def check_sample_window(before, after, replies, targets, costs, expected_denial, diagnostics=None, *, parameters=None):
    check_fence_scope(before, after)
    first = {key: sampling_epoch(before, key) for key in SAMPLING_EPOCHS}
    last = {key: sampling_epoch(after, key) for key in SAMPLING_EPOCHS}
    require(all(first[key] <= last[key] for key in SAMPLING_EPOCHS), "source epochs moved backwards")
    changed = before != after
    observed = {}
    for name, reply in replies.items():
        denial = expected_denial if name == "owp-a" else None
        if (changed and reply["state"] == "withheld"
                and reply["reason"] in TRANSIENT_PORT_REASONS):
            continue
        if denial:
            require(reply["state"] == "withheld" and reply["reason"] in denial,
                    "candidate returned trusted evidence for an unqualified Port")
            continue
        if reply["state"] == "known":
            sampled = reply["fence"]
            check_fence_scope(before, sampled)
            require(all(first[key] <= sampling_epoch(sampled, key) <= last[key]
                        for key in SAMPLING_EPOCHS), "Port reply was outside the verified Bridge epochs")
            # Even a crossed window cannot excuse a contradictory native value.
            expected = {**before, **{key: sampled[key] for key in SAMPLING_EPOCHS}}
        else:
            expected = before
        try:
            observed[name] = port_observation(reply, expected, targets[name][0], costs[name])
            if parameters is not None:
                check_port_parameters(reply["port"], parameters[name])
        except QualificationError as error:
            if diagnostics is not None and error.withheld_reason == "PORT_BINDING_UNPROVEN":
                error.binding_diagnostic = {
                    "slot": "target" if name == "owp-a" else "sibling",
                    **diagnostics.get(name, {"code": "DIAGNOSTIC_MISSING"}),
                }
            raise
    return None if changed else observed


def binding_diagnostic(path, offset):
    try:
        with path.open("rb") as source:
            source.seek(offset)
            block = source.read(8193)
    except OSError:
        return {"code": "DIAGNOSTIC_UNAVAILABLE"}
    if len(block) > 8192:
        return {"code": "DIAGNOSTIC_LOG_LIMIT"}
    entries = []
    # Only one complete, code-only Bridge log entry for this single RPC is
    # admissible. Paths, timestamps, UUIDs, counters and other logs stay private.
    for line in block.split(b"\n")[:-1]:
        matched = re.fullmatch(
            rb"[^\r\n]*\|bridge(?:\([^|]*\))?\|INFO\|ovs-webui-rstp-port-diagnostic=([A-Z_]+)"
            rb"(?: sequence_source=([^\r\n]*))?", line,
        )
        if not matched or (code := matched[1].decode("ascii")) not in BINDING_DIAGNOSTICS:
            continue
        entry = {"code": code}
        if code == "CAPTURE_NETDEV_SEQ_CHANGED" and matched[2] is not None:
            source = matched[2].decode("ascii", errors="replace")
            if source in SEQUENCE_SOURCES:
                entry["sequence_source"] = source
        entries.append(entry)
    if len(entries) == 1:
        return entries[0]
    return {"code": "DIAGNOSTIC_AMBIGUOUS" if entries else "DIAGNOSTIC_MISSING"}


def collect_port_samples(fixture, module, targets, diagnostics, *, command=COMMAND):
    replies = {}
    log = fixture.root / "ovs-vswitchd.log"
    for name, target in targets.items():
        offset = None
        if diagnostics is not None:
            try:
                offset = log.stat().st_size
            except OSError:
                diagnostics[name] = {"code": "DIAGNOSTIC_UNAVAILABLE"}
        reply = port_reply(fixture, module, target[0]["ovs_uuid"], command=command)
        if offset is not None and (reply["state"] == "known" or reply.get("reason") == "PORT_BINDING_UNPROVEN"):
            diagnostics[name] = binding_diagnostic(log, offset)
        replies[name] = reply
    return replies


def sample_ports(fixture, module, before, targets, costs, expected_denial, diagnose, *, parameters=None):
    # Interface notifications can advance the Bridge configuration epoch even
    # when OVSDB inputs are unchanged. Only read again after proving overlap
    # was lost within the same authority, binding and configuration input.
    deadline = time.monotonic() + 8
    retries = 0
    while True:
        diagnostics = {} if diagnose else None
        command = PARAMETER_COMMAND if parameters is not None else COMMAND
        replies = collect_port_samples(fixture, module, targets, diagnostics, command=command)
        after = fence(settled_bridge(fixture))
        observed = check_sample_window(before, after, replies, targets, costs, expected_denial, diagnostics,
                                       parameters=parameters)
        if observed is not None:
            return observed, retries, before, {name: replies[name] for name in observed}, diagnostics
        require(time.monotonic() < deadline, "no stable Bridge epoch covered the complete Port observation")
        before = after
        retries += 1


def reject_retired_port_proofs(previous, current, targets, costs):
    require("owp-b" in previous, "missing independently verified prior sibling proof")
    old_source = previous["owp-b"]["fence"]
    unchanged = ANCHORS - SAMPLING_EPOCHS.keys() - {"root_next_cfg", "runtime_input_digest"}
    require(all(type(current[key]) is type(old_source[key]) and current[key] == old_source[key]
                for key in unchanged),
            "intentional reconfiguration changed source authority or Bridge identity")
    # Both source records came from independent, decoder-checked Bridge reads.
    require(int(old_source["root_next_cfg"]) < int(current["root_next_cfg"])
            and old_source["runtime_input_digest"] != current["runtime_input_digest"]
            and sampling_epoch(old_source, "configuration_epoch") < sampling_epoch(current, "configuration_epoch")
            and sampling_epoch(old_source, "idl_seqno") <= sampling_epoch(current, "idl_seqno"),
            "intentional reconfiguration did not retire the previous source fence")
    for name, proof in previous.items():
        # Validate the retained proof against the same independently observed
        # Port tuple and native cost before checking rejection in the new scope.
        require(proof["fence"] == old_source, "previous Port proofs did not share one source fence")
        port_observation(proof, old_source, targets[name][0], costs[name])
        try:
            port_observation(proof, current, targets[name][0], costs[name])
        except QualificationError as error:
            if str(error) != SOURCE_FENCE_MISMATCH:
                raise
        else:
            raise QualificationError("previous Port proof was accepted under a fresh source fence")
    return len(previous)


def require_same_incarnation(name, observed, previous, diagnostics):
    if observed[name] == previous[name]:
        return
    error = QualificationError(
        "sibling runtime identity changed" if name == "owp-b" else "unchanged Port acquired a different runtime identity",
    )
    if diagnostics is not None:
        code = diagnostics.get(name, {"code": "DIAGNOSTIC_MISSING"})["code"]
        error.binding_diagnostic = {
            "slot": "target" if name == "owp-a" else "sibling",
            "code": code if code.startswith("ROTATION_") else "DIAGNOSTIC_UNAVAILABLE",
        }
    raise error


def expect_unregistered(fixture, module, command, args):
    fixture.attest()
    outer = module.control(fixture.root / "vsd.ctl", command, args)
    fixture.attest()
    error = outer.get("error")
    require(outer.get("result") is None and isinstance(error, str)
            and error.startswith(f'"{command}" is not a valid command (use "list-commands"'),
            "this control build did not prove the command was unregistered")


def prepare_rstp_ports(fixture):
    fixture.vsctl("set", "Bridge", BRIDGE, "stp_enable=false", "rstp_enable=true")
    for name, peer in PORTS.items():
        fixture.network("link", "add", name, "type", "veth", "peer", "name", peer)
        for device in (name, peer):
            # Avoid asynchronous automatic link-local changes in this controlled
            # topology. The recovery fixture injects explicit IPv6 events.
            fixture.network("link", "set", device, "addrgenmode", "none")
            fixture.network("link", "set", device, "up")
        cost = COST_BEFORE if name == "owp-a" else COST_SIBLING
        fixture.vsctl("add-port", BRIDGE, name, "--", "set", "Interface", name, "type=system", "--",
                      "set", "Port", name, f"other_config:rstp-path-cost={cost}")


def qualify_installed_parameters(args, fixture, module, cases):
    expected = {"owp-a": (128, False), "owp-b": (96, True)}
    costs = {"owp-a": COST_BEFORE, "owp-b": COST_SIBLING}

    def set_parameters(name, values):
        priority, admin_edge = values
        fixture.vsctl("set", "Port", name, f"other_config:rstp-port-priority={priority}",
                      f"other_config:rstp-port-admin-edge={str(admin_edge).lower()}")

    def capture(name):
        args.phase = name
        args.checkpoint = "independent-port-parameters"
        before = fence(settled_bridge(fixture))
        targets = {port: tuple_for(fixture, module, port) for port in PORTS}
        configs = {row["name"]: dict(row["other_config"][1]) for row in fixture.independent_inputs()["Port"]
                   if row["name"] in PORTS}
        require(all(configs[port].get("rstp-port-priority") == str(priority) and
                    configs[port].get("rstp-port-admin-edge") == str(admin_edge).lower()
                    for port, (priority, admin_edge) in expected.items()),
                "disposable Port table did not contain exact RSTP parameters")
        installed = installed_port_details(fixture, module, PORTS)
        require(installed == {port: (costs[port], priority) for port, (priority, _) in expected.items()},
                "local installed RSTP priorities differed")
        args.checkpoint = "typed-port-parameters"
        observed, _, _, _, _ = sample_ports(fixture, module, before, targets, costs, None,
                                           diagnose=args.variant == "sanitized", parameters=expected)
        cases.append({"name": name, "target_priority": expected["owp-a"][0],
                      "target_admin_edge": expected["owp-a"][1], "sibling_priority": expected["owp-b"][0],
                      "sibling_admin_edge": expected["owp-b"][1]})
        return targets, observed

    args.phase = "typed_parameters_baseline"
    for name, values in expected.items():
        set_parameters(name, values)
    original, original_runtime = capture("typed_parameters_baseline")
    expected["owp-a"] = (0, True)
    set_parameters("owp-a", expected["owp-a"])
    changed, changed_runtime = capture("typed_parameters_target_change")
    require(changed == original and changed_runtime == original_runtime,
            "unchanged Port acquired a different runtime identity")

    expected["owp-a"] = (128, False)
    set_parameters("owp-a", expected["owp-a"])
    restored, restored_runtime = capture("typed_parameters_target_restored")
    require(restored == original and restored_runtime == original_runtime,
            "unchanged Port acquired a different runtime identity")

    args.phase = "typed_parameters_unqualified"
    fixture.vsctl("set", "Port", "owp-a", "other_config:rstp-port-priority=17")
    before = fence(settled_bridge(fixture))
    # The original cost command never promotes normalized or missing v2 fields.
    sample_ports(fixture, module, before, original, costs, None, diagnose=args.variant == "sanitized")
    before = fence(settled_bridge(fixture))
    sample_ports(fixture, module, before, original, costs, {"PORT_PARAMETERS_UNQUALIFIED"},
                 diagnose=args.variant == "sanitized", parameters=expected)
    cases.append({"name": "typed_parameters_unqualified"})


def run_fixture(args, module, cases):
    with module.Fixture(args.build, args.source, decoder=str(args.decoder)) as fixture:
        if args.mode == "default-denial":
            args.phase = "default-command-registration"
            fixture.attest()
            for command, params in (("ovs-webui/stp-witness-v1", [fixture.bridge_uuid, os.urandom(32).hex()]),
                                    (COMMAND, [fixture.bridge_uuid, str(uuid.uuid4()), os.urandom(32).hex()]),
                                    (PARAMETER_COMMAND, [fixture.bridge_uuid, str(uuid.uuid4()), os.urandom(32).hex()])):
                expect_unregistered(fixture, module, command, params)
            cases.append({"name": "default_build_exposes_neither_optional_witness"})
            args.phase = "fixture-cleanup"
            return
        prepare_rstp_ports(fixture)
        incarnations = {}
        previous_proofs = {}

        def capture(label, configured, installed, expected_denial=None, *, retire_previous=False):
            args.phase = label
            args.checkpoint = "bridge-witness"
            witness = settled_bridge(fixture)
            require(set(witness["native"]) == {"stp", "rstp"} and "port" not in witness,
                    "legacy Bridge ABI changed unexpectedly")
            args.checkpoint = "independent-ovsdb-and-link"
            targets = {name: tuple_for(fixture, module, name) for name in PORTS}
            require(targets["owp-a"][1] == str(configured) and targets["owp-b"][1] == str(COST_SIBLING),
                    "disposable Port table did not contain the exact fixture configuration")
            args.checkpoint = "independent-installed-cost"
            costs = installed_costs(fixture, module)
            require(costs == {"owp-a": installed, "owp-b": COST_SIBLING}, "local installed RSTP costs differed")
            initial = dict(incarnations)
            case = {"name": label, "legacy_bridge_witness": "known", "configured_path_cost": configured,
                    "installed_path_cost": installed, "sibling_installed_path_cost": costs["owp-b"],
                    "read_window_retries": 0}
            if args.mode == "port-witness":
                args.checkpoint = "port-witness-overlap"
                observed, retries, current_fence, proofs, diagnostics = sample_ports(
                    fixture, module, fence(witness), targets, costs, expected_denial,
                    diagnose=args.variant == "sanitized",
                )
                case["read_window_retries"] = retries
                if retire_previous:
                    args.checkpoint = "retired-port-proofs"
                    case["stale_port_proofs_rejected"] = reject_retired_port_proofs(
                        previous_proofs, current_fence, targets, costs,
                    )
                    case["sibling_runtime_id_rotated"] = observed["owp-b"] != initial["owp-b"]
                elif initial:
                    args.checkpoint = "port-runtime-incarnations"
                    require_same_incarnation("owp-b", observed, initial, diagnostics)
                    if not expected_denial and label != "same_name_replacement" and "owp-a" in initial:
                        require_same_incarnation("owp-a", observed, initial, diagnostics)
                incarnations.clear()
                incarnations.update(observed)
                previous_proofs.clear()
                previous_proofs.update(proofs)
            cases.append(case)
            args.checkpoint = "fixture-contract"
            return targets

        baseline = capture("explicit_installed_cost_baseline", COST_BEFORE, COST_BEFORE)
        args.phase = "independent-command-registration"
        if args.mode in {"legacy-only", "v1-gap"}:
            for command in (COMMAND, PARAMETER_COMMAND):
                expect_unregistered(fixture, module, command,
                                    [fixture.bridge_uuid, baseline["owp-a"][0]["ovs_uuid"], os.urandom(32).hex()])
            cases.append({"name": "bridge_witness_available_and_port_witness_unregistered"})
        if args.mode == "legacy-only":
            args.phase = "fixture-cleanup"
            return
        if args.mode == "port-witness":
            denied = port_reply(fixture, module, baseline["owp-a"][0]["ovs_uuid"], str(uuid.uuid4()))
            require(denied["state"] == "withheld" and denied["reason"] == "BRIDGE_NOT_CONFIGURED",
                    "witness accepted a Port through a different Bridge")
            cases.append({"name": "wrong_bridge_identity_withheld"})
        fixture.vsctl("set", "Port", "owp-a", "other_config:rstp-path-cost=" + str(COST_AFTER))
        changed = capture("explicit_cost_set_preserves_target_and_sibling", COST_AFTER, COST_AFTER)
        require(changed["owp-a"][0] == baseline["owp-a"][0], "cost change replaced the target")
        fixture.vsctl("set", "Port", "owp-a", "other_config:rstp-path-cost=" + str(COST_BEFORE))
        capture("explicit_cost_restoration", COST_BEFORE, COST_BEFORE)
        fixture.vsctl("set", "Port", "owp-a", "other_config:rstp-path-cost=0")
        capture("legacy_accepts_graph_despite_ignored_invalid_port_setter", 0, COST_BEFORE, UNAPPLIED,
                retire_previous=True)
        fixture.vsctl("set", "Port", "owp-a", "other_config:rstp-path-cost=" + str(COST_BEFORE))
        capture("recovered_explicit_cost", COST_BEFORE, COST_BEFORE, retire_previous=True)

        original = baseline["owp-a"][0]
        args.phase = "nonparticipating_port_with_same_ovsdb_identity"
        fixture.vsctl("set", "Port", "owp-a", "other_config:rstp-enable=false")
        settled_bridge(fixture)
        require(tuple_for(fixture, module, "owp-a")[0] == original, "disabling participation replaced the target")
        require(installed_costs(fixture, module, {"owp-b"}) == {"owp-b": COST_SIBLING}, "disabled Port still participates")
        if args.mode == "port-witness":
            denied = port_reply(fixture, module, original["ovs_uuid"])
            require(denied["state"] == "withheld" and denied["reason"] in NONPARTICIPATING,
                    "nonparticipating Port returned write evidence")
            # Restoring RSTP may allocate a fresh native engine object. The
            # immutable OVSDB tuple is preserved but the old lease is invalid.
            old_runtime = incarnations.pop("owp-a")
        cases.append({"name": "nonparticipating_port_with_same_ovsdb_identity"})
        fixture.vsctl("remove", "Port", "owp-a", "other_config", "rstp-enable")
        capture("restored_participation", COST_BEFORE, COST_BEFORE)
        if args.mode == "port-witness":
            require(incarnations["owp-a"] != old_runtime, "new native RSTP object reused disabled runtime identity")

        original_runtime = incarnations.get("owp-a")
        args.phase = "same_name_replacement"
        fixture.vsctl("del-port", BRIDGE, "owp-a")
        fixture.vsctl("add-port", BRIDGE, "owp-a", "--", "set", "Interface", "owp-a", "type=system", "--",
                      "set", "Port", "owp-a", "other_config:rstp-path-cost=" + str(COST_BEFORE))
        replacement = capture("same_name_replacement", COST_BEFORE, COST_BEFORE)["owp-a"][0]
        require(replacement["ovs_uuid"] != original["ovs_uuid"] and replacement["interface_uuid"] != original["interface_uuid"],
                "fixture replacement did not get a new OVSDB Port and Interface identity")
        if args.mode == "port-witness":
            require(incarnations["owp-a"] != original_runtime, "same-name replacement reused the Port runtime identity")
            denied = port_reply(fixture, module, original["ovs_uuid"])
            require(denied["state"] == "withheld" and denied["reason"] in GONE, "retired Port identity was accepted")
        cases[-1]["old_port_identity_replaced"] = True
        if args.mode == "port-witness":
            qualify_installed_parameters(args, fixture, module, cases)
        args.phase = "fixture-cleanup"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", type=Path, required=True, help="archived project tree used for this build")
    parser.add_argument("--source", type=Path, required=True, help="pinned OVS source tree")
    parser.add_argument("--build", type=Path, required=True, help="isolated enabled/sanitized OVS build directory")
    parser.add_argument("--manifest", type=Path, required=True)
    parser.add_argument("--manifest-sha256", required=True)
    parser.add_argument("--version", choices=("3.3.9",), required=True)
    parser.add_argument("--variant", choices=MODES, required=True)
    parser.add_argument("--build-commit", required=True)
    parser.add_argument("--mode", choices=("v1-gap", "default-denial", "legacy-only", "port-witness"), required=True)
    parser.add_argument("--decoder", type=Path, required=True)
    parser.add_argument("--report", type=Path, required=True, help="new file outside the native fixture")
    args = parser.parse_args()
    for option in ("repo", "source", "build", "manifest", "decoder", "report"):
        value = getattr(args, option)
        if value is not None:
            setattr(args, option, value.resolve())
    require(__debug__ and sys.platform == "linux" and os.geteuid() == 0
            and os.environ.get("GITHUB_ACTIONS") == "true"
            and os.environ.get("RUNNER_ENVIRONMENT") == "github-hosted"
            and os.environ.get("GITHUB_EVENT_NAME") in {"workflow_dispatch", "pull_request"}
            and os.environ.get("OVS_RSTP_PORT_QUALIFICATION") == "1",
            "native qualification requires an opted-in disposable Linux runner")
    require(platform.machine() in {"x86_64", "aarch64"}, "native amd64 or arm64 runner required")
    require(os.stat("/proc/self/ns/net").st_ino != os.stat("/proc/1/ns/net").st_ino,
            "outer disposable network namespace required")
    require(args.mode == MODES[args.variant][0], "qualification mode does not correspond to the build")
    require(not args.report.exists(), "report path already exists")
    cases = []
    args.phase = "build-provenance"
    args.checkpoint = "fixture-contract"
    try:
        approved_build(args)
        args.phase = "reviewed-isolation-fixture"
        module = load_fixture(args.repo, args.version)
        args.phase = "fixture-setup"
        run_fixture(args, module, cases)
    except Exception as error:
        # The full fixture trace contains private socket paths and UUIDs. Keep
        # it in the ephemeral runner and publish only fixed identifiers.
        failure = {"phase": args.phase, "checkpoint": args.checkpoint, "type": type(error).__name__}
        if isinstance(error, QualificationError) and str(error) in REPORTABLE_CHECKS:
            failure["assertion"] = str(error)
            if error.withheld_reason in PUBLIC_WITHHELD_REASONS:
                failure["withheld_reason"] = error.withheld_reason
            if error.binding_diagnostic is not None:
                failure["binding_diagnostic"] = error.binding_diagnostic
        write_report(args, "failed", cases, failure)
        raise
    result = {
        "v1-gap": "blocked-port-runtime-evidence",
        "legacy-only": "only-bridge-witness-enabled",
        "port-witness": "port-witness-contract-qualified",
        "default-denial": "no-optional-witness-on-default-build",
    }[args.mode]
    write_report(args, result, cases)


def write_report(args, result, cases, failure=None):
    data = {
        "result": result, "version": args.version, "variant": args.variant, "architecture": platform.machine(),
        "build_commit": args.build_commit, "cases": cases, "manager_write_admission": False,
    }
    if failure:
        data["failure"] = failure
    with args.report.open("x", encoding="utf-8") as report:
        json.dump(data, report, indent=2)
        report.write("\n")


if __name__ == "__main__":
    try:
        main()
    except (QualificationError, OSError, KeyError, ValueError) as error:
        print(f"Port qualification failed: {error}", file=sys.stderr)
        sys.exit(1)
