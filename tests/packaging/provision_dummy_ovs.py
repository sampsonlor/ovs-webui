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
ALMA_ANCHOR_UNIT = "ovs-webui-package-ci-ovs-anchor.service"
ALMA_DB_UNIT = "ovs-webui-package-ci-ovsdb.service"
ALMA_UNITS = {"ovsdb-server": ALMA_DB_UNIT, "ovs-vswitchd": UNIT}
ALMA_PID_FILES = {"ovsdb-server": "db.pid", "ovs-vswitchd": "switch.pid"}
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
ALMA_NATIVE_DAEMONS = ("ovsdb-server", "ovs-vswitchd")
ALMA_SOCKET_NAMES = ("db.sock", "db.ctl", "switch.ctl", "ci-pkg.mgmt")
SELINUX_TYPE_ATTR = "security.selinux"
SERVICE_STAGES = frozenset({
    "ovs-fixture-service-guard-verified", "ovs-fixture-service-paths-verified", "ovs-fixture-database-prepared",
    "ovs-fixture-db-listening", "ovs-fixture-switch-launched", "ovs-fixture-mgmt-listening",
    "ovs-fixture-flow-installed", "ovs-fixture-config-verified", "ovs-fixture-processes-verified",
    "ovs-fixture-forwarding-verified", "ovs-fixture-ready-published",
})
LOADER_CATEGORIES = frozenset({"fixture-tool-loader-missing-library", "fixture-tool-loader-abi"})
CONFINEMENT_DOMAINS = {b"init_t": "init", b"initrc_t": "initrc",
                       b"unconfined_t": "unconfined", b"unconfined_service_t": "unconfined-service",
                       b"openvswitch_t": "ovs"}
CONFINEMENT_DOMAIN_NAMES = {*CONFINEMENT_DOMAINS.values(), "other", "unavailable"}
CONFINEMENT_CATEGORIES = frozenset({
    "fixture-selinux-enforcing-unverified", "fixture-selinux-file-label", "fixture-selinux-daemon-exec-denied",
    "fixture-selinux-child-exited", "fixture-selinux-child-identity", "fixture-selinux-child-domain-unavailable",
    *(f"fixture-selinux-domain-{parent}-to-{child}"
      for parent in CONFINEMENT_DOMAIN_NAMES for child in CONFINEMENT_DOMAIN_NAMES - {"ovs", "unavailable"}),
})
SERVICE_CATEGORIES = LOADER_CATEGORIES | CONFINEMENT_CATEGORIES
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
        if message.startswith(CATEGORY_PREFIX) and message[len(CATEGORY_PREFIX):] in SERVICE_CATEGORIES:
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


def diagnose_unit_start(fallback, units=(UNIT,)):
    # JSON without --all omits oversized fields. The fixed unit, boot, record
    # count, field list and command deadline bound reads of the local journal.
    try:
        journal = command("journalctl", "--boot=0", *(f"--unit={unit}" for unit in units), f"--lines={MAX_JOURNAL_LINES}",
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


def selinux_context_fields(context):
    fields = context.rstrip(b"\0\n").split(b":", 3)
    require(len(fields) == 4 and all(fields), "invalid SELinux context")
    return fields


def alma_enforcing():
    try:
        mode = command("/usr/sbin/getenforce", timeout=5).stdout.strip()
        with Path("/sys/fs/selinux/enforce").open("rb") as kernel:
            require(mode == b"Enforcing" and kernel.read(4).strip() == b"1", "native SELinux Enforcing is required")
    except (OSError, RuntimeError, subprocess.TimeoutExpired):
        report_category("fixture-selinux-enforcing-unverified")
        raise


def require_alma_inode_type(path, expected):
    try:
        context = os.getxattr(path, SELINUX_TYPE_ATTR, follow_symlinks=False)
        require(selinux_context_fields(context)[2] == expected, "private OVS SELinux file type differs")
    except (OSError, RuntimeError):
        report_category("fixture-selinux-file-label")
        raise


def label_new_alma_fixture_inode(path):
    # Only new, fixed fixture inodes may be labeled. Never rewrite policy or
    # relabel a file in the installed OVS package, sockets, or an existing DB.
    labels = {DATABASE.parent: b"openvswitch_rw_t", DATABASE: b"openvswitch_rw_t", RUN: b"openvswitch_var_run_t"}
    require(path in labels, "the SELinux label is limited to new private OVS fixture inodes")
    directory = path != DATABASE
    try:
        flags = os.O_RDONLY | os.O_NOFOLLOW | os.O_CLOEXEC | os.O_NONBLOCK
        fd = os.open(path, flags | (os.O_DIRECTORY if directory else 0))
        try:
            info = os.fstat(fd)
            valid_type = stat.S_ISDIR(info.st_mode) if directory else stat.S_ISREG(info.st_mode) and info.st_nlink == 1
            require(valid_type and info.st_uid == info.st_gid == 0 and
                    stat.S_IMODE(info.st_mode) == (0o700 if directory else 0o600), "invalid private OVS labeling inode")
            fields = selinux_context_fields(os.getxattr(fd, SELINUX_TYPE_ATTR))
            if fields[2] != labels[path]:
                fields[2] = labels[path]
                os.setxattr(fd, SELINUX_TYPE_ATTR, b":".join(fields) + b"\0")
            observed = selinux_context_fields(os.getxattr(fd, SELINUX_TYPE_ATTR))
            require(observed == fields, "private OVS label update was not verified")
        finally:
            os.close(fd)
    except (OSError, RuntimeError):
        report_category("fixture-selinux-file-label")
        raise


def alma_process_domain(proc):
    with (Path(proc) / "attr/current").open("rb") as security:
        return selinux_context_fields(security.read(256))[2]


def require_alma_daemon(name):
    executable = Path("/usr/sbin") / name
    try:
        pid_file = RUN / ALMA_PID_FILES[name]
        require(regular(pid_file, 0o600) and pid_file.stat().st_size <= 16, "untrusted native OVS PID file")
        number = pid_file.read_bytes().strip()
        require(re.fullmatch(rb"[1-9][0-9]{0,6}", number) and int(number) > 1, "invalid native OVS PID")
        pid = int(number)
        proc = Path(f"/proc/{pid}")
        main = command("systemctl", "show", "--property=MainPID", "--value", ALMA_UNITS[name], timeout=5)
        require(main.stdout.strip() == number, "native OVS PID is outside the exact fixture service")
        require(os.path.samefile(proc / "exe", executable) and os.path.samefile(proc / "ns/net", "/proc/self/ns/net"),
                "native OVS executable or private namespace differs")
    except (OSError, RuntimeError):
        report_category("fixture-selinux-child-identity")
        raise
    try:
        actual = alma_process_domain(proc)
    except (OSError, RuntimeError):
        report_category("fixture-selinux-child-domain-unavailable")
        raise
    if actual != b"openvswitch_t":
        try:
            parent = CONFINEMENT_DOMAINS.get(alma_process_domain("/proc/1"), "other")
        except (OSError, RuntimeError):
            parent = "unavailable"
        observed = CONFINEMENT_DOMAINS.get(actual, "other")
        report_category(f"fixture-selinux-domain-{parent}-to-{observed}")
        raise RuntimeError("native OVS did not enter its SELinux domain")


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


def unit_text(interpreter, nonce, *, confined_alma=False):
    require(PYTHON.fullmatch(interpreter) and NONCE.fullmatch(nonce), "invalid installed runtime or fixture nonce")
    prefix = f"{interpreter} -I -B {SCRIPT}"
    start = "alma-anchor" if confined_alma else "serve"
    ready_action = "alma-prepared" if confined_alma else "ready"
    before = "" if confined_alma else "Before=ovs-mgrd.service ovs-webd.service\n"
    return f"""[Unit]
Description=Isolated OVS dummy fixture for package qualification
ConditionVirtualization=vm
After=local-fs.target
{before}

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
ExecStart={prefix} {start} --nonce {nonce}
ExecStartPost={prefix} {ready_action} --nonce {nonce}
TimeoutStartSec=60s
TimeoutStopSec=15s
KillMode=control-group

[Install]
WantedBy=multi-user.target
"""


def alma_daemon_unit(name, interpreter, nonce):
    require(name in ALMA_UNITS and PYTHON.fullmatch(interpreter) and NONCE.fullmatch(nonce), "invalid native fixture unit")
    executable, *args = next(parts for parts in daemon_commands() if parts[0] == name)
    database = name == "ovsdb-server"
    dependency = ALMA_ANCHOR_UNIT if database else ALMA_DB_UNIT
    post = "alma-db-ready" if database else "alma-qualify"
    before = "" if database else "Before=ovs-mgrd.service ovs-webd.service\n"
    # Keep the normal systemd SELinux entrypoint transition on the signed
    # binaries. The guard and preparation run in the separate network anchor.
    return f"""[Unit]
Description=Isolated Alma package fixture {name}
ConditionVirtualization=vm
BindsTo={dependency}
After={dependency}
PartOf={dependency}
JoinsNamespaceOf={ALMA_ANCHOR_UNIT}
{before}
[Service]
Type=exec
Environment=OVS_WEBUI_PACKAGE_VM=1 {" ".join(f"{key}={value}" for key, value in OVS_ENV.items())}
UMask=0077
PrivateNetwork=yes
NoNewPrivileges=no
PrivateTmp=yes
ProtectHome=yes
ProtectSystem=strict
ReadWritePaths={DATABASE.parent} {RUN}
ExecStart=/usr/sbin/{executable} {" ".join(args)}
ExecStartPost={interpreter} -I -B {SCRIPT} {post} --nonce {nonce}
TimeoutStartSec={20 if database else 45}s
TimeoutStopSec=15s
KillMode=control-group

[Install]
WantedBy=multi-user.target
"""


def install(nonce, *, confined_alma=False):
    interpreter = Path(sys.executable).resolve()
    unit = unit_text(str(interpreter), nonce, confined_alma=confined_alma)
    units = {UNIT: unit}
    if confined_alma:
        units = {ALMA_ANCHOR_UNIT: unit,
                 **{service: alma_daemon_unit(name, str(interpreter), nonce) for name, service in ALMA_UNITS.items()}}
    require(regular(interpreter) and regular(schema()), "use an installed root-owned Python and reviewed distro OVS schema")
    require(all(command("systemctl", "show", "-p", "LoadState", "--value", name, check=False).stdout.strip() == b"not-found"
                for name in units) and
            not os.path.lexists(RUN.parent), "fixture unit or runtime already exists")
    stage("ovs-fixture-inputs-verified")
    os.umask(0o077)
    DATABASE.parent.mkdir(mode=0o700)
    if confined_alma:
        label_new_alma_fixture_inode(DATABASE.parent)
    for name, text in units.items():
        fd = os.open(UNIT_PATH.parent / name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
        with os.fdopen(fd, "w") as file:
            file.write(text)
            file.flush()
            os.fchmod(file.fileno(), 0o644)
            os.fsync(file.fileno())
    stage("ovs-fixture-unit-prepared")
    command("systemctl", "daemon-reload")
    stage("ovs-fixture-unit-starting")
    try:
        startup = command("systemctl", "enable", "--now", UNIT, check=False, timeout=75)
    except subprocess.TimeoutExpired:
        diagnose_unit_start("fixture-unit-timeout", tuple(units))
        raise
    if startup.returncode:
        diagnose_unit_start("fixture-unit-failed", tuple(units))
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


def require_private_network():
    require(not os.path.samefile("/proc/self/ns/net", "/proc/1/ns/net"), "a separate fixture network namespace is required")


def prepare_database(*, confined_alma):
    require_private_network()
    schema_path = schema()
    require(private_dir(RUN.parent) and private_dir(DATABASE.parent) and regular(schema_path), "untrusted OVS fixture paths")
    stage("ovs-fixture-service-paths-verified")
    os.umask(0o077)
    RUN.mkdir(mode=0o700)
    if confined_alma:
        require_alma_inode_type(DATABASE.parent, b"openvswitch_rw_t")
        label_new_alma_fixture_inode(RUN)
    new_database = not os.path.lexists(DATABASE)
    if new_database:
        command("ovsdb-tool", "create", str(DATABASE), str(schema_path))
    require(regular(DATABASE, 0o600), "untrusted private OVSDB")
    if confined_alma:
        if new_database:
            label_new_alma_fixture_inode(DATABASE)
        require_alma_inode_type(DATABASE, b"openvswitch_rw_t")
    stage("ovs-fixture-database-prepared")
    return new_database


def qualify(nonce, new_database, socket_ready, *, confined_alma=False):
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
    if confined_alma:
        for name in ALMA_NATIVE_DAEMONS:
            require_alma_daemon(name)
        for name in ALMA_SOCKET_NAMES:
            require_alma_inode_type(RUN / name, b"openvswitch_var_run_t")
        alma_enforcing()
    harness.forwarding()
    stage("ovs-fixture-forwarding-verified")
    evidence = RUN / ".ready.tmp"
    with evidence.open("x") as file:
        json.dump(boot_witness(nonce), file)
    evidence.rename(RUN / "ready.json")
    stage("ovs-fixture-ready-published")


def alma_anchor(nonce):
    new_database = prepare_database(confined_alma=True)
    for name in ALMA_NATIVE_DAEMONS:
        executable = Path("/usr/sbin") / name
        require(regular(executable), "untrusted native OVS fixture executable")
        require_alma_inode_type(executable, b"openvswitch_exec_t")
    evidence = RUN / ".prepared.tmp"
    with evidence.open("x") as file:
        json.dump({**boot_witness(nonce), "initialize": new_database}, file)
    evidence.rename(RUN / "prepared.json")
    while True:
        signal.pause()


def alma_prepared(nonce):
    require_private_network()
    path = RUN / "prepared.json"
    wait_for(path.is_file, "native OVS preparation was not verified", timeout=10)
    require(private_dir(RUN) and regular(path, 0o600) and path.stat().st_size <= 256, "untrusted native preparation evidence")
    record = json.loads(path.read_bytes())
    initial = record.pop("initialize", None)
    require(type(initial) is bool and record == boot_witness(nonce), "native preparation evidence belongs to another boot")
    return initial


def alma_db_ready(nonce):
    alma_prepared(nonce)
    wait_for(lambda: (RUN / "db.sock").is_socket() and (RUN / "db.pid").is_file(), "private OVSDB did not start", timeout=10)
    require_alma_daemon("ovsdb-server")
    stage("ovs-fixture-db-listening")


def alma_qualify(nonce):
    os.umask(0o077)
    new_database = alma_prepared(nonce)
    wait_for((RUN / "switch.pid").is_file, "native OVS switch did not start", timeout=5)
    for name in ALMA_NATIVE_DAEMONS:
        require_alma_daemon(name)
    stage("ovs-fixture-switch-launched")
    qualify(nonce, new_database, Path.is_socket, confined_alma=True)


def serve(nonce):
    new_database = prepare_database(confined_alma=False)
    db_args, switch_args = daemon_commands()
    children = []

    def start(args):
        argv, env = runtime_command(args)
        children.append(subprocess.Popen(argv, env=env, stdin=subprocess.DEVNULL))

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
        qualify(nonce, new_database, socket_ready)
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
    alma_actions = {"alma-anchor": alma_anchor, "alma-prepared": alma_prepared,
                    "alma-db-ready": alma_db_ready, "alma-qualify": alma_qualify}
    parser.add_argument("action", choices=("install", "serve", "ready", *alma_actions))
    parser.add_argument("--nonce", required=True)
    args = parser.parse_args()
    guard(args.nonce)
    if args.action == "install":
        stage("ovs-fixture-guard-verified")
    elif args.action in ("serve", "alma-anchor"):
        stage("ovs-fixture-service-guard-verified")
    sys.path.insert(0, str(SCRIPT.parent))
    from guest_os_release import read_guest_os_release

    platform_id = read_guest_os_release()
    confined_alma = platform_id["ID"] == "almalinux"
    if confined_alma:
        require(platform_id["VERSION_ID"] == "9.9" and not os.path.lexists(OFFLINE_OVS), "reviewed native AlmaLinux 9.9 OVS is required")
        alma_enforcing()
    if args.action == "install":
        install(args.nonce, confined_alma=confined_alma)
    elif args.action in alma_actions:
        require(confined_alma, "native OVS service actions require reviewed Alma")
        alma_actions[args.action](args.nonce)
    else:
        require(not confined_alma, "Alma uses native systemd execution")
        {"ready": ready, "serve": serve}[args.action](args.nonce)


if __name__ == "__main__":
    try:
        main()
    except (KeyError, OSError, RuntimeError, TypeError, ValueError, subprocess.TimeoutExpired):
        raise SystemExit("private OVS fixture failed") from None
