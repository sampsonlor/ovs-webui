"""Install and run the private package lifecycle OVS fixture in its marked VM."""

import argparse
import json
import os
from pathlib import Path
import platform
import re
import signal
import stat
import subprocess
import sys
import time


STATE = Path("/var/lib/ovs-webui-package-ci")
RUN = Path("/run/ovs-webui-package-ci/ovs")
DATABASE = STATE / "ovs/conf.db"
SCHEMA = Path("/usr/share/openvswitch/vswitch.ovsschema")
OFFLINE_OVS = STATE / "offline-ovs"
MARKER = Path("/etc/ovs-webui-package-ci.json")
MACHINE_ID = Path("/etc/machine-id")
BOOT_ID = Path("/proc/sys/kernel/random/boot_id")
SCRIPT = STATE / "launcher/tests/packaging/provision_dummy_ovs.py"
UNIT = "ovs-webui-package-ci-ovs.service"
UNIT_PATH = Path("/etc/systemd/system") / UNIT
PATH = "/usr/sbin:/usr/bin:/sbin:/bin"
NONCE = re.compile(r"[a-f0-9]{32}")
PYTHON = re.compile(r"/usr/(?:local/)?bin/python3(?:\.[0-9]{1,2})?")
OVS_ENV = {"PATH": PATH, "LC_ALL": "C", "OVS_RUNDIR": str(RUN),
           "OVS_DBDIR": str(DATABASE.parent), "OVS_LOGDIR": str(RUN)}
TOPOLOGY = ("add-br", "ci-pkg", "--", "set", "Bridge", "ci-pkg", "datapath_type=dummy",
            "--", "add-port", "ci-pkg", "ci-pkg-in", "--", "set", "Interface", "ci-pkg-in", "type=dummy", "ofport_request=1",
            "--", "add-port", "ci-pkg", "ci-pkg-out", "--", "set", "Interface", "ci-pkg-out", "type=dummy", "ofport_request=2")
STAGE_PREFIX = "package fixture stage: "
CATEGORY_PREFIX = "package fixture category: "
SERVICE_STAGES = frozenset({
    "ovs-fixture-service-guard-verified", "ovs-fixture-service-paths-verified", "ovs-fixture-database-prepared",
    "ovs-fixture-db-listening", "ovs-fixture-switch-launched", "ovs-fixture-mgmt-listening",
    "ovs-fixture-flow-installed", "ovs-fixture-config-verified", "ovs-fixture-processes-verified",
    "ovs-fixture-forwarding-verified", "ovs-fixture-ready-published",
})
LOADER_CATEGORIES = frozenset({"fixture-tool-loader-missing-library", "fixture-tool-loader-abi"})
MAX_JOURNAL_LINES = 40
MAX_JOURNAL_BYTES = 256 << 10


def stage(token):
    print(STAGE_PREFIX + token, file=sys.stderr, flush=True)


def report_category(token):
    print(CATEGORY_PREFIX + token, file=sys.stderr, flush=True)


def loader_category(message):
    if re.search(r"error while loading shared libraries: [\w.+-]+: cannot open shared object file", message):
        return "fixture-tool-loader-missing-library"
    if "symbol lookup error:" in message or re.search(r"version [`'][\w.+-]+['`] not found \(required by ", message):
        return "fixture-tool-loader-abi"
    return None


def unit_journal_evidence(raw):
    if len(raw) > MAX_JOURNAL_BYTES:
        return None, None
    lines = raw.splitlines()
    if len(lines) > MAX_JOURNAL_LINES:
        return None, None
    last_stage, category = None, None
    for line in lines:
        try:
            record = json.loads(line)
        except (ValueError, RecursionError):
            continue
        message = record.get("MESSAGE") if isinstance(record, dict) else None
        if not isinstance(message, str) or len(message) > 4096:
            continue
        if message.startswith(STAGE_PREFIX) and message[len(STAGE_PREFIX):] in SERVICE_STAGES:
            last_stage = message[len(STAGE_PREFIX):]
        if message.startswith(CATEGORY_PREFIX) and message[len(CATEGORY_PREFIX):] in LOADER_CATEGORIES:
            category = message[len(CATEGORY_PREFIX):]
        elif known := loader_category(message):
            category = known
        elif "ovsdb-server: failed to create temporary file" in message:
            category = category or "fixture-ovsdb-temporary-storage"
        elif "status=203/EXEC" in message or "Failed at step EXEC" in message:
            category = category or "fixture-unit-exec"
        elif any(token in message for token in ("status=225/NETWORK", "status=226/NAMESPACE",
                                                 "Failed at step NETWORK", "Failed at step NAMESPACE")):
            category = category or "fixture-unit-namespace"
    return last_stage, category


def diagnose_unit_start(fallback):
    # JSON without --all omits oversized fields. The fixed unit, boot, record
    # count, field list and command deadline bound reads of the local journal.
    try:
        journal = command("journalctl", "--boot=0", f"--unit={UNIT}", f"--lines={MAX_JOURNAL_LINES}",
                          "--no-pager", "--output=json", "--output-fields=MESSAGE", check=False, timeout=5)
        last_stage, cause = unit_journal_evidence(journal.stdout) if journal.returncode == 0 else (None, None)
    except (OSError, subprocess.TimeoutExpired):
        last_stage, cause = None, None
    if last_stage:
        stage(last_stage)
    if cause is None:
        try:
            result = command("systemctl", "show", "--property=Result", "--value", UNIT, check=False, timeout=3)
            if result.returncode == 0 and result.stdout.strip() == b"timeout":
                fallback = "fixture-unit-timeout"
        except (OSError, subprocess.TimeoutExpired):
            pass
    report_category(cause or fallback)


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def regular(path, mode=None):
    info = path.lstat()
    return (path.resolve() == path and stat.S_ISREG(info.st_mode) and info.st_uid == info.st_gid == 0 and
            info.st_nlink == 1 and (stat.S_IMODE(info.st_mode) == mode if mode is not None else info.st_mode & 0o022 == 0))


def private_dir(path):
    info = path.lstat()
    return path.resolve() == path and stat.S_ISDIR(info.st_mode) and info.st_uid == info.st_gid == 0 and stat.S_IMODE(info.st_mode) == 0o700


def command(*args, check=True, timeout=20):
    tool = args[0]
    args, env = runtime_command(args)
    result = subprocess.run(args, stdin=subprocess.DEVNULL, capture_output=True, env=env, timeout=timeout)
    if check:
        if result.returncode and tool.startswith("ovs"):
            if cause := loader_category(result.stderr[:4096].decode("utf-8", errors="replace")):
                report_category(cause)
        require(result.returncode == 0, f"{args[0]} failed with status {result.returncode}")
    return result


def runtime_command(args):
    if args[0].startswith("ovs") and os.path.lexists(OFFLINE_OVS):
        import ubuntu_ovs_debs

        return ubuntu_ovs_debs.selected_command(STATE, args, OVS_ENV)
    return args, OVS_ENV


def schema():
    if os.path.lexists(OFFLINE_OVS):
        require(private_dir(OFFLINE_OVS) and private_dir(OFFLINE_OVS / "bin") and private_dir(OFFLINE_OVS / "lib"),
                "untrusted staged offline OVS runtime")
        return OFFLINE_OVS / "vswitch.ovsschema"
    return SCHEMA


def marker_matches(marker, nonce, machine, hostname):
    return bool(NONCE.fullmatch(nonce) and NONCE.fullmatch(machine) and machine != "0" * 32 and
                hostname == "ovs-webui-package-ci-" + nonce[:8] and
                marker == {"nonce": nonce, "machine_id": machine, "purpose": "ovs-webui-package-lifecycle"})


def guard(nonce):
    require(sys.platform == "linux" and os.geteuid() == 0 and os.environ.get("OVS_WEBUI_PACKAGE_VM") == "1",
            "requires explicit opt-in as root inside the disposable Linux VM")
    vm = command("systemd-detect-virt", "--vm", check=False)
    require(vm.returncode == 0 and vm.stdout.strip() in (b"qemu", b"kvm") and
            command("systemd-detect-virt", "--container", check=False).returncode != 0 and
            Path("/proc/1/comm").read_text().strip() == "systemd", "requires the actual QEMU systemd guest")
    require(regular(MARKER, 0o600) and 0 < MARKER.stat().st_size <= 512, "invalid private fixture marker")
    require(marker_matches(json.loads(MARKER.read_bytes()), nonce, MACHINE_ID.read_text().strip(), platform.node()),
            "fixture marker or machine identity differs")
    require(private_dir(STATE) and Path(__file__).resolve() == SCRIPT and regular(SCRIPT, 0o600), "untrusted fixture paths")


def unit_text(interpreter, nonce):
    require(PYTHON.fullmatch(interpreter) and NONCE.fullmatch(nonce), "invalid installed runtime or fixture nonce")
    prefix = f"{interpreter} -I -B {SCRIPT}"
    return f"""[Unit]
Description=Isolated OVS dummy fixture for package qualification
ConditionVirtualization=vm
After=local-fs.target
Before=ovs-mgrd.service ovs-webd.service

[Service]
Type=simple
Environment=OVS_WEBUI_PACKAGE_VM=1
UMask=0077
PrivateNetwork=yes
NoNewPrivileges=yes
# ovsdb-server uses libc tmpfile() for its startup configuration.
PrivateTmp=yes
ProtectHome=yes
ProtectSystem=strict
ReadWritePaths={DATABASE.parent}
RuntimeDirectory=ovs-webui-package-ci
RuntimeDirectoryMode=0700
ExecStart={prefix} serve --nonce {nonce}
ExecStartPost={prefix} ready --nonce {nonce}
TimeoutStartSec=60s
TimeoutStopSec=15s
KillMode=control-group

[Install]
WantedBy=multi-user.target
"""


def install(nonce):
    interpreter = Path(sys.executable).resolve()
    unit = unit_text(str(interpreter), nonce)
    require(regular(interpreter) and regular(schema()), "use an installed root-owned Python and reviewed distro OVS schema")
    require(command("systemctl", "show", "-p", "LoadState", "--value", UNIT, check=False).stdout.strip() == b"not-found" and
            not os.path.lexists(RUN.parent), "fixture unit or runtime already exists")
    stage("ovs-fixture-inputs-verified")
    os.umask(0o077)
    DATABASE.parent.mkdir(mode=0o700)
    fd = os.open(UNIT_PATH, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "w") as file:
        file.write(unit)
        file.flush()
        os.fchmod(file.fileno(), 0o644)
        os.fsync(file.fileno())
    stage("ovs-fixture-unit-prepared")
    command("systemctl", "daemon-reload")
    stage("ovs-fixture-unit-starting")
    try:
        startup = command("systemctl", "enable", "--now", UNIT, check=False, timeout=75)
    except subprocess.TimeoutExpired:
        diagnose_unit_start("fixture-unit-timeout")
        raise
    if startup.returncode:
        diagnose_unit_start("fixture-unit-failed")
        raise RuntimeError("private OVS unit did not start")
    stage("ovs-fixture-unit-ready")


def daemon_commands():
    return (
        ("ovsdb-server", str(DATABASE), f"--remote=punix:{RUN}/db.sock", f"--pidfile={RUN}/db.pid",
         f"--unixctl={RUN}/db.ctl", "--no-chdir"),
        ("ovs-vswitchd", f"unix:{RUN}/db.sock", "--enable-dummy", f"--pidfile={RUN}/switch.pid",
         f"--unixctl={RUN}/switch.ctl", "--no-chdir"),
    )


def vsctl(*args):
    return command("ovs-vsctl", "--timeout=5", f"--db=unix:{RUN}/db.sock", *args)


def wait_for(predicate, message, timeout=15):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if predicate():
            return
        time.sleep(0.2)
    raise RuntimeError(message)


def boot_witness(nonce):
    return {"nonce": nonce, "boot_id": BOOT_ID.read_text().strip()}


def ready(nonce):
    witness = RUN / "ready.json"
    wait_for(lambda: witness.is_file(), "private OVS did not reach forwarding readiness", timeout=50)
    require(private_dir(RUN) and regular(witness, 0o600) and witness.stat().st_size <= 256 and
            json.loads(witness.read_bytes()) == boot_witness(nonce), "wrong private OVS readiness witness")


def serve(nonce):
    require(not os.path.samefile("/proc/self/ns/net", "/proc/1/ns/net"), "a separate fixture network namespace is required")
    schema_path = schema()
    require(private_dir(RUN.parent) and private_dir(DATABASE.parent) and regular(schema_path), "untrusted OVS fixture paths")
    stage("ovs-fixture-service-paths-verified")
    os.umask(0o077)
    RUN.mkdir(mode=0o700)
    new_database = not os.path.lexists(DATABASE)
    if new_database:
        command("ovsdb-tool", "create", str(DATABASE), str(schema_path))
    require(regular(DATABASE, 0o600), "untrusted private OVSDB")
    stage("ovs-fixture-database-prepared")
    db_args, switch_args = daemon_commands()
    children = []

    def start(args):
        args, env = runtime_command(args)
        children.append(subprocess.Popen(args, env=env, stdin=subprocess.DEVNULL))

    def socket_ready(path):
        require(all(child.poll() is None for child in children), "private OVS child exited")
        return path.is_socket()

    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    try:
        start(db_args)
        wait_for(lambda: socket_ready(RUN / "db.sock"), "private OVSDB did not start")
        stage("ovs-fixture-db-listening")
        start(switch_args)
        stage("ovs-fixture-switch-launched")
        if new_database:
            vsctl(*TOPOLOGY)
        mgmt = RUN / "ci-pkg.mgmt"
        wait_for(lambda: socket_ready(mgmt), "dummy switch management socket is unavailable")
        stage("ovs-fixture-mgmt-listening")
        for interface, port in (("ci-pkg-in", b"1"), ("ci-pkg-out", b"2")):
            require(vsctl("get", "Interface", interface, "ofport").stdout.strip() == port, "wrong dummy port number")
        command("ovs-ofctl", "add-flow", f"unix:{mgmt}", "priority=100,in_port=1,actions=output:2")
        stage("ovs-fixture-flow-installed")
        sys.path.insert(0, str(SCRIPT.parent))
        import lifecycle_vm as harness

        harness.ovs_config()
        stage("ovs-fixture-config-verified")
        harness.ovs_identity()
        stage("ovs-fixture-processes-verified")
        harness.forwarding()
        stage("ovs-fixture-forwarding-verified")
        evidence = RUN / ".ready.tmp"
        with evidence.open("x") as file:
            json.dump(boot_witness(nonce), file)
        evidence.rename(RUN / "ready.json")
        stage("ovs-fixture-ready-published")
        while all(child.poll() is None for child in children):
            time.sleep(0.5)
        raise RuntimeError("private OVS child exited")
    finally:
        for child in reversed(children):
            if child.poll() is None:
                child.terminate()
                try:
                    child.wait(timeout=4)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait(timeout=4)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("install", "serve", "ready"))
    parser.add_argument("--nonce", required=True)
    args = parser.parse_args()
    guard(args.nonce)
    if args.action == "install":
        stage("ovs-fixture-guard-verified")
    elif args.action == "serve":
        stage("ovs-fixture-service-guard-verified")
    if os.path.lexists(OFFLINE_OVS):
        sys.path.insert(0, str(SCRIPT.parent))
    {"install": install, "serve": serve, "ready": ready}[args.action](args.nonce)


if __name__ == "__main__":
    try:
        main()
    except (KeyError, OSError, RuntimeError, TypeError, ValueError, subprocess.TimeoutExpired):
        raise SystemExit("private OVS fixture failed") from None
