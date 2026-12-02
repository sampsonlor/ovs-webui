"""Unprivileged APT planner inside the stock transition's verified read-only input mount."""

import json
import os
import re
import stat
import sys
import tempfile
from pathlib import Path

import noble_apt_candidate as apt


MODES = {"setup-prior": "prior", "upgrade": "candidate", "rollback": "prior"}
PRIOR = {"amd64": ("noble-security", "3.3.0-1ubuntu3.2"), "arm64": ("noble", "3.3.0-1ubuntu1")}
PLAN_SCOPE = "isolated-native-noble-stock-apt-transition-plan"
SERVICE_UNITS = ("openvswitch-switch.service", "ovs-record-hostname.service", "ovs-vswitchd.service", "ovsdb-server.service")
TRANSIENT = re.compile(
    rf"(?P<action>Inst|Conf) (?P<name>{apt.NAME})(?::(?P<qualifier>amd64|arm64))?"
    rf"(?: \[(?P<old>{apt.VERSION})\])? \((?P<new>{apt.VERSION}) local-deb \[(?P<arch>amd64|arm64)\]\)"
    r"(?: \[(?P<broken>[a-z0-9.+: -]*)\])?"
)
CHANGE_SUMMARY = {
    "upgrade": ("The following packages will be upgraded:",
                re.compile(r"3 upgraded, 0 newly installed, 0 to remove and [0-9]+ not upgraded\.")),
    "rollback": ("The following packages will be DOWNGRADED:",
                 re.compile(r"0 upgraded, 0 newly installed, 3 downgraded, 0 to remove and [0-9]+ not upgraded\.")),
}


def role_rows(raw, arch, daemon_sha, mode):
    candidate = apt.pinned_rows(raw, arch, daemon_sha)
    if mode == "upgrade":
        return {name: candidate[name] for name in apt.OVS}
    apt.require(mode in ("setup-prior", "rollback"), "unknown stock APT stage")
    claim = json.loads(raw)["slots"]["prior"]
    pocket, version = PRIOR[arch]
    apt.require((claim["pocket"], claim["version"], claim["signer"]) == (pocket, version, apt.SIGNER) and
                set(claim["packages"]) == set(apt.OVS), "signed prior OVS tuple differs")
    prior = {}
    for name, source in claim["packages"].items():
        row = apt.package_row(name, version, arch, "o/openvswitch", pocket, source["Size"], source["SHA256"])
        apt.require((source["Package"], source["Version"], source["Architecture"], source["Filename"]) ==
                    (name, version, arch, row["path"]) and source["control_and_payload_sha256_verified"] is True,
                    "signed prior OVS package identity differs")
        prior[name] = row
    return {**prior, **apt.extra_rows(arch)} if mode == "setup-prior" else prior


def parse_change(raw, arch, rows, paths, *, mode):
    apt.require(0 < len(raw) <= apt.MAX_OUTPUT and b"\x00" not in raw and set(rows) == set(paths) == set(apt.OVS),
                "unexpected native APT upgrade input set")
    intro = {"Reading package lists...", "Building dependency tree...", "Reading state information..."}
    names = set(rows)
    head, expected_summary = CHANGE_SUMMARY[mode]
    expected_old = PRIOR[arch][1] if mode == "upgrade" else apt.TARGET
    unsafe = names | {name + ":" + arch for name in names}
    action_state = dict.fromkeys(names, "Inst")
    installed, notes, listed, suggested = set(), set(), set(), set()
    listings = {head: (names, listed), 'Suggested packages:': (apt.SUGGESTS, suggested)}
    active, summary = None, False
    actions = []
    for line in raw.decode().splitlines():
        if not line:
            continue
        if not summary and line in intro:
            intro.remove(line)
            continue
        if line in listings and not summary:
            active = listings.pop(line)
            continue
        if active is not None and line.startswith("  "):
            allowed, recorded = active
            items = line.split()
            apt.require(len(items) == len(set(items)) and set(items) <= allowed - recorded, "unexpected upgrade summary member")
            recorded.update(items)
            continue
        active = None
        if expected_summary.fullmatch(line):
            apt.require(not summary and listed == names, "unexpected three-package upgrade summary")
            summary = True
            continue
        if not summary and line.startswith("Note, selecting "):
            selected = [name for name in names if line == f"Note, selecting '{name}' instead of '{paths[name]}'"]
            apt.require(len(selected) == 1 and selected[0] not in notes, "unreviewed local upgrade archive")
            notes.add(selected[0])
            continue
        event = TRANSIENT.fullmatch(line)
        apt.require(summary and event is not None, "unknown apt operation during native upgrade")
        op = event.groupdict()
        name, action = op["name"], op["action"]
        apt.require(name in names and action == action_state[name] and op["qualifier"] in (arch, None) and
                    op["arch"] == arch and op["new"] == rows[name]["version"], "unexpected native OVS upgrade member")
        if action == "Inst":
            apt.require(op["old"] == expected_old and set((op["broken"] or "").split()) <= unsafe,
                        "upgrade depends on stale source or an outside package")
            installed.add(name)
        else:
            apt.require(not op["old"] and op["broken"] is None, "upgrade leaves unresolved dependency changes")
        action_state[name] = "Conf" if action == "Inst" else "complete"
        actions.append({"action": action, "package": name, "architecture": arch, "version": op["new"]})
    apt.require(summary and installed == names and set(action_state.values()) == {"complete"}, "native APT change is incomplete")
    return actions

def parse_upgrade(raw, arch, rows, paths):
    return parse_change(raw, arch, rows, paths, mode="upgrade")


def parse_downgrade(raw, arch, rows, paths):
    return parse_change(raw, arch, rows, paths, mode="rollback")


def execute_probe(arch, mode, boot, overlay_sha, daemon_sha):
    apt.guard_probe(arch, boot)
    receipt = apt.MOUNT / apt.STOCK_RECEIPT
    apt.trusted_path(receipt, stat.S_ISREG)
    raw_receipt = apt.read_bounded(receipt, apt.MAX_OUTPUT)
    rows = role_rows(raw_receipt, arch, daemon_sha, mode)
    names = (apt.STOCK_RECEIPT, "noble_apt_candidate.py", Path(__file__).name, *(row["basename"] for row in rows.values()))
    mount = apt.mounted_state(names)
    before, raw = apt.read_status()
    if mode == "setup-prior":
        apt.parse_status(raw, arch, set(rows))
    parser = {"setup-prior": apt.parse_plan, "upgrade": parse_upgrade, "rollback": parse_downgrade}[mode]
    with tempfile.TemporaryDirectory(dir=apt.SCRATCH, prefix="noble-stock-transition-plan-") as directory:
        version, native_sha, actions = apt.simulate(Path(directory), arch, rows, raw, parser=parser,
                                                   allow_downgrade=mode == "rollback")
    apt.require(apt.current_boot() == boot and apt.read_status() == (before, raw) and
                apt.mounted_state(names) == mount, "native planner source state changed")
    action_raw = json.dumps(actions, sort_keys=True, separators=(",", ":")).encode()
    return {"scope": PLAN_SCOPE, "architecture": arch, "direction": mode, "boot_id": boot, "overlay_sha256": overlay_sha,
            "snapshot": apt.SNAPSHOT, "stock_receipt_sha256": apt.STOCK_PINS[arch], "daemon_manifest_sha256": daemon_sha,
            "dpkg_status_sha256": apt.digest(raw), "apt": version, "actions_sha256": apt.digest(action_raw),
            "native_output_sha256": native_sha, "actions": actions,
            "input_sha256": {name: row["sha256"] for name, row in rows.items()}}


if __name__ == "__main__":
    if len(sys.argv) != 6:
        sys.exit("fixed native stock planner arguments required")
    print(json.dumps(execute_probe(*sys.argv[1:]), sort_keys=True))
