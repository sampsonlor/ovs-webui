#!/usr/bin/env python3
"""Qualify the optional OVS 3.3.9 slot witness in one unshared network namespace."""

import argparse
from contextlib import ExitStack
import hashlib
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import stat
import struct
import subprocess
import tempfile
import time

COMMAND = "ovs-webui/flow-slot-v1"
BRIDGE = "br-flow-slot"
DPID = "0277685511223353"
COOKIE = "0x4f56535745420035"
WRONG_COOKIE = "0x4f56535745420036"
WRONG_UUID = "00000000-0000-4000-8000-000000000001"
SELECTOR = {"table": 231, "priority": 400, "ipv4_destination": "198.51.100.42/32"}
RULE = dict(cookie=COOKIE, action="drop", hard_timeout=0, idle_timeout=0,
            flags=0, importance=0)
TOOLS = {
    "ovs-vswitchd": "vswitchd/ovs-vswitchd",
    "ovsdb-server": "ovsdb/ovsdb-server",
    "ovsdb-tool": "ovsdb/ovsdb-tool",
    "ovs-vsctl": "utilities/ovs-vsctl",
    "ovs-ofctl": "utilities/ovs-ofctl",
}


def require_fixture(machine):
    if not (os.getenv("GITHUB_ACTIONS") == "true"
            and os.getenv("RUNNER_ENVIRONMENT") == "github-hosted"
            and os.getenv("OVS_FLOW_SLOT_QUALIFICATION") == "1"
            and os.getenv("OVS_WITNESS_VERSION") == "3.3.9"
            and machine in {"x86_64", "aarch64"}
            and os.uname().machine == machine
            and os.geteuid() == 0
            and not os.path.samefile("/proc/self/ns/net", "/proc/1/ns/net")):
        raise SystemExit("Flow qualification requires an explicitly opted-in hosted Linux namespace")


def eventually(check, timeout=15):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        result = check()
        if result:
            return result
        time.sleep(0.05)
    raise AssertionError("Private OVS fixture did not converge")


def process_start(pid):
    return Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[19]


def stop(proc):
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=5)


def sha(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


class Fixture:
    def __init__(self, root, paths, cleanup):
        self.root, self.cleanup = root, cleanup
        self.bin = root / "bin"
        self.bin.mkdir(mode=0o700)
        for name, orig in paths.items():
            dest = self.bin / name
            shutil.copyfile(orig, dest)
            dest.chmod(0o700)
        self.env = {
            "PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C",
            "OVS_RUNDIR": str(root), "OVS_LOGDIR": str(root),
            "OVS_DBDIR": str(root), "OVS_SYSCONFDIR": str(root),
        }
        self.db_socket = root / "db.sock"
        self.ctl = root / "switch.ctl"
        self.management = root / (BRIDGE + ".mgmt")

    def run(self, name, *args):
        result = subprocess.run([str(self.bin / name), *args], env=self.env,
                                capture_output=True, text=True, timeout=12)
        if result.returncode:
            raise AssertionError(f"{name} exited {result.returncode}: {result.stderr[-2048:]}")
        return result.stdout.strip()

    def spawn(self, name, *args, **extra):
        log = self.root / f"{name}.log"
        with log.open("ab") as stream:
            proc = subprocess.Popen([str(self.bin / name), *args],
                                    env=dict(self.env, **extra),
                                    stdout=stream, stderr=stream)
        self.cleanup.callback(stop, proc)
        return proc

    def vsctl(self, *args):
        return self.run("ovs-vsctl", "--db=unix:" + str(self.db_socket),
                        "--timeout=5", *args)

    def init(self, schema):
        db = self.root / "conf.db"
        self.run("ovsdb-tool", "create", str(db), str(schema))
        db_server = self.spawn("ovsdb-server", "--no-chdir", "--unixctl=" + str(self.root / "db.ctl"),
                               "--remote=punix:" + str(self.db_socket), str(db))
        self.database = db_server
        self.database_start = process_start(db_server.pid)
        eventually(lambda: self.ready_peer(self.db_socket, db_server, self.database_start, "ovsdb-server"))
        self.vsctl("--no-wait", "init")
        self.vsctl("--no-wait", "add-br", BRIDGE, "--", "set", "Bridge", BRIDGE,
                   "datapath_type=system", "protocols=OpenFlow13",
                   "fail_mode=secure", "other_config:datapath-id=" + DPID)
        self.bridge_uuid = self.vsctl("--no-wait", "get", "Bridge", BRIDGE, "_uuid")
        self.root_uuid = self.vsctl("--no-wait", "get", "Open_vSwitch", ".", "_uuid")

    def restart_switch(self, allowed):
        if hasattr(self, "switch"):
            stop(self.switch)
            self.ctl.unlink(missing_ok=True)
            self.management.unlink(missing_ok=True)
        opts = {} if allowed is None else {"OVS_WEBUI_FLOW_WITNESS_BRIDGE_UUID": allowed}
        self.switch = self.spawn("ovs-vswitchd", "--no-chdir", "--unixctl=" + str(self.ctl),
                                 "unix:" + str(self.db_socket), **opts)
        self.switch_start = process_start(self.switch.pid)
        eventually(lambda: self.ready_peer(self.ctl, self.switch, self.switch_start, "ovs-vswitchd"))
        eventually(lambda: self.ready_peer(self.management, self.switch,
                                           self.switch_start, "ovs-vswitchd"))
        eventually(lambda: self.vsctl("get", "Bridge", BRIDGE, "datapath_id").strip('"') == DPID)

    def check_peer(self, sock, proc, start, binary):
        pid, uid, _ = struct.unpack("3i", sock.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
        assert uid == 0 and pid == proc.pid and proc.poll() is None
        assert process_start(pid) == start
        assert os.path.samefile(f"/proc/{pid}/ns/net", "/proc/self/ns/net")
        assert os.path.samefile(f"/proc/{pid}/exe", self.bin / binary)

    def ready_peer(self, path, proc, start, binary):
        assert proc.poll() is None, "Private process exited before socket became ready"
        try:
            info = path.lstat()
            assert stat.S_ISSOCK(info.st_mode) and info.st_uid == 0
            with socket.socket(socket.AF_UNIX) as sock:
                sock.settimeout(1)
                sock.connect(str(path))
                self.check_peer(sock, proc, start, binary)
            return True
        except (FileNotFoundError, ConnectionRefusedError):
            return False

    def control(self, method, args):
        assert self.ready_peer(self.db_socket, self.database, self.database_start, "ovsdb-server")
        with socket.socket(socket.AF_UNIX) as sock:
            sock.settimeout(2)
            sock.connect(str(self.ctl))
            self.check_peer(sock, self.switch, self.switch_start, "ovs-vswitchd")
            sock.sendall(json.dumps(dict(method=method, params=args, id=1)).encode() + b"\n")
            data = bytearray()
            while len(data) < 16384:
                part = sock.recv(min(4096, 16384 - len(data)))
                assert part, "Incomplete control reply"
                data.extend(part)
                try:
                    reply = json.loads(data)
                except (UnicodeDecodeError, json.JSONDecodeError):
                    continue
                self.check_peer(sock, self.switch, self.switch_start, "ovs-vswitchd")
                assert reply["id"] == 1
                return reply
            raise AssertionError("Control reply exceeds the lab budget")

    def launch_evidence(self):
        peer_sha = sha(Path(f"/proc/{self.switch.pid}/exe"))
        assert peer_sha == sha(self.bin / "ovs-vswitchd")
        return peer_sha

    def witness_identity(self):
        def installed():
            nonce = secrets.token_hex(32)
            response = self.control("ovs-webui/stp-witness-v1", [self.bridge_uuid, nonce])
            assert response["error"] is None
            value = json.loads(response["result"])
            assert value["nonce"] == nonce
            return value if value["state"] == "known" else None
        value = eventually(installed)
        assert value["bridge"]["ovs_uuid"] == self.bridge_uuid
        assert value["database"]["root_uuid"] == self.root_uuid
        return [self.bridge_uuid, value["daemon_instance_id"],
                value["bridge"]["runtime_instance_id"], self.root_uuid, DPID]

    def ofctl(self, command, *args):
        assert self.ready_peer(self.management, self.switch, self.switch_start, "ovs-vswitchd")
        options = ("--read-only", "--no-stats") if command == "dump-flows" else ()
        return self.run("ovs-ofctl", "-O", "OpenFlow13", *options, command,
                        "unix:" + str(self.management), *args)

    def flows(self):
        dump = self.ofctl("dump-flows")
        return sorted(line.strip() for line in dump.splitlines() if "actions=" in line)

    def seed(self, ip, cookie, action, extra_field=""):
        # Test setup only. The switch, DB and target are confined to the fixture.
        match = f"table=231,priority=400,ip,nw_dst={ip}"
        if extra_field:
            match += "," + extra_field
        self.ofctl("add-flow", f"{match},cookie={cookie},actions={action}")
        assert any(cookie in line and ip in line and extra_field in line and "actions=" + action in line
                   for line in self.flows()), "Independent OpenFlow read does not see fixture rule"

    def unchanged(self, check, cases, name):
        before = self.flows()
        check()
        assert self.flows() == before, "A witness request changed native rules: " + name
        cases.append(name)


def qualification(f, mode, cases):
    if mode == "control":
        f.restart_switch(f.bridge_uuid)
        assert COMMAND not in f.control("list-commands", [])["result"]
        cases.append("standard_witness_build_has_no_flow_slot_command")
        return

    for startup, title in [(None, "unset"), ("invalid-uuid", "invalid")]:
        f.restart_switch(startup)
        assert COMMAND not in f.control("list-commands", [])["result"]
        cases.append(title + "_startup_uuid_does_not_register_command")

    f.restart_switch(f.bridge_uuid)
    assert COMMAND in f.control("list-commands", [])["result"]
    identity = f.witness_identity()

    def observed(state, expected, ids=None):
        use = identity if ids is None else ids
        nonce = secrets.token_hex(32)
        result = f.control(COMMAND, [*use, nonce])
        assert result["error"] is None, result["error"]
        value = json.loads(result["result"])
        assert value["schema_version"] == "ovs-webui.flow-slot.v1"
        assert [value[k] for k in ("bridge_uuid", "daemon_instance_id", "bridge_runtime_id",
                                  "ovsdb_root_uuid", "datapath_id")] == use
        assert value["nonce"] == nonce
        assert value["selector"] == SELECTOR, f'Unexpected selector: {value["selector"]!r}'
        assert value["state"] == state, f'Expected slot {state}, observed {value["state"]}'
        assert value["rule"] == expected, f'Unexpected fixed rule projection: {value["rule"]!r}'
        assert re_ascii_integer(value["tables_version"])
        return int(value["tables_version"])

    def denied(ids, nonce=None, reason="FLOW_SOURCE_UNAVAILABLE"):
        reply = f.control(COMMAND, [*ids, nonce if nonce is not None else secrets.token_hex(32)])
        # The pinned OVS unixctl server terminates every nonempty error with LF.
        assert reply["error"] == reason + "\n" and reply.get("result") is None, (
            f"Expected unixctl error {reason}, received {reply['error']!r}"
        )

    f.seed("198.51.100.43", COOKIE, "drop")
    f.unchanged(lambda: observed("empty", None), cases, "exact_empty_with_nearby_drop")
    f.seed("198.51.100.42", COOKIE, "drop", "nw_src=192.0.2.16")
    f.unchanged(lambda: observed("empty", None), cases, "exact_empty_with_more_specific_drop")
    f.seed("198.51.100.42", COOKIE, "drop")

    def present_twice():
        assert observed("present", RULE) == observed("present", RULE)

    f.unchanged(present_twice, cases, "matching_slot_and_stable_visible_version")

    for index, label in enumerate(("bridge", "daemon", "runtime", "ovsdb_root", "datapath")):
        altered = identity.copy()
        altered[index] = WRONG_UUID if index < 4 else "0000000000000001"
        f.unchanged(lambda: denied(altered), cases, label + "_pin_mismatch")
    f.unchanged(lambda: denied(identity, "bad-nonce", "INVALID_FLOW_WITNESS_ARGUMENT"),
                cases, "malformed_nonce")

    f.seed("198.51.100.42", WRONG_COOKIE, "drop")
    f.unchanged(lambda: denied(identity), cases, "exact_slot_cookie_conflict")
    f.seed("198.51.100.42", COOKIE, "LOCAL")
    f.unchanged(lambda: denied(identity), cases, "exact_slot_action_conflict")

    f.restart_switch(f.bridge_uuid)
    new_identity = f.witness_identity()
    assert new_identity[0] == identity[0] and new_identity[3:] == identity[3:]
    assert new_identity[1] != identity[1] and new_identity[2] != identity[2]
    f.unchanged(lambda: denied(identity), cases, "old_daemon_and_runtime_denied_after_restart")
    f.unchanged(lambda: observed("empty", None, new_identity), cases, "new_instance_exact_empty")


def re_ascii_integer(text):
    return isinstance(text, str) and text.isascii() and text.isdecimal() and str(int(text)) == text


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--build", required=True, type=Path)
    parser.add_argument("--source", required=True, type=Path)
    parser.add_argument("--mode", choices=["control", "qualified"], required=True)
    parser.add_argument("--machine", choices=["x86_64", "aarch64"], required=True)
    parser.add_argument("--report", type=Path, required=True)
    args = parser.parse_args()
    require_fixture(args.machine)
    paths = {name: (args.build / relative).resolve(strict=True) for name, relative in TOOLS.items()}
    schema = (args.source / "vswitchd/vswitch.ovsschema").resolve(strict=True)
    report = {"version": "3.3.9", "platform": args.machine, "mode": args.mode, "cases": []}
    report["executable_sha256"] = {name: sha(path) for name, path in paths.items()}
    # This operates only after require_fixture verified the private network namespace.
    subprocess.run(["/usr/sbin/ip", "link", "set", "lo", "up"], check=True, timeout=5)
    try:
        with tempfile.TemporaryDirectory(prefix="ofs-", dir="/tmp") as name, ExitStack() as cleanup:
            f = Fixture(Path(name), paths, cleanup)
            f.init(schema)
            qualification(f, args.mode, report["cases"])
            assert f.launch_evidence() == report["executable_sha256"]["ovs-vswitchd"]
        report["status"] = "pass"
    except BaseException as failure:
        report["status"] = "fail"
        report["error"] = str(failure)[:1024]
        raise
    finally:
        args.report.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
