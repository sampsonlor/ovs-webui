"""Exercise the reviewed Noble OVS daemon handoff in a disposable network namespace."""

import argparse
from contextlib import ExitStack, contextmanager
import ctypes
import json
import os
from pathlib import Path
import re
import secrets
import signal
import socket
import stat
import struct
import subprocess
import sys
import tempfile
import time

from noble_ovs_conversion_rehearsal import (
    MARKER_KEY, MAX_DB, MAX_MEMBER, MAX_REPLY, PREFIXES, UUID, checksum, fetch_tool_libraries, json_bytes, read_regular,
    recover_sealed, run_tool, stage_inputs, stage_tool_libraries, tool_libraries, transaction, write_new,
)
from noble_ovs_transition_inputs import NATIVE_MACHINE, REVIEWED_SNAPSHOT, require, require_native_host


DAEMON_NAMES = ("ovsdb-server", "ovs-vswitchd")
BRIDGE, IN, OUT = "noble-ci", "noble-in", "noble-out"
FRAME = "02000000000202000000000108060001080006040001020000000001c0000201000000000000c0000202"
DAEMON_VERSIONS = {"prior": "3.3.0", "candidate": "3.3.9"}
PR_SET_PDEATHSIG = 1
SCOPED_COLUMNS = {
    "Open_vSwitch": ("_uuid", "bridges", "external_ids"),
    "Bridge": ("_uuid", "name", "datapath_type", "ports", "flow_tables"),
    "Port": ("_uuid", "name", "interfaces"),
    "Interface": ("_uuid", "name", "type", "ofport_request"),
    "Flow_Table": ("_uuid", "prefixes"),
}


def environment(root, run):
    return {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C", "HOME": str(root), "TMPDIR": str(root),
            "LD_LIBRARY_PATH": str(root / "lib"), "OVS_RUNDIR": str(run), "OVS_LOGDIR": str(run), "OVS_DBDIR": str(root)}


def verify_private_network_namespace(pid1_fd):
    require(pid1_fd >= 3, "fixture requires an inherited PID 1 network namespace handle")
    try:
        initial = os.fstat(pid1_fd)
        current = os.stat("/proc/self/ns/net")
        require(initial.st_dev == current.st_dev and os.readlink(f"/proc/self/fd/{pid1_fd}") == f"net:[{initial.st_ino}]",
                "fixture received an invalid PID 1 network namespace handle")
        require(not os.path.samestat(initial, current), "fixture requires a private network namespace distinct from PID 1")
    finally:
        os.close(pid1_fd)


def native_command(root, run, runtime, name, *args):
    executable = runtime[name]["path"]
    result = subprocess.run([str(executable), *map(str, args)], cwd=root, env=environment(root, run), stdin=subprocess.DEVNULL,
                            capture_output=True, timeout=12, check=False)
    require(result.returncode == 0 and len(result.stdout) <= MAX_REPLY, f"fixture {name} command failed with status {result.returncode}")
    return result.stdout.decode("utf-8").strip()


def before_exec(parent):
    # A parent crash must not outlive the private daemons. There are no daemon
    # monitor or detach flags, and the foreground driver has no Python threads.
    if ctypes.CDLL(None).prctl(PR_SET_PDEATHSIG, signal.SIGKILL, 0, 0, 0) != 0 or os.getppid() != parent:
        os._exit(127)


def stop_child(child):
    if child.poll() is not None:
        return False
    child.terminate()
    try:
        return child.wait(timeout=4) in (0, -signal.SIGTERM)
    except subprocess.TimeoutExpired:
        child.kill()
        child.wait(timeout=4)
        return False


def alive(children):
    for name, (process, _, _) in children.items():
        status = process.poll()
        require(status is None, f"fixture {name} exited with status {status}")


def wait_for(predicate, children, message, timeout=8):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        alive(children)
        if predicate():
            return
        time.sleep(0.1)
    raise RuntimeError(message)


def connect_peer(path, process):
    info = path.lstat()
    require(stat.S_ISSOCK(info.st_mode) and info.st_uid == os.geteuid(), "unexpected fixture socket owner or type")
    connection = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    try:
        connection.settimeout(3)
        connection.connect(str(path))
        peer = connection.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, struct.calcsize("3i"))
        pid, uid, gid = struct.unpack("3i", peer)
        require((pid, uid, gid) == (process.pid, os.geteuid(), os.getegid()) and process.poll() is None,
                "fixture socket peer does not match its live daemon")
    except BaseException:
        connection.close()
        raise
    return connection


def process_identity(process, argv, executable, run, pidfile):
    proc = Path("/proc") / str(process.pid)
    number = read_regular(run / pidfile, 16).strip()
    require(number == str(process.pid).encode("ascii") and process.poll() is None, "fixture PID file does not match its live daemon")
    args = (proc / "cmdline").read_bytes()
    require(args == b"\0".join(os.fsencode(arg) for arg in argv) + b"\0" and
            os.path.samefile(proc / "ns/net", "/proc/self/ns/net"), "fixture daemon arguments or namespace differ")
    identity = (proc / "stat").read_bytes().rpartition(b")")[2].split()
    require(len(identity) > 19 and identity[0] not in (b"Z", b"X") and identity[1] == str(os.getpid()).encode("ascii") and
            identity[19].isdigit(), "fixture daemon start identity differs")
    with (proc / "exe").open("rb") as running:
        info = os.fstat(running.fileno())
        require(os.path.samestat(info, executable["path"].stat()) and 0 < info.st_size <= MAX_MEMBER, "fixture daemon executable changed")
        data = running.read(MAX_MEMBER + 1)
        require(len(data) == info.st_size and checksum(data) == executable["sha256"], "fixture daemon executable digest differs")
    require(process.poll() is None, "fixture daemon exited during identity check")
    return {"pid": process.pid, "start_ticks": int(identity[19]), "sha256": executable["sha256"]}


@contextmanager
def running_pair(root, runtime, database, phase):
    run = root / (phase + "-run")
    run.mkdir(mode=0o700)
    db, switch = ("ovsdb-server", "ovs-vswitchd")
    commands = {
        db: (str(database), f"--remote=punix:{run / 'db.sock'}", f"--unixctl={run / 'db.ctl'}", f"--pidfile={run / 'db.pid'}", "--no-chdir"),
        switch: (f"unix:{run / 'db.sock'}", "--enable-dummy", f"--unixctl={run / 'switch.ctl'}", f"--pidfile={run / 'switch.pid'}", "--no-chdir"),
    }
    children = {}
    stopped = []
    parent = os.getpid()

    def terminate(process):
        stopped.append(stop_child(process))

    with ExitStack() as cleanup:
        for name, socket_name in ((db, "db.sock"), (switch, "switch.ctl")):
            executable = runtime[name]
            argv = (str(executable["path"]), *commands[name])
            process = subprocess.Popen(argv, cwd=root, env=environment(root, run), stdin=subprocess.DEVNULL,
                                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, preexec_fn=lambda: before_exec(parent))
            cleanup.callback(terminate, process)
            children[name] = process, argv, executable
            wait_for((run / socket_name).is_socket, children, f"fixture {name} socket did not become ready")
            with connect_peer(run / socket_name, process):
                pass
        yield run, children
    require(stopped == [True, True], "fixture daemon shutdown was interrupted or required force")


def ovsdb_rpc(path, process, method, params, *, observe_reply=None):
    request_id = "fixture"
    message = json.dumps({"method": method, "params": params, "id": request_id}, separators=(",", ":")).encode("ascii")
    with connect_peer(path, process) as connection:
        connection.sendall(message)
        deadline, incoming = time.monotonic() + 3, bytearray()
        while len(incoming) < MAX_REPLY and time.monotonic() < deadline:
            connection.settimeout(max(0.001, deadline - time.monotonic()))
            chunk = connection.recv(min(8192, MAX_REPLY - len(incoming)))
            if not chunk:
                break
            incoming.extend(chunk)
            try:
                reply = json.loads(incoming)
            except (UnicodeError, ValueError):
                continue
            require(isinstance(reply, dict) and reply.get("id") == request_id and reply.get("error") is None and
                    "result" in reply, "fixture OVSDB RPC response differs")
            if observe_reply is not None:
                observe_reply(bytes(incoming))
            return reply["result"]
    raise RuntimeError("fixture OVSDB response was incomplete or exceeded its bound")


def rows(rpc):
    operations = [{"op": "select", "table": table, "where": [], "columns": list(columns)} for table, columns in SCOPED_COLUMNS.items()]
    result = rpc("transact", ["Open_vSwitch", *operations])
    require(isinstance(result, list) and len(result) == len(operations) and
            all(isinstance(row, dict) and isinstance(row.get("rows"), list) for row in result),
            "fixture OVSDB rows not available")
    observed = {table: sorted(response["rows"], key=lambda row: row["_uuid"][1]) for table, response in zip(SCOPED_COLUMNS, result)}
    require(all(isinstance(row["_uuid"], list) and len(row["_uuid"]) == 2 and row["_uuid"][0] == "uuid" and UUID.fullmatch(row["_uuid"][1])
                for selected in observed.values() for row in selected), "fixture OVSDB row identity differs")
    return observed


def seed_topology(call, rpc, run, marker):
    call("ovs-vsctl", "--timeout=5", f"--db=unix:{run / 'db.sock'}",
         "add-br", BRIDGE, "--", "set", "Bridge", BRIDGE, "datapath_type=dummy", "--",
         "add-port", BRIDGE, IN, "--", "set", "Interface", IN, "type=dummy", "ofport_request=1", "--",
         "add-port", BRIDGE, OUT, "--", "set", "Interface", OUT, "type=dummy", "ofport_request=2", "--",
         "set", "Open_vSwitch", ".", f"external_ids:{MARKER_KEY}={marker}")
    [bridge] = rows(rpc)["Bridge"]
    result = rpc("transact", ["Open_vSwitch",
        {"op": "insert", "table": "Flow_Table", "uuid-name": "prefixes", "row": {"prefixes": ["set", list(PREFIXES[:3])]}},
        {"op": "update", "table": "Bridge", "where": [["_uuid", "==", bridge["_uuid"]]],
         "row": {"flow_tables": ["map", [[0, ["named-uuid", "prefixes"]]]]}},
    ])
    require(isinstance(result, list) and len(result) == 2 and isinstance(result[0], dict) and
            "uuid" in result[0] and result[1] == {"count": 1},
            "fixture scoped Flow_Table could not be initialized")


def observe_pair(root, slot, database, phase, marker, *, seed=False, prefix_capacity, record_schema=None):
    runtime = slot["runtime"]
    with running_pair(root, runtime, database, phase) as (run, children):
        def call(name, *args):
            return native_command(root, run, runtime, name, *args)

        def rpc(method, params):
            return ovsdb_rpc(run / "db.sock", children["ovsdb-server"][0], method, params)

        if seed:
            seed_topology(call, rpc, run, marker)
        sockets = {"db.sock": "ovsdb-server", "db.ctl": "ovsdb-server", "switch.ctl": "ovs-vswitchd", f"{BRIDGE}.mgmt": "ovs-vswitchd"}
        for socket_name, name in sockets.items():
            path = run / socket_name
            wait_for(path.is_socket, children, "fixture is missing a required private socket")
            with connect_peer(path, children[name][0]):
                pass
        def record_schema_reply(wire):
            record_schema(phase, wire)

        schema = ovsdb_rpc(run / "db.sock", children["ovsdb-server"][0], "get_schema", ["Open_vSwitch"],
                           observe_reply=record_schema_reply if record_schema is not None else None)
        require((schema["name"], schema["version"], schema["tables"]["Flow_Table"]["columns"]["prefixes"]["type"]["max"]) ==
                ("Open_vSwitch", slot["identity"]["version"], prefix_capacity), "live OVSDB schema differs from reviewed schema")
        observed = rows(rpc)
        [root_row], [bridge], [flow] = (observed[table] for table in ("Open_vSwitch", "Bridge", "Flow_Table"))
        require(root_row["external_ids"][0] == "map" and dict(root_row["external_ids"][1]).get(MARKER_KEY) == marker and
                bridge["name"] == BRIDGE and bridge["datapath_type"] == "dummy" and
                all({row["name"] for row in observed[table]} == {BRIDGE, IN, OUT} for table in ("Port", "Interface")),
                "live OVS configuration is outside the exact fixture")
        require(flow["prefixes"][0] == "set" and sorted(flow["prefixes"][1]) == sorted(PREFIXES[:prefix_capacity]),
                "live OVSDB prefix values differ")
        for interface, number in ((IN, "1"), (OUT, "2")):
            wait_for(lambda: call("ovs-vsctl", "--timeout=5", f"--db=unix:{run / 'db.sock'}", "get", "Interface", interface, "ofport") == number,
                     children, "fixture ports did not come up on the reviewed ofports")
        management = f"unix:{run / (BRIDGE + '.mgmt')}"
        call("ovs-ofctl", "add-flow", management, "priority=100,in_port=1,actions=output:2")

        def packets():
            received = re.search(r"\btx pkts=(\d+)", call("ovs-ofctl", "dump-ports", management, "2"))
            require(received, "fixture output port counter is unavailable")
            return int(received[1])

        before = packets()
        call("ovs-appctl", "-t", run / "switch.ctl", "netdev-dummy/receive", IN, FRAME)
        wait_for(lambda: packets() > before, children, "fixture dummy frame did not reach output port", timeout=5)
        forwarding = packets()
        require(forwarding > before, "fixture forwarding counter changed unexpectedly")
        pids = {name: process_identity(*children[name], run, pidfile) for name, pidfile in zip(DAEMON_NAMES, ("db.pid", "switch.pid"))}
        return {"rows": observed, "processes": pids, "schema": schema["version"], "forwarding": {"before": before, "after": forwarding}}


def database_schema(root, slot, database):
    for command, key in (("db-name", "name"), ("db-version", "version"), ("db-cksum", "ovsdb_cksum")):
        require(run_tool(root, slot["tool"], command, database) == slot["identity"][key], "closed fixture DB schema differs")


def prepare_handoff(root, slots, marker, observe=observe_pair):
    prior, candidate = slots["prior"], slots["candidate"]
    original, converted, restored = (root / path for path in ("original.db", "converted.db", "restored.db"))
    require(not any(os.path.lexists(path) for path in (original, converted, restored, root / "seal")), "fixture handoff paths must be new")
    run_tool(root, prior["tool"], "create", original, prior["schema"])
    database_schema(root, prior, original)
    before = observe(root, prior, original, "prior", marker, seed=True, prefix_capacity=3)
    database_schema(root, prior, original)
    old_bytes = read_regular(original, MAX_DB)
    sealed = {"database_sha256": checksum(old_bytes), "schema_sha256": prior["identity"]["sha256"], "marker": marker}
    seal = root / "seal"
    seal.mkdir(mode=0o700)
    write_new(seal / "old.db", old_bytes, 0o400)
    write_new(seal / "schema", read_regular(prior["schema"], MAX_MEMBER), 0o400)
    write_new(seal / "manifest.json", json_bytes(sealed), 0o400)

    recover_sealed(seal, sealed, converted)
    run_tool(root, candidate["tool"], "convert", converted, candidate["schema"])
    database_schema(root, candidate, converted)
    [flow] = before["rows"]["Flow_Table"]

    def target_tool(*args):
        return run_tool(root, candidate["tool"], *args)

    update = transaction(target_tool, "transact", converted, [{"op": "update", "table": "Flow_Table",
        "where": [["_uuid", "==", flow["_uuid"]]], "row": {"prefixes": ["set", list(PREFIXES)]}}])
    require(update == [{"count": 1}], "fixture candidate-only database update affected the wrong rows")
    after = observe(root, candidate, converted, "candidate", marker, prefix_capacity=4)
    require({key: value for key, value in after["rows"].items() if key != "Flow_Table"} ==
            {key: value for key, value in before["rows"].items() if key != "Flow_Table"} and
            [row["_uuid"] for row in after["rows"]["Flow_Table"]] == [flow["_uuid"]], "candidate did not keep fixture configuration and identities")
    require(read_regular(original, MAX_DB) == old_bytes, "original fixture database changed during candidate run")
    database_schema(root, candidate, converted)
    candidate_checksum = checksum(read_regular(converted, MAX_DB))
    require(candidate_checksum != sealed["database_sha256"], "fixture candidate database did not change")
    return {"seal": sealed, "candidate_database_sha256": candidate_checksum,
            "phases": {"prior": before, "candidate": after}}


def restore_handoff(root, runtime_root, prior, pending, observe=observe_pair):
    original, converted, restored = (root / path for path in ("original.db", "converted.db", "restored.db"))
    sealed, before = pending["seal"], pending["phases"]["prior"]
    require(checksum(read_regular(converted, MAX_DB)) == pending["candidate_database_sha256"],
            "stopped candidate database differs from the rollback record")
    old_bytes = read_regular(original, MAX_DB)
    require(checksum(old_bytes) == sealed["database_sha256"] and sealed["schema_sha256"] == prior["identity"]["sha256"],
            "stopped original database or reviewed schema differs from the rollback record")
    seal = root / "seal"
    recover_sealed(seal, sealed, restored)
    require(read_regular(restored, MAX_DB) == old_bytes, "restored fixture bytes differ before starting prior daemons")
    database_schema(runtime_root, prior, restored)
    recovered = observe(runtime_root, prior, restored, "restored", sealed["marker"], prefix_capacity=3)
    require(recovered["rows"] == before["rows"] and read_regular(original, MAX_DB) == old_bytes,
            "restored fixture configuration differs from the prior pair")
    return recovered


def handoff(root, slots, marker, observe=observe_pair):
    pending = prepare_handoff(root, slots, marker, observe)
    recovered = restore_handoff(root, root, slots["prior"], pending, observe)
    phases = {**pending["phases"], "restored": recovered}
    process_ids = {(row["pid"], row["start_ticks"]) for phase in phases.values() for row in phase["processes"].values()}
    require(len(process_ids) == 6, "fixture process restarts were not independently observed")
    return {"scope": "isolated-native-ovs-process-restart-handoff", "sealed_database_sha256": pending["seal"]["database_sha256"],
            "candidate_database_sha256": pending["candidate_database_sha256"], "original_bytes_restored_before_start": True,
            "guest_reboot_observed": False,
            "phases": {name: {key: value for key, value in phase.items() if key != "rows"} for name, phase in phases.items()}}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    modes = parser.add_subparsers(dest="mode", required=True)
    prepare = modes.add_parser("prepare-libraries", help="fetch reviewed packages without executing or installing them")
    prepare.add_argument("--arch", choices=NATIVE_MACHINE, required=True)
    prepare.add_argument("--output", type=Path, required=True)
    run = modes.add_parser("run", help="use previously acquired files inside the private network namespace")
    run.add_argument("--arch", choices=NATIVE_MACHINE, required=True)
    run.add_argument("--inputs", type=Path, required=True)
    run.add_argument("--libraries", type=Path, required=True)
    run.add_argument("--manifest-sha256", required=True)
    run.add_argument("--pid1-netns-fd", type=int, required=True, help="inherited handle opened before dropping privileges")
    run.add_argument("--observed-schemas", type=Path, help="private scratch directory for the three fixture schemas")
    args = parser.parse_args()
    require_native_host(args.arch)
    os.umask(0o077)
    if args.mode == "prepare-libraries":
        destination = args.output.absolute()
        parent = destination.parent
        require(parent.resolve(strict=True) == parent and parent.stat().st_uid == os.geteuid() and
                stat.S_IMODE(parent.stat().st_mode) == 0o700, "library output needs a private owned parent")
        destination.mkdir(mode=0o700)
        fetch_tool_libraries(destination, args.arch, tool_libraries(args.arch, True))
        return
    verify_private_network_namespace(args.pid1_netns_fd)
    require(re.fullmatch(r"[a-f0-9]{64}", args.manifest_sha256), "exact signed-input manifest digest required")
    with tempfile.TemporaryDirectory(prefix="noble-ovs-", dir="/tmp") as directory:
        root = Path(directory)
        slots = stage_inputs(args.inputs.absolute(), args.manifest_sha256, root, args.arch, daemons=True)
        libraries = stage_tool_libraries(root, args.arch, daemons=True, source=args.libraries.absolute())
        for slot, version in DAEMON_VERSIONS.items():
            for name in DAEMON_NAMES:
                staged = slots[slot]["runtime"]
                lines = native_command(root, root, staged, name, "--version").splitlines()
                require(lines and lines[0] == f"{name} (Open vSwitch) {version}", "fixture daemon did not load the reviewed version")
        observe = observe_pair
        if args.observed_schemas is not None:
            destination = args.observed_schemas.absolute()
            info = destination.lstat()
            require(destination.resolve(strict=True) == destination and stat.S_ISDIR(info.st_mode) and
                    info.st_uid == os.geteuid() and stat.S_IMODE(info.st_mode) == 0o700,
                    "fixture schema output requires a private owned directory")

            def record_schema(phase, wire):
                require(phase in ("prior", "candidate", "restored"), "fixture schema phase differs")
                write_new(destination / (phase + ".json"), wire, 0o400)

            def observe(*positional, **keywords):
                return observe_pair(*positional, **keywords, record_schema=record_schema)

        report = handoff(root, slots, secrets.token_hex(16), observe)
    sys.stdout.buffer.write(json_bytes({**report, "architecture": args.arch, "snapshot": REVIEWED_SNAPSHOT,
                                       "input_manifest_sha256": args.manifest_sha256, "runtime_libraries": libraries,
                                       "private_namespace_verified": True,
                                       "daemon_versions": {**DAEMON_VERSIONS, "restored": DAEMON_VERSIONS["prior"]}}))


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, KeyError, TypeError, subprocess.SubprocessError) as error:
        print(f"Noble OVS process handoff unavailable ({type(error).__name__})", file=sys.stderr)
        if isinstance(error, RuntimeError):
            print(str(error), file=sys.stderr)
        sys.exit(1)
