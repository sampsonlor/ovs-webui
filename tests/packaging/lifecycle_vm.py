"""Inspect exact package artifacts or exercise them in a disposable Linux VM."""

import argparse
from contextlib import closing, contextmanager
from datetime import datetime, timedelta, timezone
import hashlib
import http.client
import io
import json
import os
from pathlib import Path, PurePosixPath
import platform
import re
import secrets
import signal
import socket
import sqlite3
import ssl
import stat
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import urllib.error
import urllib.request
import uuid

SCRIPT_DIR = Path(__file__).resolve().parent
sys.path[:0] = [str(SCRIPT_DIR.parents[1] / "packaging"), str(SCRIPT_DIR)]
from build_artifacts import DAEMONS, DOC, EXAMPLES, FORMATS, NAME, TARGETS, VERSION
from guest_os_release import read_guest_os_release


ROOT = Path("/var/lib/ovs-webui-package-ci")
OFFLINE_OVS = ROOT / "offline-ovs"
SCHEMA_CHECKER = ROOT / "artifacts/sqlite-snapshot-check"
MAX_SCHEMA_CHECKER = 32 << 20
MARKER = Path("/etc/ovs-webui-package-ci.json")
CONFIG = Path("/etc/ovs-webui")
DATABASES = Path("/var/lib/ovs-webui")
FILES = {
    **{f"usr/libexec/{name}": 0o755 for name in DAEMONS},
    **{f"usr/lib/systemd/system/{name}.service": 0o644 for name in DAEMONS},
    **{f"{DOC}/{Path(name).name}": 0o644 for name in EXAMPLES},
    f"{DOC}/BUILD-MANIFEST.json": 0o644,
}
UNITS = [f"{name}.service" for name in DAEMONS]
ACCOUNT = "ovs-webui-web"
OVS_RUN = Path("/run/ovs-webui-package-ci/ovs")
OVS_DB = ROOT / "ovs/conf.db"
IPC = Path("/run/ovs-webui/mgrd.sock")
ORIGIN = "https://127.0.0.1:18443"
OVERRIDE = Path("/etc/systemd/system/ovs-mgrd.service.d/95-package-ci.conf")
MAX_ARCHIVE = 256 << 20
BOOT_ID = Path("/proc/sys/kernel/random/boot_id")
RESTORE_PENDING = DATABASES / "restore-install.pending"
RESTORE_CHECK = "/usr/libexec/ovs-mgrd"
EXERCISE_PREFLIGHT_STAGES = frozenset({
    "exercise-started", "exercise-guard-verified", "clean-guest-verified",
    "prior-artifact-verified", "candidate-artifact-verified",
    "ovs-configuration-verified", "ovs-processes-verified",
    "exercise-root-opt-in-verified", "exercise-marker-verified",
    "exercise-vm-isolation-verified", "exercise-platform-verified",
    "exercise-state-directory-verified", "exercise-artifact-directory-verified",
    "exercise-runtime-directory-verified", "exercise-db-socket-verified",
    "exercise-control-socket-verified", "exercise-management-socket-verified",
    "exercise-database-file-verified",
    "prior-report-ready", "prior-install-started",
    "prior-app-account-ready", "prior-app-tls-created", "prior-app-unit-configured",
    "prior-app-manager-data-initialized", "prior-app-web-data-initialized", "prior-app-admin-initialized",
    "prior-app-services-started", "prior-app-tls-ipc-ready", "prior-app-credentials-seeded",
    "prior-app-login-started", "prior-app-login-reply", "prior-app-elevation-started", "prior-app-elevation-reply",
    "prior-app-token-started", "prior-app-token-reply",
    "prior-package-change-completed", "prior-unit-reload-completed",
    "prior-installed-files-verified", "prior-installed-versions-verified",
    "prior-application-state-absent", "prior-services-disabled", "prior-forwarding-witness-clean",
    "prior-apt-removal-disabled", "prior-apt-lock-unavailable", "prior-apt-dependency-error",
    "prior-apt-local-access-error", "prior-apt-dpkg-error", "prior-apt-archives-unavailable",
    "prior-apt-timeout", "prior-apt-exec-error", "prior-apt-failed",
    "schema-checker-verified", "pre-upgrade-services-stopped", "pre-upgrade-pair-snapshotted",
    "pre-upgrade-archive-created", "pre-upgrade-manager-identity-read", "pre-upgrade-web-identity-read",
    "pre-upgrade-manager-source-verified", "pre-upgrade-manager-sidecars-clear", "pre-upgrade-manager-snapshot-verified",
    "pre-upgrade-web-source-verified", "pre-upgrade-web-sidecars-clear", "pre-upgrade-web-snapshot-verified",
    *(f"pre-upgrade-{role}-sidecar-{kind}-stop-{outcome}"
      for role in ("manager", "web") for kind in ("wal", "journal", "shm")
      for outcome in ("success", "timeout", "signal", "other")),
    "schema-services-stopping", "schema-services-stop-timeout", "schema-services-stopped",
    "schema-manager-source-verified", "schema-manager-sidecars-clear", "schema-manager-snapshot-verified",
    "schema-manager-read-verified", "schema-prior-probe-ready", "schema-prior-probe-version-verified",
    "schema-prior-probe-exec-denied", "schema-prior-probe-timeout", "schema-prior-probe-refusal-verified",
    "schema-prior-probe-bytes-unchanged", "schema-prior-pair-unchanged", "schema-forwarding-witness-clean",
})


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def exercise_stage(stage):
    require(stage in EXERCISE_PREFLIGHT_STAGES, "invalid package preflight stage")
    print(f"package fixture stage: {stage}", file=sys.stderr, flush=True)


def run(*args, check=True, input_data=None, stdin=None, timeout=30):
    env = {**os.environ, "LC_ALL": "C", "DEBIAN_FRONTEND": "noninteractive"}
    if args[0] in {"ovs-vsctl", "ovs-ofctl", "ovs-appctl", "ovs-vswitchd"} and os.path.lexists(OFFLINE_OVS):
        fixture_scripts = str(Path(__file__).resolve().parent)
        if fixture_scripts not in sys.path:
            sys.path.insert(0, fixture_scripts)
        import ubuntu_ovs_debs

        args, env = ubuntu_ovs_debs.selected_command(ROOT, args, env)
    result = subprocess.run(
        [str(arg) for arg in args], capture_output=True, input=input_data, stdin=stdin,
        env=env, timeout=timeout,
    )
    if check:
        require(result.returncode == 0, f"{args[0]} failed with status {result.returncode}")
    return result


def output(*args):
    return run(*args).stdout.decode().strip()


def digest(data):
    return hashlib.sha256(data).hexdigest()


def read_payload(blob, expected):
    files = {}
    size = 0
    directories = {str(parent) for path in expected for parent in PurePosixPath(path).parents}
    require(0 < len(blob) <= MAX_ARCHIVE, "invalid unpacked payload size")
    with tarfile.open(fileobj=io.BytesIO(blob), mode="r:*") as archive:
        for entry in archive:
            path = str(PurePosixPath(entry.name))
            require(not path.startswith("/") and ".." not in PurePosixPath(path).parts, "unsafe archive path")
            if entry.isdir():
                require(path in directories and entry.uid == entry.gid == 0 and entry.mode == 0o755,
                        "unexpected package directory")
                continue
            require(entry.type in (tarfile.REGTYPE, tarfile.AREGTYPE) and path in expected and path not in files,
                    f"unexpected package entry {path}")
            require(entry.uid == entry.gid == 0 and entry.mode == expected[path], f"wrong ownership/mode: {path}")
            require(0 < entry.size <= MAX_ARCHIVE, f"invalid size for {path}")
            size += entry.size
            require(size <= MAX_ARCHIVE, "unpacked content exceeds fixture limit")
            with archive.extractfile(entry) as stream:
                files[path] = stream.read()
    require(files.keys() == expected.keys(), "package payload incomplete")
    return files


def inspect_package(kind, path, sha256, arch):
    require(path.is_file() and path.stat().st_size <= MAX_ARCHIVE, "invalid package file")
    require(re.fullmatch(r"[0-9a-f]{64}", sha256) and digest(path.read_bytes()) == sha256, "package SHA-256 mismatch")
    version = None
    if kind == "deb":
        control = read_payload(run("dpkg-deb", "--ctrl-tarfile", path).stdout, {"control": 0o644})
        fields = set(re.findall(rb"^([A-Za-z][A-Za-z-]*):", control["control"], re.M))
        require(fields == {b"Package", b"Version", b"Section", b"Priority", b"Architecture", b"Maintainer",
                           b"Installed-Size", b"Description"}, "unexpected Debian control field")
        fields = "\n".join("$" + "{" + item + "}" for item in ("Package", "Version", "Architecture"))
        name, version, target = output("dpkg-deb", "--show", "--showformat=" + fields, path).splitlines()
        require(name == NAME and target == arch, "unexpected Debian package identity")
        blob = run("dpkg-deb", "--fsys-tarfile", path).stdout
    elif kind == "rpm":
        for query in ("--scripts", "--triggers", "--filetriggers", "--conflicts", "--obsoletes"):
            require(not output("rpm", "-qp", query, path), "unexpected RPM scriptlet or trigger")
        require(all(line.startswith("rpmlib(") for line in output("rpm", "-qp", "--requires", path).splitlines()),
                "unexpected RPM dependencies")
        name, version, target = output("rpm", "-qp", "--qf", "%{NAME}\n%{VERSION}-%{RELEASE}\n%{ARCH}", path).splitlines()
        require(name == NAME and target == TARGETS[arch][0], "unexpected RPM package identity")
        with path.open("rb") as stream:
            blob = run("rpm2archive", "-", stdin=stream).stdout
    else:
        blob = path.read_bytes()
    files = read_payload(blob, FILES)
    manifest = json.loads(files[f"{DOC}/BUILD-MANIFEST.json"])
    require(manifest["architecture"] == arch and re.fullmatch(r"[a-f0-9]{40}", manifest["commit"]) and
            VERSION.fullmatch(manifest["version"]) and type(manifest["release"]) is int and manifest["release"] >= 1,
            "invalid manifest identity")
    require(version is None or version == f"{manifest['version']}-{manifest['release']}", "package version/manifest mismatch")
    require(set(manifest["files"]) == set(files) - {f"{DOC}/BUILD-MANIFEST.json"}, "wrong manifest paths")
    for name, expected in manifest["files"].items():
        require(expected == {"mode": f"{FILES[name]:04o}", "sha256": digest(files[name])}, f"manifest mismatch for {name}")
    for name in DAEMONS:
        content = files[f"usr/libexec/{name}"]
        require(len(content) >= 20 and content[:6] == b"\x7fELF\x02\x01" and
                int.from_bytes(content[18:20], "little") == TARGETS[arch][1], f"wrong Linux ELF target for {name}")
    return {"path": path, "sha256": sha256, "version": manifest["version"], "architecture": arch, "package_version": version,
            "commit": manifest["commit"], "files": files}


def file_identity(path):
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode), f"expected ordinary file {path}")
    return [info.st_uid, info.st_gid, stat.S_IMODE(info.st_mode), digest(path.read_bytes())]


def private_file(path):
    return file_identity(path)[:3] == [0, 0, 0o600]


def guard(nonce, *, progress=None):
    progress = progress or (lambda _stage: None)
    require(sys.platform == "linux" and os.geteuid() == 0, "requires root on the disposable Linux VM")
    require(os.environ.get("OVS_WEBUI_PACKAGE_VM") == "1" and re.fullmatch(r"[a-f0-9]{32}", nonce), "explicit VM opt-in required")
    progress("exercise-root-opt-in-verified")
    require(private_file(MARKER), "fixture marker must be root-owned mode 0600")
    marker = json.loads(MARKER.read_bytes())
    machine = Path("/etc/machine-id").read_text().strip()
    require(marker == {"nonce": nonce, "machine_id": machine, "purpose": "ovs-webui-package-lifecycle"}, "fixture marker/machine mismatch")
    require(re.fullmatch(r"ovs-webui-package-ci-[a-f0-9]{8}", platform.node()), "dedicated VM hostname required")
    progress("exercise-marker-verified")
    require(run("systemd-detect-virt", "--vm", check=False).returncode == 0 and
            run("systemd-detect-virt", "--container", check=False).returncode != 0 and
            Path("/proc/1/comm").read_text().strip() == "systemd", "requires a real systemd VM")
    progress("exercise-vm-isolation-verified")
    distro = read_guest_os_release()
    family, release = distro["ID"], distro["VERSION_ID"]
    native = {("ubuntu", "24.04"): "deb", ("debian", "13"): "deb"}.get((family, release))
    if family in {"rocky", "almalinux"} and release.split(".")[0] == "9":
        native = "rpm"
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
    require(native and arch, "unsupported OS/architecture for lifecycle")
    progress("exercise-platform-verified")
    for directory, stage in ((ROOT, "exercise-state-directory-verified"),
                             (ROOT / "artifacts", "exercise-artifact-directory-verified"),
                             (OVS_RUN, "exercise-runtime-directory-verified")):
        info = directory.lstat()
        require(directory.resolve() == directory and stat.S_ISDIR(info.st_mode) and info.st_uid == 0 and info.st_mode & 0o022 == 0,
                f"untrusted VM fixture directory {directory}")
        progress(stage)
    for name, stage in (("db.sock", "exercise-db-socket-verified"),
                        ("switch.ctl", "exercise-control-socket-verified"),
                        ("ci-pkg.mgmt", "exercise-management-socket-verified")):
        info = (OVS_RUN / name).lstat()
        require(stat.S_ISSOCK(info.st_mode) and info.st_uid == 0, "private dummy OVS socket missing")
        progress(stage)
    require(OVS_DB.resolve() == OVS_DB and file_identity(OVS_DB)[0] == 0, "private OVSDB file missing")
    progress("exercise-database-file-verified")
    return native, arch, {"distribution": family, "release": release, "kernel": platform.release(), "arch": arch}


def approved_package(path):
    path = path.absolute()
    require(path.parent == ROOT / "artifacts" and path.resolve() == path and file_identity(path)[0] == 0 and
            path.stat().st_mode & 0o022 == 0, "artifact must be preprovisioned and root-controlled")
    return path


def ovs_rows(table, columns):
    value = json.loads(output("ovs-vsctl", "--timeout=5", f"--db=unix:{OVS_RUN}/db.sock",
                              "--format=json", f"--columns={columns}", "list", table))
    return [dict(zip(value["headings"], row)) for row in value["data"]]


def ovs_config():
    tables = {
        "Open_vSwitch": "_uuid,bridges,external_ids,other_config",
        "Bridge": "_uuid,name,ports,datapath_type,controller,fail_mode,external_ids,other_config,stp_enable,rstp_enable",
        "Port": "_uuid,name,interfaces,tag,trunks,cvlans,vlan_mode,lacp,bond_mode,qos,external_ids,other_config",
        "Interface": "_uuid,name,type,options,ofport_request,mtu_request,ingress_policing_rate,external_ids",
    }
    results = {}
    for table, columns in tables.items():
        results[table] = sorted(ovs_rows(table, columns), key=lambda row: json.dumps(row["_uuid"]))
    require(len(results["Bridge"]) == 1 and results["Bridge"][0]["name"] == "ci-pkg" and
            results["Bridge"][0]["datapath_type"] == "dummy", "OVS fixture must contain only the dedicated dummy bridge")
    interfaces = {row["name"]: row for row in results["Interface"]}
    ports = {row["name"] for row in results["Port"]}
    require(ports == set(interfaces) == {"ci-pkg", "ci-pkg-in", "ci-pkg-out"} and
            all(interfaces[name]["type"] == "dummy" and interfaces[name]["ofport_request"] in (port, ["set", [port]])
                for name, port in (("ci-pkg-in", 1), ("ci-pkg-out", 2))), "OVS ports are outside the isolated dummy scope")
    flows = output("ovs-ofctl", "dump-flows", f"unix:{OVS_RUN}/ci-pkg.mgmt")
    transient = r"\b(?:duration|n_packets|n_bytes|idle_age|hard_age)=[^, ]+,\s*"
    results["flows"] = sorted(re.sub(transient, "", line).strip() for line in flows.splitlines() if "actions=" in line)
    require(any(re.search(r"\bin_port=1\b.*\bactions=output:2$", flow) for flow in results["flows"]),
            "expected private forwarding rule is missing")
    return digest(json.dumps(results, sort_keys=True).encode())


def ovs_identity():
    ids = []
    for name, exe, expected in (("db.pid", "ovsdb-server", str(OVS_DB)),
                                ("switch.pid", "ovs-vswitchd", f"unix:{OVS_RUN}/db.sock")):
        pid = int((OVS_RUN / name).read_text())
        require(pid > 1, "invalid isolated OVS process")
        proc = Path(f"/proc/{pid}")
        args = proc.joinpath("cmdline").read_bytes().split(b"\0")
        require(proc.joinpath("comm").read_text().strip() == exe and expected.encode() in args,
                "OVS process not bound to the fixture endpoint")
        require(exe != "ovs-vswitchd" or any(arg.startswith(b"--enable-dummy") for arg in args),
                "private OVS switch is not running a dummy datapath")
        status = proc.joinpath("stat").read_text().rsplit(")", 1)[1].split()
        ids.append([pid, status[19]])
    return ids


def wait_until(condition, failure, timeout=30):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if condition():
            return
        time.sleep(0.2)
    raise RuntimeError(failure)


def forwarding():
    def tx_packets():
        entry = output("ovs-ofctl", "dump-ports", f"unix:{OVS_RUN}/ci-pkg.mgmt", "2")
        return int(re.search(r"tx pkts=(\d+)", entry)[1])

    initial = tx_packets()
    frame = "02000000000202000000000108060001080006040001020000000001c0000201000000000000c0000202"
    run("ovs-appctl", "-t", OVS_RUN / "switch.ctl", "netdev-dummy/receive", "ci-pkg-in", frame)
    wait_until(lambda: tx_packets() > initial, "dummy packet did not reach output port", timeout=5)


@contextmanager
def watch_forwarding():
    stop = threading.Event()
    report = {"samples": 0, "errors": []}

    def pulse():
        while not stop.is_set():
            try:
                forwarding()
                report["samples"] += 1
            except (OSError, RuntimeError, TypeError, subprocess.TimeoutExpired) as error:
                report["errors"].append(str(error))
                return
            stop.wait(1)

    worker = threading.Thread(target=pulse, daemon=True)
    worker.start()
    try:
        yield report
    finally:
        stop.set()
        worker.join(timeout=40)
    require(not worker.is_alive() and report["samples"] > 0 and not report["errors"], "forwarding witness failed")


def installed_package(package, *, progress=None):
    progress = progress or (lambda _stage: None)
    for name, content in package["files"].items():
        require(file_identity(Path("/") / name) == [0, 0, FILES[name], digest(content)], f"installed file differs: {name}")
    progress("prior-installed-files-verified")
    for daemon in DAEMONS:
        require(output(Path("/usr/libexec") / daemon, "-version") == f"{package['version']}+{package['commit']}",
                f"wrong installed release binary {daemon}")
    progress("prior-installed-versions-verified")


def apt_failure_stage(stderr):
    errors = [line for line in stderr[-(64 << 10):].lower().splitlines() if line.startswith((b"e:", b"dpkg:"))]
    signatures = (
        ("prior-apt-removal-disabled", (b"packages need to be removed but remove is disabled",)),
        ("prior-apt-lock-unavailable", (b"could not get lock", b"unable to acquire the dpkg frontend lock",
                                       b"unable to lock directory")),
        ("prior-apt-dependency-error", (b"unmet dependencies", b"held broken packages", b"dependency problems")),
        ("prior-apt-local-access-error", (b"permission denied", b"unsupported file", b"could not open file")),
        ("prior-apt-dpkg-error", (b"sub-process /usr/bin/dpkg returned an error code", b"error processing archive")),
        ("prior-apt-archives-unavailable", (b"unable to fetch some archives",)),
    )
    for stage, phrases in signatures:
        if any(phrase in line for line in errors for phrase in phrases):
            return stage
    return "prior-apt-failed"


def apt_failure_details(stderr):
    # Remote output can only contain short, bounded descriptions of genuine
    # C-locale fatal lines. Do not split on carriage returns or control bytes.
    tail = stderr[-(16 << 10):]
    if len(tail) != len(stderr):
        tail = tail.partition(b"\n")[2]
    details = []
    for raw in tail.split(b"\n"):
        if not raw.startswith((b"E: ", b"dpkg: error", b"dpkg-deb: error", b"apt-get: error")) or any(
            byte < 32 or byte > 126 for byte in raw
        ):
            continue
        line = raw.decode("ascii")
        # APT includes the complete shell command here, with nested quotes.
        line = re.sub(r"^(E: Problem executing scripts [A-Za-z0-9:-]+) .+$", r"\1 [redacted]", line)
        if re.search(r"\b(?:password|passphrase|credential|authorization|cookie|secret|token|private.key)\b", line, re.I):
            continue
        line = re.sub(r'''(?<![A-Za-z0-9])(?:"[^"]*(?:"|$)|'[^']*(?:'|$))''', "[redacted]", line)
        line = re.sub(r"\S*[\\/]\S*|\S*%(?:2f|5c)\S*|\b(?:file|copy|cdrom|https?|ftp|ssh):\S+|\b[A-Za-z0-9_=+]{24,}\b|"
                      r"\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}(?::[0-9]+)?|"
                      r"\S+\.(?:deb|ddeb|json|conf|cfg|list|sources|gpg|pem|key|sock)\b", "[redacted]", line, flags=re.I)
        line = re.sub(r"[^A-Za-z0-9 .,:;()!?=+_%\-\[\]]", " ", line)
        details.append(" ".join(line.split())[:160].strip())
        if len(details) == 3:
            break
    return details


def apt_package_change(args, progress):
    if progress is None:
        run(*args, timeout=180)
        return
    try:
        result = run(*args, timeout=180, check=False)
    except subprocess.TimeoutExpired:
        progress("prior-apt-timeout")
        raise
    except OSError:
        progress("prior-apt-exec-error")
        raise
    if result.returncode != 0:
        progress(apt_failure_stage(result.stderr))
        if os.environ.get("OVS_WEBUI_PACKAGE_VM") == "1" and -255 <= result.returncode <= 255:
            print(f"package fixture apt status: {result.returncode}", file=sys.stderr, flush=True)
            for detail in apt_failure_details(result.stderr):
                print(f"package fixture apt error: {detail}", file=sys.stderr, flush=True)
        raise RuntimeError(f"apt-get failed with status {result.returncode}")


def apt_install_cached(args, package, progress):
    architecture = package["architecture"]
    version, separator, release = package["package_version"].partition("-")
    require(architecture in TARGETS and version == package["version"] and VERSION.fullmatch(version) and
            separator == "-" and re.fullmatch(r"[1-9][0-9]*", release), "invalid reviewed DEB cache identity")
    artifact = approved_package(package["path"])
    with artifact.open("rb") as source:
        content = source.read(MAX_ARCHIVE + 1)
    require(0 < len(content) <= MAX_ARCHIVE and digest(content) == package["sha256"], "reviewed DEB cache input changed")
    # APT shuts down acquisition under --no-download. A reviewed archive
    # already in its cache supplies the absolute pathname dpkg requires.
    with tempfile.TemporaryDirectory(dir=ROOT, prefix="apt-archives-") as temporary:
        archive = Path(temporary)
        cache_file = archive / f"{NAME}_{package['package_version']}_{architecture}.deb"
        with cache_file.open("xb") as target:
            cache_file.chmod(0o600)
            target.write(content)
        apt_package_change([*args, "-o", f"Dir::Cache::Archives={archive}", "install", artifact], progress)


def package_change(kind, action, package, *, progress=None):
    stage = progress or (lambda _stage: None)
    if kind == "deb":
        args = ["apt-get", "-y", "--no-download", "--no-install-recommends"]
        if action == "remove":
            apt_package_change([*args, "remove", NAME], progress)
        else:
            args.append("--no-remove")
            if action == "upgrade":
                args.append("--only-upgrade")
            apt_install_cached(args, package, progress)
    elif kind == "rpm":
        args = ["dnf", "-y", "--noplugins", "--disablerepo=*", "--setopt=clean_requirements_on_remove=False"]
        run(*args, action, NAME if action == "remove" else package["path"], timeout=180)
    elif action == "remove":
        installed_package(package)
        for name in FILES:
            (Path("/") / name).unlink()
    else:
        for name, content in package["files"].items():
            target = Path("/") / name
            target.parent.mkdir(parents=True, exist_ok=True)
            require(target.parent.resolve() == target.parent and not target.is_symlink(), "unexpected manual install path")
            with tempfile.NamedTemporaryFile(dir=target.parent, delete=False) as file:
                file.write(content)
            temporary = Path(file.name)
            try:
                temporary.chmod(FILES[name])
                temporary.replace(target)
            finally:
                temporary.unlink(missing_ok=True)
    stage("prior-package-change-completed")
    run("systemctl", "daemon-reload")
    stage("prior-unit-reload-completed")


def configuration_files():
    paths = (CONFIG / "runtime.env", CONFIG / "tls/server.crt", CONFIG / "tls/server.key", OVERRIDE)
    return {str(path): file_identity(path) for path in paths}


def data_files(*, progress=None):
    files = {}
    for name in ("manager", "web"):
        path = DATABASES / name / f"{name}.db"
        files[str(path)] = file_identity(path)
        if progress:
            progress(f"pre-upgrade-{name}-identity-read")
    return files


def snapshot_stopped_database(source, destination, *, progress=None, phase="schema-manager"):
    info = source.lstat()
    require(stat.S_ISREG(info.st_mode) and info.st_mode & 0o077 == 0 and 0 < info.st_size <= 64 << 20,
            "unexpected stopped fixture database")
    if progress:
        progress(f"{phase}-source-verified")
    sidecar = next((name for name in ("wal", "journal", "shm")
                    if os.path.lexists(f"{source}-{name}")), None)
    stopped_unit = {"pre-upgrade-manager": UNITS[0], "pre-upgrade-web": UNITS[1]}.get(phase)
    if progress and sidecar and stopped_unit:
        # Report only the kind blocking the copy and the reviewed systemd result.
        # The test keeps the original files and refuses the snapshot.
        outcome = "other"
        try:
            result = run("systemctl", "show", "--property=Result", "--value", stopped_unit, check=False, timeout=5)
            known = {b"success": "success", b"timeout": "timeout", b"signal": "signal"}
            if result.returncode == 0:
                outcome = known.get(result.stdout.strip(), "other")
        except (OSError, subprocess.TimeoutExpired):
            pass
        progress(f"{phase}-sidecar-{sidecar}-stop-{outcome}")
    require(not sidecar, "database still has a recovery sidecar after stopping")
    if progress:
        progress(f"{phase}-sidecars-clear")
    original = source.read_bytes()
    fd = os.open(destination, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "wb") as file:
        file.write(original)
        file.flush()
        os.fsync(file.fileno())
    checksum = digest(original)
    require(file_identity(destination) == [0, 0, 0o600, checksum] and file_identity(source)[3] == checksum,
            "the verified fixture copy differs from its source")
    return checksum


def prepare_schema_checker(expected):
    require(re.fullmatch(r"[0-9a-f]{64}", expected), "invalid fixture SQLite checker digest")
    flags = os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC
    with os.fdopen(os.open(SCHEMA_CHECKER, flags), "rb") as checker:
        info = os.fstat(checker.fileno())
        require(stat.S_ISREG(info.st_mode) and (info.st_uid, info.st_gid, info.st_nlink, stat.S_IMODE(info.st_mode)) == (0, 0, 1, 0o600) and
                0 < info.st_size <= MAX_SCHEMA_CHECKER, "untrusted fixture SQLite checker")
        content = checker.read(MAX_SCHEMA_CHECKER + 1)
        require(len(content) == info.st_size and digest(content) == expected, "fixture SQLite checker digest differs")
        os.fchmod(checker.fileno(), 0o700)
    return SCHEMA_CHECKER


def checked_fixture_schema(path, checker=None):
    if checker is not None:
        result = run(checker, path, check=False, timeout=25)
        require(result.returncode == 0 and re.fullmatch(rb"[1-9][0-9]{0,18}\n", result.stdout), "fixture SQLite snapshot check failed")
        return int(result.stdout)
    with closing(sqlite3.connect(path.as_uri() + "?mode=ro&immutable=1", uri=True)) as connection:
        require(connection.execute("PRAGMA quick_check").fetchall() == [("ok",)], "fixture database check failed")
        (version,) = connection.execute("SELECT max(version) FROM schema_migrations").fetchone()
    require(isinstance(version, int) and version > 0, "fixture migration history is missing")
    return version


def verify_prior_manager_schema(prior, current, previous_schema, directory, checker=None):
    checksum = snapshot_stopped_database(current, directory / "manager.db", progress=exercise_stage)
    exercise_stage("schema-manager-snapshot-verified")
    current_schema = checked_fixture_schema(directory / "manager.db", checker)
    exercise_stage("schema-manager-read-verified")
    require(current_schema >= previous_schema, "upgrade regressed the manager schema")
    if current_schema == previous_schema:
        return "schema-unchanged"
    binary = directory / "prior-mgrd"
    binary.write_bytes(prior["files"]["usr/libexec/ovs-mgrd"])
    binary.chmod(0o700)
    keys = directory / "probe-keys"
    exercise_stage("schema-prior-probe-ready")
    try:
        require(output(binary, "--version") == f"{prior['version']}+{prior['commit']}", "prior probe build differs")
        exercise_stage("schema-prior-probe-version-verified")
        result = run(binary, "--init-secret-store", "--database", directory / "manager.db",
                     "--secret-key-directory", keys, check=False)
    except PermissionError:
        exercise_stage("schema-prior-probe-exec-denied")
        raise
    except subprocess.TimeoutExpired:
        exercise_stage("schema-prior-probe-timeout")
        raise
    require(result.returncode == 1 and b"STORAGE_SCHEMA_MISMATCH" in result.stderr and
            b"STORAGE_UNAVAILABLE" in result.stderr and not os.path.lexists(keys),
            "prior manager did not refuse the newer schema before writing keys")
    exercise_stage("schema-prior-probe-refusal-verified")
    require(file_identity(directory / "manager.db")[3] == checksum and file_identity(current)[3] == checksum,
            "the incompatible-schema probe changed database bytes")
    exercise_stage("schema-prior-probe-bytes-unchanged")
    return "prior-refused-newer-schema"


def verify_daemons():
    import pwd

    account = pwd.getpwnam(ACCOUNT)
    require(stat.S_IMODE((DATABASES / "manager").stat().st_mode) == 0o700, "manager directory mode changed")
    manager_stat = (DATABASES / "manager/manager.db").lstat()
    require(stat.S_ISREG(manager_stat.st_mode) and manager_stat.st_uid == 0 and manager_stat.st_mode & 0o077 == 0 and
            run("runuser", "-u", ACCOUNT, "--", "test", "-r", DATABASES / "manager/manager.db", check=False).returncode != 0,
            "web account can read manager data")
    require(file_identity(DATABASES / "web/web.db")[0] == account.pw_uid, "incorrect web DB ownership")
    for unit, uid in zip(UNITS, (0, account.pw_uid)):
        pid = output("systemctl", "show", "-p", "MainPID", "--value", unit)
        status = Path(f"/proc/{pid}/status").read_text()
        require(int(pid) > 1 and re.search(rf"^Uid:\s+{uid}\s+{uid}\s+{uid}\s+{uid}\s*$", status, re.M), "daemon UID mismatch")
    ipc = IPC.lstat()
    require(stat.S_ISSOCK(ipc.st_mode) and ipc.st_uid == 0 and ipc.st_gid == account.pw_gid and
            stat.S_IMODE(ipc.st_mode) == 0o660, "manager IPC ownership or mode changed")


def reviewed_guide(name, sha256):
    from guide_rehearsal import GUIDES, MAX_GUIDE, TLS_GUIDE

    require(name in (*GUIDES, TLS_GUIDE) and re.fullmatch(r"[0-9a-f]{64}", sha256), "invalid guide identity")
    path = SCRIPT_DIR / name
    require(path.resolve() == path and 0 < path.stat().st_size <= MAX_GUIDE and private_file(path),
            "untrusted guide input in the disposable guest")
    raw = path.read_bytes()
    require(digest(raw) == sha256, "reviewed guide bytes changed")
    return raw


def configure_application(guide_sha256, package, *, guide_phase=None, progress=exercise_stage):
    import pwd

    run("useradd", "--system", "--user-group", "--no-create-home", "--home-dir", "/nonexistent",
        "--shell", "/usr/sbin/nologin", ACCOUNT)
    account = pwd.getpwnam(ACCOUNT)
    progress("prior-app-account-ready")
    (CONFIG / "tls").mkdir(parents=True, mode=0o750)
    for directory in (CONFIG, CONFIG / "tls"):
        directory.chmod(0o750)
        os.chown(directory, 0, account.pw_gid)
    cert, key = CONFIG / "tls/server.crt", CONFIG / "tls/server.key"
    run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2",
        "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1", "-keyout", key, "-out", cert)
    os.chown(key, 0, account.pw_gid)
    key.chmod(0o640)
    cert.chmod(0o644)
    progress("prior-app-tls-created")
    runtime = CONFIG / "runtime.env"
    runtime.write_text(f"WEBD_UID={account.pw_uid}\nWEBD_GID={account.pw_gid}\nMANAGER_SOCKET={IPC}\n"
                       f"MANAGER_DATABASE={DATABASES}/manager/manager.db\nWEB_DATABASE={DATABASES}/web/web.db\n"
                       f"HTTPS_LISTEN=127.0.0.1:18443\nPUBLIC_ORIGIN={ORIGIN}\nTLS_CERT={cert}\nTLS_KEY={key}\n")
    runtime.chmod(0o600)
    OVERRIDE.parent.mkdir(mode=0o755)
    mgr_unit = Path("/usr/lib/systemd/system/ovs-mgrd.service").read_text()
    start = next(line for line in mgr_unit.splitlines() if line.startswith("ExecStart="))
    OVERRIDE.write_text(f"[Service]\nExecStart=\n{start} --ovsdb-socket={OVS_RUN}/db.sock --ovsdb-file={OVS_DB}\n")
    run("systemctl", "daemon-reload")
    progress("prior-app-unit-configured")
    manager, web = DATABASES / "manager", DATABASES / "web"
    manager.mkdir(parents=True, mode=0o700)
    web.mkdir(mode=0o700)
    os.chown(web, account.pw_uid, account.pw_gid)
    password = "package-ci-" + secrets.token_hex(20)
    password_input = (password + "\n").encode()
    witness = None
    if guide_sha256 is not None:
        from guide_rehearsal import INITIALIZATION_PHASE, OPERATOR_GUIDE, accept_evidence, initialize_from_guide

        phase = guide_phase or INITIALIZATION_PHASE
        raw = reviewed_guide(OPERATOR_GUIDE, guide_sha256)
        witness = initialize_from_guide(raw, package, password_input, run, progress, phase=phase)
        accept_evidence(phase, guide_sha256, package, witness)
    else:
        mgrd = "/usr/libexec/ovs-mgrd"
        webd = ("runuser", "-u", ACCOUNT, "--", "/usr/libexec/ovs-webd")
        for cli, database, keys, milestone in (
                ((mgrd,), manager / "manager.db", "--init-auth-key", "prior-app-manager-data-initialized"),
                (webd, web / "web.db", "--init-session-key", "prior-app-web-data-initialized")):
            run(*cli, "--init-database", "--database", database)
            run(*cli, keys, "--database", database)
            progress(milestone)
        bootstrap_started = time.monotonic()
        run(mgrd, "--bootstrap-admin", "admin", "--database", manager / "manager.db", input_data=password_input)
        print(f"package fixture bootstrap elapsed ms: {int((time.monotonic() - bootstrap_started) * 1000)}", file=sys.stderr, flush=True)
        progress("prior-app-admin-initialized")
    run("systemctl", "enable", "--now", *UNITS)
    progress("prior-app-services-started")
    return password, witness


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *_args, **_kwargs):
        return None


def api(path, method="GET", body=None, cookie="", bearer="", csrf="", extra=None, *, timeout=5, trusted_cert=None):
    headers = {"Accept": "application/json", **(extra or {})}
    if body is not None:
        headers.update({"Content-Type": "application/json", "Origin": ORIGIN})
    if cookie:
        headers["Cookie"] = cookie
    if bearer:
        headers["Authorization"] = "Bearer " + bearer
    if csrf:
        headers["X-OVS-CSRF-Token"] = csrf
    payload = json.dumps(body).encode() if body is not None else None
    request = urllib.request.Request(ORIGIN + path, headers=headers, method=method, data=payload)
    tls = ssl.create_default_context(cafile=str(CONFIG / "tls/server.crt" if trusted_cert is None else trusted_cert))
    client = urllib.request.build_opener(NoRedirect(), urllib.request.ProxyHandler({}), urllib.request.HTTPSHandler(context=tls))
    try:
        response = client.open(request, timeout=timeout)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        return response.status, json.loads(response.read()), response.headers


def verify_ready(trusted_cert=None):
    def probe():
        try:
            status, runtime, _ = api("/readyz", trusted_cert=trusted_cert)
            return status == 200 and runtime.get("authentication_ready") is True
        except (OSError, ValueError):
            return False

    wait_until(probe, "TLS/IPC readiness unavailable")
    verify_daemons()


AUTH_IPC_OPERATIONS = {"login": "auth.authenticate", "elevation": "auth.reauthenticate", "token": "security.execute"}
AUTH_IPC_CLASSES = {"storage_busy", "storage_canceled", "storage_commit_unknown", "storage_unavailable",
                    "storage_not_found", "deadline_exceeded", "canceled", "domain_rejection", "transport_timeout", "ipc_queue_full"}


def auth_fixture_ipc_failure(step):
    try:
        journal = run("journalctl", "--boot=0", "--unit=ovs-mgrd.service", "--lines=24",
                      "--output=json", "--output-fields=MESSAGE", "--no-pager", timeout=4)
    except (OSError, RuntimeError, subprocess.TimeoutExpired):
        return
    if len(journal.stdout) > 64 << 10:
        return
    for line in reversed(journal.stdout.splitlines()):
        try:
            message = json.loads(line)["MESSAGE"]
            record = json.loads(message)
        except (KeyError, ValueError, TypeError, RecursionError):
            continue
        if not isinstance(record, dict) or record.get("msg") != "ipc_request_rejected" or record.get("operation") != AUTH_IPC_OPERATIONS[step]:
            continue
        reason, state = record.get("error_class"), record.get("request_state")
        if (isinstance(reason, str) and reason in AUTH_IPC_CLASSES and isinstance(state, str) and
                state in {"active", "deadline_exceeded", "canceled"}):
            print(f"package fixture auth IPC: {reason} {state}", file=sys.stderr, flush=True)
            break


def auth_fixture_request(step, expected, path, body, **options):
    exercise_stage(f"prior-app-{step}-started")
    started = time.monotonic()
    try:
        reply = api(path, "POST", body, timeout=20, **options)
    except (OSError, ValueError, http.client.HTTPException) as error:
        reason = error.reason if isinstance(error, urllib.error.URLError) else error
        categories = ((TimeoutError, "timeout"), (http.client.RemoteDisconnected, "eof"),
                      (ssl.SSLError, "tls"), (ValueError, "invalid-response"), (OSError, "io"))
        category = next((name for kind, name in categories if isinstance(reason, kind)), "http")
        elapsed = int((time.monotonic() - started) * 1000)
        print(f"package fixture auth transport: {category} {elapsed}", file=sys.stderr, flush=True)
        auth_fixture_ipc_failure(step)
        raise RuntimeError("fixture authentication request failed") from None
    exercise_stage(f"prior-app-{step}-reply")
    if reply[0] != expected:
        elapsed = int((time.monotonic() - started) * 1000)
        print(f"package fixture auth status: {reply[0]}", file=sys.stderr, flush=True)
        print(f"package fixture auth elapsed ms: {elapsed}", file=sys.stderr, flush=True)
        auth_fixture_ipc_failure(step)
        raise RuntimeError("fixture authentication request failed")
    return reply


def fresh_request_id():
    value = (int(time.time() * 1000) << 80) | secrets.randbits(80)
    value = (value & ~(15 << 76) & ~(3 << 62)) | (7 << 76) | (2 << 62)
    return str(uuid.UUID(int=value))


def seed_management(password):
    # Receive the bounded application response without replaying a request.
    _, session, headers = auth_fixture_request("login", 201, "/api/v1/sessions",
                                               {"provider": "local", "username": "admin", "password": password})
    cookie = headers["Set-Cookie"].split(";", 1)[0]
    _, elevated, _ = auth_fixture_request("elevation", 200, "/api/v1/session/reauthentication",
                                         {"password": password}, cookie=cookie, csrf=session["csrf_token"])
    request = fresh_request_id()
    epoch = elevated["request_epochs"]["management"]
    _, token, _ = auth_fixture_request("token", 201, "/api/v1/tokens",
                                      {"request_id": request, "name": "synthetic-package-fixture",
                                       "scopes": ["state.read", "requests.read", "access.tokens.self"],
                                       "expires_at": (datetime.now(timezone.utc) + timedelta(days=1)).isoformat()},
                                      cookie=cookie, csrf=elevated["csrf_token"],
                                      extra={"Idempotency-Key": request, "X-OVS-Request-Epoch": epoch})
    require(token.get("secret_available"), "fixture token creation failed")
    return {"cookie": cookie, "principal": session["principal_id"], "session_expires": session["expires_at"],
            "bearer": token["secret"], "request": request, "epoch": epoch}


def verify_management(credentials, trusted_cert=None):
    status, session, _ = api("/api/v1/session", cookie=credentials["cookie"], trusted_cert=trusted_cert)
    require(status == 200 and session["principal_id"] == credentials["principal"] and
            session["expires_at"] == credentials["session_expires"], "sealed web session or original expiry was lost")
    path = f"/api/v1/requests/{credentials['request']}?domain=management&epoch={credentials['epoch']}"
    status, receipt, _ = api(path, bearer=credentials["bearer"], trusted_cert=trusted_cert)
    require(status == 200 and receipt["request_id"] == credentials["request"] and
            receipt["request_epoch"] == credentials["epoch"] and receipt["resource_ref"], "original token or receipt was lost")
    return receipt["resource_ref"]


def write_json(path, value):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as file:
        json.dump(value, file, indent=2)
        file.write("\n")
        file.flush()
        os.fsync(file.fileno())


def package_summary(package):
    return {key: package[key] for key in ("sha256", "version", "commit")}


def require_inactive_units():
    require(all(output("systemctl", "show", "-p", "ActiveState", "--value", unit) == "inactive" for unit in UNITS),
            "application units must stay inactive at the package recovery boundary")


def upgrade_intent(candidate):
    return {"boot_id": BOOT_ID.read_text().strip(), "sha256": candidate["sha256"], "filename": candidate["path"].name}


def upgrade_worker(nonce, arch, path, sha256):
    candidate = inspect_package("deb", approved_package(path), sha256, arch)
    state = ROOT / nonce
    directory = state.lstat()
    require(state.resolve() == state and stat.S_ISDIR(directory.st_mode) and directory.st_uid == directory.st_gid == 0 and
            stat.S_IMODE(directory.st_mode) == 0o700, "untrusted upgrade worker state")
    intent = state / "upgrade-worker-intent.json"
    planned = upgrade_intent(candidate)
    require(0 < intent.lstat().st_size <= 512 and private_file(intent) and json.loads(intent.read_bytes()) == planned,
            "upgrade worker does not match the recorded intent")
    require_inactive_units()
    write_json(state / "upgrade-worker-attempt.json", planned)
    package_change("deb", "upgrade", candidate)
    # Terminate only this fixture process, after the package manager and reload returned.
    os.kill(os.getpid(), signal.SIGKILL)


def reconcile_upgrade(candidate, arch, configuration, stopped_data, archive):
    require_inactive_units()
    db_status = output("dpkg-query", "-W", r"-f=${Status}\t${Version}\t${Architecture}\n", NAME)
    require(db_status == f"install ok installed\t{candidate['package_version']}\t{arch}", "candidate Deb is not fully installed")
    installed_package(candidate)
    require(configuration_files() == configuration, "post-upgrade management configuration differs")
    require(not any(os.path.lexists(path + suffix) for path in stopped_data for suffix in ("-wal", "-shm", "-journal")) and
            data_files() == stopped_data, "post-upgrade stopped database pair differs")
    for source, identity in stopped_data.items():
        path = Path(source)
        image = archive / path.name
        require(file_identity(image) == [0, 0, 0o600, identity[3]] and checked_fixture_schema(image) == checked_fixture_schema(path),
                "post-upgrade sealed database pair differs")


def require_clean_application(state):
    import grp
    import pwd

    paths = [CONFIG, DATABASES, IPC.parent, OVERRIDE.parent, state, *(Path("/") / name for name in FILES)]
    require(not any(os.path.lexists(path) for path in paths), "application files or earlier fixture state already present")
    for lookup in (pwd.getpwnam, grp.getgrnam):
        try:
            lookup(ACCOUNT)
        except KeyError:
            continue
        raise RuntimeError("application account/group already exists")
    for unit in UNITS:
        require(run("systemctl", "show", "-p", "LoadState", "--value", unit, check=False).stdout.strip() == b"not-found",
                "application unit or override already present")


def install_clean(kind, package, *, progress=exercise_stage):
    progress("prior-install-started")
    package_change(kind, "install", package, progress=progress)
    installed_package(package, progress=progress)
    require(not CONFIG.exists() and not DATABASES.exists(), "package created mutable app state")
    require(run("getent", "passwd", ACCOUNT, check=False).returncode != 0, "package created application account")
    progress("prior-application-state-absent")
    require(all(run("systemctl", "is-active", unit, check=False).returncode != 0 and
                run("systemctl", "is-enabled", unit, check=False).stdout.strip() == b"disabled" for unit in UNITS),
            "package started or enabled application services")
    progress("prior-services-disabled")


def verify_installed_about(package, cookie, public_runtime):
    expected_build = {"version": package["version"], "source_revision": package["commit"]}
    status, about, _ = api("/api/v1/about", cookie=cookie)
    require(status == 200 and isinstance(about, dict) and about.get("resource_kind") == "about" and
            about.get("state") == "ready" and about.get("runtime_build") == expected_build,
            "installed About build differs from the reviewed candidate package")
    source = about.get("source", {})
    expected_source = {"provider_id": "ovs-webd", "authority": "matched-ipc-build", "freshness": "fresh", "confidence": "proven"}
    require(isinstance(source, dict) and all(source.get(key) == value for key, value in expected_source.items()) and
            isinstance(source.get("observed_at"), str) and
            re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?Z", source["observed_at"]),
            "installed About response lacks current peer-attested build evidence")

    anonymous_status, anonymous, _ = api("/api/v1/about")
    require(anonymous_status == 401 and isinstance(anonymous, dict) and "runtime_build" not in anonymous and
            isinstance(public_runtime, dict) and "runtime_build" not in public_runtime, "installed build evidence was returned without authorization")
    return {**expected_build, "authority": "matched-ipc-build", "authenticated_status": status,
            "anonymous_status": anonymous_status, "public_runtime_omits_build": True}


def candidate_fresh_install(args, host):
    from guide_rehearsal import FRESH_INITIALIZATION_PHASE, OPERATOR_GUIDE, exercise_fresh_support, exercise_fresh_token, verify_fresh_inventory

    require_clean_application(ROOT / args.nonce)
    package_query = ("dpkg-query", "--show", "--showformat=${db:Status-Abbrev} ${Version}", NAME)
    prior_record = run(*package_query, check=False)
    require(prior_record.returncode == 1 and not prior_record.stdout, "clean guest already has a native package record")
    candidate = inspect_package("deb", approved_package(args.candidate), args.candidate_sha256, host["arch"])
    package = package_summary(candidate)
    configuration, processes = ovs_config(), ovs_identity()
    native_root = fixture_ovs_root()

    def progress(stage):
        print(f"package fixture stage: candidate-fresh-{stage.removeprefix('prior-')}", file=sys.stderr, flush=True)

    progress("clean-state-verified")
    with watch_forwarding() as witness:
        install_clean("deb", candidate, progress=progress)
        require(output(*package_query).split() == ["ii", candidate["package_version"]], "fresh native package record differs")
        password, initialization = configure_application(args.operator_guide_sha256, package,
                                                         guide_phase=FRESH_INITIALIZATION_PHASE, progress=progress)
        verify_ready()
        live_status, live, _ = api("/healthz")
        ready_status, ready, _ = api("/readyz")
        runtime_status, runtime, _ = api("/api/v1/runtime")
        require(live_status == ready_status == runtime_status == 200 and live.get("state") == "alive" and
                all(value.get("state") == "ready" and value.get("authentication_ready") is True for value in (ready, runtime)),
                "fresh candidate did not expose trusted HTTPS liveness, readiness and runtime")
        progress("https-verified")

        _, session, headers = auth_fixture_request("login", 201, "/api/v1/sessions",
                                                   {"provider": "local", "username": "admin", "password": password})
        cookie = headers["Set-Cookie"].split(";", 1)[0]
        status, current, _ = api("/api/v1/session", cookie=cookie)
        require(status == 200 and current.get("principal_id") == session["principal_id"] and
                "inventory.read" in current.get("effective_capabilities", []), "fresh Local administrator identity differs")
        progress("session-verified")
        about = verify_installed_about(package, cookie, runtime)
        progress("about-verified")

        inventory = {}

        def current_inventory():
            status, result, _ = api("/api/v1/inventory", cookie=cookie)
            if status != 200 or result.get("reconciliation_state") != "confirmed" or result["source"]["freshness"] != "fresh":
                return False
            inventory.update(result)
            return True

        wait_until(current_inventory, "fresh candidate OVS inventory did not become current")
        pages, native = {}, {}
        for table, route in (("Bridge", "bridges"), ("Port", "ports"), ("Interface", "interfaces")):
            status, page, _ = api(f"/api/v1/{route}?limit=20", cookie=cookie)
            require(status == 200, f"fresh candidate could not read {table} inventory")
            pages[table] = page
            native[table] = {row["name"]: row["_uuid"][1] for row in ovs_rows(table, "_uuid,name")}
        topology = verify_fresh_inventory(inventory, pages, native, native_root)
        progress("inventory-verified")
        port = next(row for row in pages["Port"]["items"] if row["name"] == "ci-pkg-in")
        guide = reviewed_guide(OPERATOR_GUIDE, args.operator_guide_sha256)
        scoped_token = exercise_fresh_token(guide, package, api,
                                            credentials=(cookie, password, current), observed_port=port,
                                            request_id=fresh_request_id)
        progress("scoped-token-verified")
        status, active, _ = api("/api/v1/session", cookie=cookie)
        require(status == 200 and active.get("principal_id") == current["principal_id"],
                "fresh guide lost the original Local administrator context")
        support = exercise_fresh_support(guide, package, api, cookie=cookie, session=active,
                                         arch=host["arch"], request_id=fresh_request_id)
        progress("support-bundle-verified")
        require(ovs_config() == configuration and ovs_identity() == processes and fixture_ovs_root() == native_root,
                "fresh candidate guide rehearsal changed the isolated OVS instance")

    print(json.dumps({
        "host": host, "boot_id": BOOT_ID.read_text().strip(), "format": "deb", "candidate": package,
        "candidate_initialization": initialization, "candidate_scoped_token": scoped_token,
        "package_absent_before_install": True,
        "tls_verified": True, "healthz": 200, "readyz": 200, "runtime": 200, "local_login": 201, "current_session": 200,
        "candidate_about": about, "candidate_support_bundle": support, "current_inventory": topology,
        "ovs_version": output("ovs-vswitchd", "--version").splitlines()[0],
        "ovs_config_sha256": configuration, "forwarding_samples": witness["samples"],
    }))


def exercise(args, arch, host):
    import pwd

    state = ROOT / args.nonce
    checker = None
    alma_pilot = (host["distribution"], host["release"]) == ("almalinux", "9.9")
    require(alma_pilot == (args.sqlite_checker_sha256 is not None), "fixture SQLite checker must match the reviewed Alma pilot")
    if alma_pilot:
        checker = prepare_schema_checker(args.sqlite_checker_sha256)
        exercise_stage("schema-checker-verified")
    require_clean_application(state)
    exercise_stage("clean-guest-verified")
    kind = args.format
    prior = inspect_package(kind, approved_package(args.prior), args.prior_sha256, arch)
    exercise_stage("prior-artifact-verified")
    candidate = inspect_package(kind, approved_package(args.candidate), args.candidate_sha256, arch)
    require(prior["version"] != candidate["version"] and prior["sha256"] != candidate["sha256"],
            "two distinct supported release versions are needed")
    exercise_stage("candidate-artifact-verified")
    config = ovs_config()
    exercise_stage("ovs-configuration-verified")
    processes = ovs_identity()
    exercise_stage("ovs-processes-verified")
    forwarding()
    print("package fixture stage: ovs-baseline-verified", file=sys.stderr, flush=True)
    report = {"host": host, "format": kind, "prior": package_summary(prior), "candidate": package_summary(candidate),
              "candidate_file": candidate["path"].name, "boot_id_before": BOOT_ID.read_text().strip(),
              "ovs_config_sha256": config, "ovs_processes": processes,
              "ovs_version": output("ovs-vswitchd", "--version").splitlines()[0], "stages": []}
    exercise_stage("prior-report-ready")

    def checkpoint(stage, witness):
        require(not witness["errors"], "package lifecycle altered OVS")
        if stage == "prior-installed":
            exercise_stage("prior-forwarding-witness-clean")
        if stage == "manager-schema-admission-verified":
            exercise_stage("schema-forwarding-witness-clean")
        require(ovs_config() == config and ovs_identity() == processes, "package lifecycle altered OVS")
        report["stages"].append(stage)
        print(f"package fixture stage: {stage}", file=sys.stderr, flush=True)

    state.mkdir(mode=0o700)
    with watch_forwarding() as witness:
        install_clean(kind, prior)
        checkpoint("prior-installed", witness)

        password, guide_witness = configure_application(args.operator_guide_sha256, report["prior"])
        verify_ready()
        if guide_witness is not None:
            report["operator_guide_initialization"] = guide_witness
        exercise_stage("prior-app-tls-ipc-ready")
        credentials = seed_management(password)
        exercise_stage("prior-app-credentials-seeded")
        original_token = verify_management(credentials)
        original_config = configuration_files()
        account = pwd.getpwnam(ACCOUNT)
        checkpoint("operator-bootstrap-verified", witness)

        run("systemctl", "stop", *reversed(UNITS))
        exercise_stage("pre-upgrade-services-stopped")
        archive = state / "prior-data"
        archive.mkdir(mode=0o700)
        exercise_stage("pre-upgrade-archive-created")
        prior_hashes = {}
        stopped_data = data_files(progress=exercise_stage)
        for source in map(Path, stopped_data):
            image = archive / source.name
            phase = f"pre-upgrade-{source.stem}"
            prior_hashes[image] = snapshot_stopped_database(source, image, progress=exercise_stage, phase=phase)
            exercise_stage(f"{phase}-snapshot-verified")
        exercise_stage("pre-upgrade-pair-snapshotted")
        versions = {image.name: checked_fixture_schema(image, checker) for image in prior_hashes}
        prior_schema = versions["manager.db"]
        checkpoint("pre-upgrade-pair-verified", witness)
        if args.verify_post_upgrade_recovery:
            write_json(state / "upgrade-worker-intent.json", upgrade_intent(candidate))
            worker = run(sys.executable, "-I", "-B", SCRIPT_DIR / "lifecycle_vm.py", "upgrade-worker", "--nonce", args.nonce,
                         "--candidate", candidate["path"], "--candidate-sha256", candidate["sha256"], timeout=240, check=False)
            require(worker.returncode == -signal.SIGKILL and not worker.stdout, "upgrade worker did not lose its result at the expected boundary")
            reconcile_upgrade(candidate, arch, original_config, stopped_data, archive)
            # One sample may already be in flight when reconciliation finishes.
            samples = witness["samples"]
            wait_until(lambda: witness["samples"] >= samples + 2 or witness["errors"], "no fresh forwarding sample before service start", timeout=15)
            require(not witness["errors"] and ovs_config() == config and ovs_identity() == processes, "upgrade recovery altered OVS")
            report["post_upgrade_recovery"] = "worker-terminated-after-deb-commit"
        else:
            package_change(kind, "upgrade", candidate)
            installed_package(candidate)
            require(configuration_files() == original_config, "upgrade altered management configuration")
            require(all(run("systemctl", "is-active", unit, check=False).returncode != 0 for unit in UNITS), "upgrade started application services")
        run("systemctl", "start", *UNITS)
        verify_ready()
        require(verify_management(credentials) == original_token, "upgrade changed token identity")
        checkpoint("candidate-upgrade-verified", witness)

        exercise_stage("schema-services-stopping")
        try:
            run("systemctl", "stop", *reversed(UNITS))
        except subprocess.TimeoutExpired:
            exercise_stage("schema-services-stop-timeout")
            raise
        exercise_stage("schema-services-stopped")
        compatibility = state / "compatibility-probe"
        compatibility.mkdir(mode=0o700)
        report["manager_schema_compatibility"] = verify_prior_manager_schema(
            prior, DATABASES / "manager/manager.db", prior_schema, compatibility, checker)
        require(all(file_identity(path) == [0, 0, 0o600, checksum] for path, checksum in prior_hashes.items()),
                "package upgrade changed the sealed prior fixture copies")
        exercise_stage("schema-prior-pair-unchanged")
        checkpoint("manager-schema-admission-verified", witness)
        saved = data_files()
        package_change(kind, "remove", candidate)
        require(not any(os.path.lexists(Path("/") / name) for name in FILES), "remove left package-owned files")
        require(configuration_files() == original_config and data_files() == saved and pwd.getpwnam(ACCOUNT) == account,
                "remove altered persistent application state")
        checkpoint("default-removal-preserved-state", witness)

        package_change(kind, "install", candidate)
        installed_package(candidate)
        require(configuration_files() == original_config and data_files() == saved, "reinstall altered persistent application state")
        require(all(run("systemctl", "is-active", unit, check=False).returncode != 0 for unit in UNITS), "reinstall started application services")
        # Re-establish explicit boot intent if the package manager removed dangling enable links.
        run("systemctl", "enable", "--now", *UNITS)
        verify_ready()
        require(verify_management(credentials) == original_token, "reinstall changed token identity")
        checkpoint("reinstall-verified", witness)

    forwarding()
    report["forwarding_samples"] = witness["samples"]
    report["configuration"] = original_config
    report["original_token_ref"] = original_token
    write_json(state / "credentials.json", credentials)
    if getattr(args, "verify_restore_install", False):
        write_json(state / "restore-install-login.json", {"password": password, "previous": credentials})
    write_json(state / "before-reboot.json", report)
    print(json.dumps({key: value for key, value in report.items() if key != "configuration"}, indent=2))


def verify_reboot(nonce, native, arch):
    state = ROOT / nonce
    paths = (state / "before-reboot.json", state / "credentials.json")
    require(state.resolve() == state and all(private_file(path) for path in paths), "private pre-reboot package evidence missing")
    evidence, credentials = (json.loads(path.read_bytes()) for path in paths)
    boot = BOOT_ID.read_text().strip()
    require(boot and boot != evidence["boot_id_before"], "reboot has not been observed")
    print("package fixture stage: reboot-identity-verified", file=sys.stderr, flush=True)
    kind = evidence["format"]
    require(kind in (native, "tar"), "format is outside this VM's acceptance cell")
    path = approved_package(ROOT / "artifacts" / evidence["candidate_file"])
    candidate = inspect_package(kind, path, evidence["candidate"]["sha256"], arch)
    require(package_summary(candidate) == evidence["candidate"], "post-boot candidate identity changed")
    installed_package(candidate)
    require(ovs_config() == evidence["ovs_config_sha256"], "OVS configuration changed across reboot")
    ovs_processes = ovs_identity()
    require(configuration_files() == evidence["configuration"], "management configuration changed across reboot")
    require(all(output("systemctl", "is-enabled", unit) == "enabled" for unit in UNITS), "app bootstrap boot intent was lost")
    verify_ready()
    require(verify_management(credentials) == evidence["original_token_ref"], "token after reboot has different identity")
    forwarding()
    print("package fixture stage: boot-forwarding-verified", file=sys.stderr, flush=True)
    evidence.update({"boot_id_after": boot, "boot_forwarding": True, "boot_ovs_processes": ovs_processes})
    write_json(state / "after-reboot.json", evidence)
    paths[1].unlink()
    print(json.dumps({key: value for key, value in evidence.items() if key != "configuration"}, indent=2))


def check_restore_isolation(expected):
    result = run(RESTORE_CHECK, "--check-offline-restore-isolation", check=False, timeout=25)
    failures = [entry for entry in map(json.loads, result.stderr.splitlines())
                if entry.get("msg") == "restore_isolation_check_failed"]
    if isinstance(expected, str):
        valid = result.returncode == 1 and not result.stdout and [entry.get("code") for entry in failures] == [expected]
    else:
        valid = result.returncode == 0 and json.loads(result.stdout) == {"status": "isolated", "pending_install": expected}
    if not valid:
        for entry in failures:
            code, scope = entry.get("code", ""), entry.get("scope", "pair_gate")
            if re.fullmatch(r"RESTORE_[A-Z_]{1,48}", code) and re.fullmatch(r"[a-z_]{1,32}", scope):
                print(f"package fixture restore preflight: {code} {scope}", file=sys.stderr, flush=True)
        raise RuntimeError("offline restore preflight result differs")


def persistent_restore_masks():
    masks = {}
    for unit in UNITS:
        path = Path("/etc/systemd/system") / unit
        info = path.lstat()
        require(stat.S_ISLNK(info.st_mode) and info.st_uid == 0 and info.st_nlink == 1 and os.readlink(path) == "/dev/null",
                "expected a root-owned persistent service mask")
        require(run("systemctl", "start", unit, check=False).returncode != 0, "masked management service could start")
        masks[unit] = info.st_ino
    require_inactive_units()
    return masks


def restore_slot_state():
    stores = data_files()
    for name in list(stores):
        require(not any(os.path.lexists(name + suffix) for suffix in ("-wal", "-shm", "-journal")),
                "stopped database still has a recovery sidecar")
        guard = Path(name + ".lock")
        stores[name].append(Path(name).stat().st_ino)
        stores[str(guard)] = [*file_identity(guard), guard.stat().st_ino]
    return stores


def restore_web_directory():
    import errno

    path = DATABASES / "web"
    info = path.lstat()
    require(stat.S_ISDIR(info.st_mode) and stat.S_IMODE(info.st_mode) == 0o700, "unexpected Web directory mode")
    attributes = {}
    for key in ("security.selinux", "system.posix_acl_access", "system.posix_acl_default"):
        try:
            attributes[key] = digest(os.getxattr(path, key, follow_symlinks=False))
        except OSError as error:
            if error.errno not in (errno.ENODATA, errno.ENOTSUP):
                raise
            attributes[key] = None
    return {"uid": info.st_uid, "gid": info.st_gid, "inode": info.st_ino, "mode": stat.S_IMODE(info.st_mode),
            "attributes": attributes}


def expect_web_database_access(allowed):
    sample = run("runuser", "-u", ACCOUNT, "--", "/usr/bin/head", "-c", "16", DATABASES / "web/web.db", check=False)
    if allowed:
        require(sample.returncode == 0 and sample.stdout == b"SQLite format 3\0", "Web owner could not open its restored directory")
    else:
        require(sample.returncode == 1 and not sample.stdout and b"Permission denied" in sample.stderr,
                "Web owner could open a database in custody")


def check_restore_custody(action, identity, expected, *, refused=False):
    result = run(RESTORE_CHECK, "--offline-restore-custody", action, "--restore-custody-id", identity,
                 check=False, timeout=130)
    failures = [entry for entry in map(json.loads, result.stderr.splitlines()) if entry.get("msg") == "restore_custody_failed"]
    if refused:
        valid = result.returncode == 1 and not result.stdout and [entry.get("code") for entry in failures] == [expected]
    else:
        valid = result.returncode == 0 and json.loads(result.stdout) == {"id": identity, "status": expected}
    if not valid:
        for entry in failures:
            code, scope = entry.get("code", ""), entry.get("scope", "custody")
            if re.fullmatch(r"RESTORE_[A-Z_]{1,48}|STORAGE_COMMIT_UNKNOWN", code) and re.fullmatch(r"[a-z_]{1,32}", scope):
                print(f"package fixture restore preflight: {code} {scope}", file=sys.stderr, flush=True)
        raise RuntimeError("offline restore directory custody result differs")


def managed_manager_key_state(web_group):
    manager_key = DATABASES / "manager/auth.key"
    metadata = manager_key.lstat()
    require(metadata.st_size == 32 and metadata.st_nlink == 1, "Manager authentication key file identity changed")
    identity = file_identity(manager_key)
    # The packaged unit owns its StateDirectory as root:ovs-webui-web.
    require(web_group > 0 and identity[:3] == [0, web_group, 0o600], "Manager authentication key custody changed")
    require(run("runuser", "-u", ACCOUNT, "--", "/usr/bin/test", "-r", manager_key, check=False).returncode == 1,
            "Web account could access the Manager authentication key")
    return identity


def managed_key_state():
    import pwd

    account = pwd.getpwnam(ACCOUNT)
    identities = {"manager_auth_key": managed_manager_key_state(account.pw_gid)}
    for name, files in (("tls-keys", ("active", "key-01")),
                        ("session-keys", ("active", "key-01", "key-02"))):
        directory = DATABASES / "web" / name
        meta = directory.lstat()
        require(stat.S_ISDIR(meta.st_mode) and (meta.st_uid, meta.st_gid, stat.S_IMODE(meta.st_mode)) ==
                (account.pw_uid, account.pw_gid, 0o700) and sorted(os.listdir(directory)) == list(files),
                "Web owner key ring layout changed")
        require(all((directory / file).lstat().st_size == (2 if file == "active" else 32) for file in files),
                "Web owner key ring file size changed")
        pairs = {file: file_identity(directory / file) for file in files}
        require(all(identity[:3] == [account.pw_uid, account.pw_gid, 0o600] for identity in pairs.values()),
                "Web owner key ring file metadata changed")
        identities[name] = pairs
    return identities


def require_managed_keys_held():
    for name in ("tls-keys", "session-keys"):
        key = DATABASES / "web" / name / "active"
        require(run("runuser", "-u", ACCOUNT, "--", "/usr/bin/test", "-r", key, check=False).returncode == 1,
                "Web owner could open a key ring during root custody")


def managed_trust(state, plan):
    trust = state / "restore-managed-cert.pem"
    require(private_file(trust) and file_identity(trust)[3] == plan["console_certificate_sha256"] and
            file_identity(CONFIG / "runtime.env") == plan["runtime"] and managed_key_state() == plan["keys"],
            "managed TLS trust, configuration or owner key custody changed")
    return trust


def verify_managed_peer(trust, expected_sha256):
    context = ssl.create_default_context(cafile=str(trust))
    with socket.create_connection(("127.0.0.1", 18443), timeout=5) as connection:
        with context.wrap_socket(connection, server_hostname="127.0.0.1") as secured:
            require(secured.version() == "TLSv1.3" and digest(secured.getpeercert(binary_form=True)) == expected_sha256,
                    "managed HTTPS did not serve the exact verified identity")


def managed_admin_authority(cookie, principal, session, trust):
    from guide_rehearsal import UUID4

    require(isinstance(principal, str) and re.fullmatch(UUID4, principal) and session.get("principal_id") == principal,
            "managed TLS session has a different administrator identity")
    status, user, _ = api(f"/api/v1/users/{principal}", cookie=cookie, trusted_cert=trust)
    roles, capabilities = user.get("role_ids"), session.get("effective_capabilities")
    epoch = session.get("request_epochs", {}).get("management")
    require(status == 200 and user.get("id") == principal and user.get("username") == "admin" and user.get("disabled") is False and
            isinstance(roles, list) and roles and all(isinstance(role, str) and re.fullmatch(UUID4, role) for role in roles) and
            isinstance(capabilities, list) and all(isinstance(capability, str) for capability in capabilities) and
            {"access.users.manage", "access.roles.manage", "access.tls.manage", "inventory.read"}.issubset(capabilities) and
            isinstance(epoch, str) and re.fullmatch(UUID4, epoch), "managed TLS administrator authority is unproven")
    return {"roles": sorted(roles), "capabilities": sorted(capabilities), "epoch": epoch}


def verify_renewed_admin(original, current):
    require(current == {**original, "epoch": current["epoch"]} and current["epoch"] != original["epoch"],
            "restored administrator roles, effective capabilities or management epoch differ")


def managed_tls_stage(stage):
    print(f"package fixture stage: {stage}", file=sys.stderr, flush=True)


def prepare_managed_guide_tls(state, host, lifecycle, guide_sha256):
    from guide_restore import TLS_GUIDE, initialize_managed_tls

    managed_tls_stage("managed-tls-source-review-started")
    require(configuration_files() == lifecycle["configuration"], "managed guide source configuration changed")
    candidate = installed_guide_candidate(state, host)
    with watch_forwarding():
        managed_tls_stage("managed-tls-guide-read-started")
        witness, certificate = initialize_managed_tls(
            reviewed_guide(TLS_GUIDE, guide_sha256), candidate, ORIGIN, run, progress=managed_tls_stage,
        )
        managed_tls_stage("managed-tls-trust-file-started")
        certificate_sha256 = digest(ssl.PEM_cert_to_DER_cert(certificate.decode("ascii")))
        trust = state / "restore-managed-cert.pem"
        fd = os.open(trust, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, "wb") as output:
            output.write(certificate)
            output.flush()
            os.fsync(output.fileno())
        managed_tls_stage("managed-tls-runtime-configuration-started")
        runtime = CONFIG / "runtime.env"
        text = runtime.read_text()
        for option, fixture_file in (("TLS_CERT", "server.crt"), ("TLS_KEY", "server.key")):
            original = f"{option}={CONFIG / 'tls' / fixture_file}\n"
            require(text.count(original) == 1, "unexpected static TLS setting in the fixture")
            text = text.replace(original, f"{option}=\n")
        runtime.write_text(text)
        managed_tls_stage("managed-tls-key-custody-started")
        keys = managed_key_state()
        managed_tls_stage("managed-tls-units-starting")
        run("systemctl", "start", *UNITS, timeout=45)
        try:
            managed_tls_stage("managed-tls-trust-readiness-started")
            verify_ready(trust)
            managed_tls_stage("managed-tls-peer-identity-started")
            verify_managed_peer(trust, certificate_sha256)
            managed_tls_stage("managed-tls-prior-session-started")
            secrets_file = state / "restore-install-login.json"
            require(private_file(secrets_file), "missing prior verified credentials")
            prior = json.loads(secrets_file.read_bytes())["previous"]
            require(verify_management(prior, trust) == lifecycle["original_token_ref"],
                    "switching the disposable guest to managed TLS changed the previously verified token")
            managed_tls_stage("managed-tls-admin-authority-started")
            status, session, _ = api("/api/v1/session", cookie=prior["cookie"], trusted_cert=trust)
            require(status == 200, "managed TLS administrator session unavailable")
            authority = managed_admin_authority(prior["cookie"], prior["principal"], session, trust)
            require(authority["epoch"] == prior["epoch"], "managed TLS changed the original management epoch")
            managed_tls_stage("managed-tls-units-stopping")
        finally:
            run("systemctl", "stop", *reversed(UNITS))
        require_inactive_units()
        managed_tls_stage("managed-tls-units-stopped")
        require(managed_key_state() == keys and ovs_config() == lifecycle["ovs_config_sha256"],
                "managed TLS initialization changed owner keys or OVS configuration")
    managed_tls_stage("managed-tls-initialization-verified")
    witness["certificate_sha256"] = certificate_sha256
    return {"witness": witness, "runtime": file_identity(runtime), "keys": keys,
            "console_certificate_sha256": digest(certificate), "authority": authority}


def prepare_restore_isolation_trial(nonce, arch, host, tls_guide_sha256=None):
    import fcntl

    state = ROOT / nonce
    boot = BOOT_ID.read_text().strip()
    previous = state / "after-reboot.json"
    require((host["distribution"], host["release"]) == ("ubuntu", "24.04") and private_file(previous),
            "restore trial requires an accepted isolated Ubuntu package boot")
    lifecycle = json.loads(previous.read_bytes())
    require(lifecycle["boot_id_after"] == boot and lifecycle["host"]["arch"] == arch and lifecycle["format"] == "deb" and
            lifecycle["boot_forwarding"] is True and not os.path.lexists(RESTORE_PENDING),
            "restore trial must follow the exact completed DEB lifecycle")

    if tls_guide_sha256 is not None:
        managed_tls_stage("managed-tls-restore-preflight-started")
    check_restore_isolation("RESTORE_SERVICE_EXCLUSION_UNPROVEN")
    run("systemctl", "stop", *reversed(UNITS))
    require_inactive_units()
    managed = None
    if tls_guide_sha256 is not None:
        managed = prepare_managed_guide_tls(state, host, lifecycle, tls_guide_sha256)
    stores = restore_slot_state()
    # Only the override made by this VM's lifecycle harness is moved; the
    # package's original unit files are the objects qualified by the preflight.
    require(file_identity(OVERRIDE) == lifecycle["configuration"][str(OVERRIDE)], "unexpected VM unit override")
    OVERRIDE.rename(state / "restore-isolation-lifecycle-override.conf")
    run("systemctl", "mask", "--runtime", *UNITS)
    check_restore_isolation("RESTORE_SERVICE_EXCLUSION_UNPROVEN")
    run("systemctl", "unmask", "--runtime", *UNITS)
    print("package fixture stage: restore-isolation-negative-cases-verified", file=sys.stderr, flush=True)

    run("systemctl", "mask", *UNITS)
    print("package fixture stage: restore-isolation-masks-installed", file=sys.stderr, flush=True)
    check_restore_isolation(False)
    print("package fixture stage: restore-isolation-fresh-preflight-verified", file=sys.stderr, flush=True)
    masks = persistent_restore_masks()
    directory = os.open(DATABASES, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(directory, fcntl.LOCK_SH | fcntl.LOCK_NB)
        check_restore_isolation("RESTORE_INSTALL_BUSY")
    finally:
        os.close(directory)
    print("package fixture stage: restore-isolation-persistent-masks-verified", file=sys.stderr, flush=True)

    original_web = restore_web_directory()
    expect_web_database_access(True)
    custody = str(uuid.uuid4())
    with (DATABASES / "web/web.db").open("rb"):
        check_restore_custody("hold", custody, "RESTORE_CUSTODY_UNAVAILABLE", refused=True)
    require(not os.path.lexists(RESTORE_PENDING) and restore_web_directory() == original_web,
            "a competing database descriptor changed directory custody")
    print("package fixture stage: restore-custody-competing-descriptor-verified", file=sys.stderr, flush=True)
    check_restore_custody("hold", custody, "held")
    expect_web_database_access(False)
    require(restore_web_directory() == {**original_web, "uid": 0, "gid": 0}, "Web directory custody altered recorded metadata")
    if managed is not None:
        require_managed_keys_held()
    print("package fixture stage: restore-custody-held", file=sys.stderr, flush=True)
    check_restore_isolation(True)
    require(restore_slot_state() == stores and ovs_config() == lifecycle["ovs_config_sha256"], "isolation trial altered live state")
    forwarding()
    write_json(state / "restore-isolation-trial.json",
               {"before_boot_id": boot, "state_inode": DATABASES.stat().st_ino, "masks": masks, "stores": stores,
                "pending": file_identity(RESTORE_PENDING), "ovs_config": lifecycle["ovs_config_sha256"],
                "custody": custody, "original_web": original_web, **({"managed_tls": managed} if managed is not None else {})})
    os.sync()
    print("package fixture stage: restore-isolation-prepared", file=sys.stderr, flush=True)


def verify_restore_isolation_trial(nonce, host):
    path = ROOT / nonce / "restore-isolation-trial.json"
    require((host["distribution"], host["release"]) == ("ubuntu", "24.04") and private_file(path),
            "missing private pre-reboot isolation evidence")
    planned = json.loads(path.read_bytes())
    boot = BOOT_ID.read_text().strip()
    require(boot != planned["before_boot_id"], "restore trial did not observe a new boot")
    print("package fixture stage: restore-isolation-boot-verified", file=sys.stderr, flush=True)
    check_restore_isolation(True)
    print("package fixture stage: restore-isolation-preflight-verified", file=sys.stderr, flush=True)
    require(persistent_restore_masks() == planned["masks"] and DATABASES.stat().st_ino == planned["state_inode"] and
            file_identity(RESTORE_PENDING) == planned["pending"] and restore_slot_state() == planned["stores"],
            "persistent exclusion or the stopped database pair changed")
    custody, original_web = planned["custody"], planned["original_web"]
    check_restore_custody("verify", custody, "held")
    require(restore_web_directory() == {**original_web, "uid": 0, "gid": 0}, "Web directory custody changed across reboot")
    expect_web_database_access(False)
    if "managed_tls" in planned:
        require_managed_keys_held()
    print("package fixture stage: restore-custody-reopened", file=sys.stderr, flush=True)
    require(ovs_config() == planned["ovs_config"], "OVS configuration changed across the isolation reboot")
    forwarding()
    check_restore_custody("release", custody, "released")
    check_restore_custody("release", custody, "released")
    check_restore_isolation(False)
    require(not os.path.lexists(RESTORE_PENDING) and restore_web_directory() == original_web and
            restore_slot_state() == planned["stores"] and private_file(DATABASES / f"restore-custody-release-{custody}"),
            "directory release or its durable receipt differs")
    expect_web_database_access(True)
    require(ovs_config() == planned["ovs_config"], "directory release changed OVS configuration")
    forwarding()
    print("package fixture stage: restore-custody-released", file=sys.stderr, flush=True)
    print(json.dumps({
        "isolation": {"before_boot_id": planned["before_boot_id"], "after_boot_id": boot, "persistent_masks": True,
                      "pending_marker_preserved": True, "closed_database_pair_preserved": True, "ovs_forwarding": True},
        "custody": {"ownership_survived_reboot": True, "web_access_denied_while_held": True, "original_metadata_restored": True,
                    "lease_conflict_refused_before_pending": True, "release_retry_verified": True},
    }))


def restore_install_stage(name):
    print(f"package fixture stage: restore-install-{name}", file=sys.stderr, flush=True)


def restore_install_action(*args, refused=None, timeout=120):
    result = run(RESTORE_CHECK, *args, check=False, timeout=timeout)
    if refused is None and result.returncode == 0:
        return json.loads(result.stdout)
    codes, failures = [], []
    for line in result.stderr.splitlines():
        try:
            error = json.loads(line)
        except ValueError:
            continue
        if not isinstance(error, dict):
            continue
        code, scope = error.get("code", ""), error.get("scope", "install")
        codes.append((code, scope))
        if error.get("msg") in ("restore_install_failed", "reconciliation_failed"):
            failures.append(code)
    if refused is not None and result.returncode == 1 and not result.stdout and failures == [refused]:
        return None
    for code, scope in codes:
        if re.fullmatch(r"RESTORE_[A-Z_]{1,48}|STORAGE_COMMIT_UNKNOWN|OVSDB_NOT_OBSERVED|"
                        r"OVSDB_RECONCILIATION_EVIDENCE_UNAVAILABLE|RECONCILIATION_EVIDENCE_CHANGED", code) and re.fullmatch(r"[a-z_]{1,32}", scope):
            print(f"package fixture restore preflight: {code} {scope}", file=sys.stderr, flush=True)
    raise RuntimeError("offline restore install command result differs")


def restore_inventory():
    path = DATABASES / "manager/manager.db"
    with closing(sqlite3.connect(path.as_uri() + "?mode=ro&immutable=1", uri=True)) as connection:
        row = connection.execute("SELECT i.generation, i.state, i.restore_required, a.epoch FROM inventory_state i "
                                 "JOIN auth_state a ON a.singleton=i.singleton WHERE i.singleton=1").fetchone()
    require(row is not None and all(uuid.UUID(row[index]).version == 4 for index in (0, 3)), "fixture inventory or auth epoch missing")
    return row


def fixture_ovs_root():
    rows = json.loads(output("ovs-vsctl", "--timeout=5", f"--db=unix:{OVS_RUN}/db.sock",
                             "--format=json", "--columns=_uuid", "list", "Open_vSwitch"))["data"]
    [[(kind, identity)]] = rows
    require(kind == "uuid" and str(uuid.UUID(identity)) == identity, "unexpected fixture OVSDB root")
    return identity


def require_fixture_ovs_file_handle():
    pid, _ = ovs_identity()[0]
    process = Path(f"/proc/{pid}")
    status = (process / "status").read_text()
    require(re.search(r"^Uid:\s+0\s+0\s+0\s+0\s*$", status, re.M), "OVSDB service does not run as root")
    target = OVS_DB.stat()
    for fd in (process / "fd").iterdir():
        try:
            opened = fd.stat()
        except FileNotFoundError:
            continue
        if (opened.st_dev, opened.st_ino) == (target.st_dev, target.st_ino):
            return
    raise RuntimeError("real OVSDB service does not hold the expected conf.db inode")


def prepared_install_source(state, nonce, stage_id, label, web_gid, guide=None, *, managed_tls=False):
    prepared = Path("/var/tmp") / f"ovs-webui-restore-{nonce}-{label}"
    prepared.mkdir(mode=0o700)
    os.chown(prepared, 0, web_gid)
    prepared.chmod(0o710)
    common = ["--restore-stage-root", str(state / "restore-sealed"), "--restore-destination-root", str(prepared)]
    for kind, daemon in (("manager", "ovs-mgrd"), ("web", "ovs-webd")):
        common.extend((f"--restore-{kind}-sha256", file_identity(Path("/usr/libexec") / daemon)[3]))
    keys = ["--restore-manager-auth-key", str(DATABASES / "manager/auth.key")]
    if managed_tls:
        keys.extend(("--restore-web-session-keys", str(DATABASES / "web/session-keys"),
                     "--restore-web-tls-keys", str(DATABASES / "web/tls-keys")))
    else:
        keys.extend(("--restore-web-session-key", str(DATABASES / "web/session.key")))
    keys.extend(("--restore-public-origin", ORIGIN))
    verify = ["--verify-fresh-restore-stage", stage_id, *common]
    if guide is None:
        manifest = restore_install_action("--prepare-fresh-restore-stage", stage_id, *common, *keys, timeout=195)
    else:
        from guide_restore import SOURCE

        values = dict(zip(SOURCE[1::2], common[1::2]))
        values.update({"$" + flag.removeprefix("--restore-").replace("-", "_"): value
                       for flag, value in zip(keys[::2], keys[1::2])})
        values["$stage_id"] = stage_id
        manifest = guide.run("prepare", values, restore_install_action, timeout=195)
    require(manifest["stage_id"] == stage_id and manifest["state"] == "offline-prepared" and
            manifest["ovs_reconciliation_required"] is True,
            "prepared restore did not bind the sealed stage and future OVS reconciliation")
    observed = restore_install_action(*verify) if guide is None else guide.run("verify-source", values, restore_install_action)
    require(observed == manifest,
            "prepared restore did not pass independent verification")
    return verify, {kind: manifest[kind]["sha256"] for kind in ("manager", "web")}


def begin_restore_install(source, current, desired, guide=None):
    identity = str(uuid.uuid4())
    if guide is None:
        check_restore_custody("hold", identity, "held")
    else:
        from guide_restore import SOURCE

        values = {"$restore_id": identity, "$stage_id": source[1], **dict(zip(SOURCE[1::2], source[3::2]))}
        guide.run("hold", values, restore_install_action, timeout=130)
        guide.run("verify-held", values, restore_install_action, timeout=130)
    expect_web_database_access(False)
    if guide is None:
        review = restore_install_action("--offline-restore-install", "review", "--restore-custody-id", identity, *source)
    else:
        review = guide.run("review", values, restore_install_action)
    checksum = review["review_sha256"]
    require(review["id"] == identity and review["status"] == "reviewed" and re.fullmatch(r"[a-f0-9]{64}", checksum),
            "in-place restore review does not match directory custody")
    for kind, digest in desired.items():
        path = str(DATABASES / kind / f"{kind}.db")
        require(review[f"{kind}_before_sha256"] == current[path][3] and review[f"{kind}_prepared_sha256"] == digest,
                "the install review does not bind the exact before and prepared images")
    options = ["--restore-custody-id", identity, "--restore-install-review-sha256", checksum]
    restore_install_action("--offline-restore-install", "advance", *options[:-1], "0" * 64, refused="RESTORE_INSTALL_CONFLICT")
    require(restore_slot_state() == current, "an unreviewed digest changed the current pair")
    return options


def advance_restore_install(options, action, expected):
    receipt = restore_install_action("--offline-restore-install", action, *options)
    require(receipt["id"] == options[1] and receipt["review_sha256"] == options[-1] and receipt["status"] == expected,
            "in-place restore has an unexpected terminal or intermediate receipt")
    return receipt


def advance_with_lost_restore_report(options):
    with open("/dev/full", "wb", buffering=0) as sink:
        result = subprocess.run([RESTORE_CHECK, "--offline-restore-install", "advance", *options],
                                stdout=sink, stderr=subprocess.PIPE, check=False, timeout=120)
    failures = [entry for entry in map(json.loads, result.stderr.splitlines()) if entry.get("msg") == "restore_install_failed"]
    require(result.returncode == 1 and [entry.get("code") for entry in failures] == ["RESTORE_INSTALL_REPORT_UNAVAILABLE"],
            "the first exchange did not lose its committed report at the expected boundary")


def prove_installed_slots(original, desired, count):
    live = restore_slot_state()
    replaced = 0
    for kind, checksum in desired.items():
        path = str(DATABASES / kind / f"{kind}.db")
        require(live[path + ".lock"] == original[path + ".lock"] and live[path][:3] == original[path][:3],
                "in-place restore changed a guard or database ownership")
        require(checksum != original[path][3], "prepared slot is not a distinct database image")
        if live[path][3] == checksum and live[path][4] != original[path][4]:
            replaced += 1
        else:
            require(live[path] == original[path], "unexpected image in the canonical database directory")
    require(replaced == count, "unexpected number of prepared images in the canonical directories")
    return live


def installed_guide_candidate(state, host):
    package_report = state / "after-reboot.json"
    require(private_file(package_report), "reviewed post-reboot package evidence missing")
    evidence = json.loads(package_report.read_bytes())
    package = approved_package(ROOT / "artifacts" / evidence["candidate_file"])
    candidate = inspect_package("deb", package, evidence["candidate"]["sha256"], host["arch"])
    require(package_summary(candidate) == evidence["candidate"], "installed guide candidate identity changed")
    installed_package(candidate)
    return evidence["candidate"]


def prepare_restore_install_trial(nonce, host, guide_sha256):
    import pwd

    state = ROOT / nonce
    previous = state / "restore-isolation-trial.json"
    login = state / "restore-install-login.json"
    require((host["distribution"], host["release"]) == ("ubuntu", "24.04") and private_file(previous) and private_file(login),
            "restore install requires the reviewed Ubuntu DEB isolation trial")
    plan = json.loads(previous.read_bytes())
    managed = plan.get("managed_tls")
    if managed is not None:
        require(guide_sha256 is not None, "managed TLS requires the guided restoration")
        managed_trust(state, managed)
    boot = BOOT_ID.read_text().strip()
    require(boot != plan["before_boot_id"] and persistent_restore_masks() == plan["masks"],
            "restore install does not follow the isolated recovery boot")
    check_restore_isolation(False)
    original = restore_slot_state()
    require(original == plan["stores"] and restore_web_directory() == plan["original_web"] and ovs_config() == plan["ovs_config"],
            "restore source differs from previous closed native state")
    previous_generation, generation_state, restore_required, previous_epoch = restore_inventory()
    # The regular package reboot may latch host-restarted on the original
    # generation before the restore-specific barrier has been established.
    require(generation_state in ("confirmed", "reconciliation-required") and restore_required == 0,
            "backup must have the original generation and no pending restore")
    account = pwd.getpwnam(ACCOUNT)
    archive, sealed = (state / name for name in ("restore-backup", "restore-sealed"))
    for directory in (archive, sealed):
        directory.mkdir(mode=0o700)
    processes = ovs_identity()
    guide_witness, replay = None, None
    with watch_forwarding():
        if guide_sha256 is not None:
            from guide_rehearsal import BACKUP_GUIDE, PREPARATION_PHASE, accept_evidence, execute_preparation
            from guide_restore import Replay

            candidate = installed_guide_candidate(state, host)
            guide = reviewed_guide(BACKUP_GUIDE, guide_sha256)
            replay = Replay(guide, managed_tls=managed is not None)
            stage, guide_witness = execute_preparation(
                guide, candidate, state, archive, sealed, account.pw_uid, account.pw_gid, restore_install_action,
            )
            accept_evidence(PREPARATION_PHASE, guide_sha256, candidate, guide_witness)
        else:
            pair = restore_install_action("--create-offline-backup-pair", "--backup-pair-root", archive,
                                          "--webd-uid", account.pw_uid, "--webd-gid", account.pw_gid)
            stage = restore_install_action("--stage-offline-restore-pair", pair["id"],
                                           "--backup-pair-root", archive, "--restore-stage-root", sealed)
            require(restore_install_action("--verify-offline-restore-stage", stage["id"], "--restore-stage-root", sealed) == stage,
                    "the stopped pair did not publish and verify its sealed restore source")
        restore_install_stage("backup-sealed")
        source, desired = prepared_install_source(state, nonce, stage["id"], "retained", account.pw_gid, guide=replay,
                                                  managed_tls=managed is not None)
        restore_install_stage("candidate-prepared")
        abort = begin_restore_install(source, original, desired)
        advance_restore_install(abort, "advance", "installing")
        prove_installed_slots(original, desired, 1)
        advance_restore_install(abort, "abort", "aborted")
        advance_restore_install(abort, "verify", "aborted")
        require(restore_slot_state() == original and restore_web_directory() == plan["original_web"], "abort did not restore both original slots")
        check_restore_isolation(False)
        expect_web_database_access(True)
        restore_install_stage("abort-verified")
        options = begin_restore_install(source, original, desired, guide=replay)
        if managed is not None:
            require_managed_keys_held()
        advance_with_lost_restore_report(options)
        mixed = prove_installed_slots(original, desired, 1)
        check_restore_isolation(True)
        require(ovs_identity() == processes and ovs_config() == plan["ovs_config"], "install staging altered the active OVS configuration")
    trial = {"boot": boot, "ovs_config": plan["ovs_config"], "ovs_root": fixture_ovs_root(), "ovs_inode": OVS_DB.stat().st_ino,
             "stage": stage["id"], "masks": plan["masks"], "original": original, "original_web": plan["original_web"],
             "mixed": mixed, "pending": file_identity(RESTORE_PENDING), "options": options,
             "desired": desired, "generation": previous_generation, "previous_epoch": previous_epoch}
    if managed is not None:
        trial["managed_tls"] = managed
    if replay is not None:
        trial["operator_guide"] = {"sha256": replay.digest, "completed": replay.completed, "candidate": candidate}
    write_json(state / "restore-install-trial.json", trial)
    os.sync()
    restore_install_stage("mixed-pair")
    if guide_witness is not None:
        print(json.dumps(guide_witness))


def reconcile_installed_ovs(expected_previous, expected_root, bad_digest, prior_epochs, guide=None):
    options = ["--ovsdb-socket", f"{OVS_RUN}/db.sock", "--ovsdb-file", str(OVS_DB)]
    before = restore_inventory()
    epoch = before[3]
    require(before[:3] == (expected_previous, "reconciliation-required", 1) and epoch not in prior_epochs,
            "installed pair did not rotate authority and require OVS reconciliation")
    require_fixture_ovs_file_handle()
    processes, configuration = ovs_identity(), ovs_config()
    values = {"$ovsdb_socket": options[1], "$ovsdb_file": options[3]}
    if guide is None:
        review = restore_install_action("--review-offline-restore-ovsdb", *options)
    else:
        review = guide.run("ovs-review", values, restore_install_action)
    checksum = review["review_sha256"]
    require(review["status"] == "review-required" and review["previous_generation"] == review["generation"] == expected_previous and
            review["ovsdb_root"] == expected_root == fixture_ovs_root() and
            all(re.fullmatch(r"[a-f0-9]{64}", review[key]) for key in ("review_sha256", "ovsdb_schema_sha256")) and
            checksum != bad_digest, "restore review is not bound to the observed OVS database identity")
    reason = ("--reconciliation-reason", "package fixture reviewed Open_vSwitch identity")
    restore_install_action("--accept-offline-restore-ovsdb", bad_digest, *reason, *options, refused="RECONCILIATION_EVIDENCE_CHANGED")
    require(restore_inventory() == before, "refused OVS review changed the pending inventory generation")
    with watch_forwarding():
        if guide is None:
            receipt = restore_install_action("--accept-offline-restore-ovsdb", checksum, *reason, *options)
        else:
            values.update({"$ovs_review_sha256": checksum, "$review_reason": reason[1]})
            receipt = guide.run("ovs-accept", values, restore_install_action)
    generation = receipt["generation"]
    require(receipt == {**review, "status": "reconciled", "generation": generation} and generation != expected_previous and
            restore_inventory() == (generation, "confirmed", 0, epoch), "accepted OVS review did not establish the exact new generation")
    require_fixture_ovs_file_handle()
    require(ovs_identity() == processes and ovs_config() == configuration, "offline reconciliation changed the live OVS fixture")
    return {"previous_generation": expected_previous, "generation": generation, "ovsdb_root": expected_root,
            "review_sha256": checksum, "wrong_review_refused": True, "forwarding_verified": True}, epoch


def start_reconciled_application(state, login, expected_ovs_config, guided_inventory=None, *, managed=None):
    trust = managed_trust(state, managed) if managed is not None else None
    saved = state / "restore-isolation-lifecycle-override.conf"
    saved.rename(OVERRIDE)
    run("systemctl", "unmask", *UNITS)
    run("systemctl", "daemon-reload")
    run("systemctl", "start", *UNITS, timeout=45)
    verify_ready(trust)
    if managed is not None:
        verify_managed_peer(trust, managed["witness"]["certificate_sha256"])
    previous = login["previous"]
    require(api("/api/v1/session", cookie=previous["cookie"], trusted_cert=trust)[0] == 401, "old browser session survived the installed backup")
    path = f"/api/v1/requests/{previous['request']}?domain=management&epoch={previous['epoch']}"
    require(api(path, bearer=previous["bearer"], trusted_cert=trust)[0] == 401, "old API token survived the installed backup")
    status, session, headers = api("/api/v1/sessions", "POST",
                                   {"provider": "local", "username": "admin", "password": login["password"]}, timeout=25, trusted_cert=trust)
    require(status == 201 and session["principal_id"] == previous["principal"], "restored operator could not authenticate")
    cookie = headers["Set-Cookie"].split(";", 1)[0]
    status, current_session, _ = api("/api/v1/session", cookie=cookie, trusted_cert=trust)
    require(cookie != previous["cookie"] and status == 200 and ovs_config() == expected_ovs_config,
            "new restored session or exact OVS configuration verification failed")
    if managed is not None:
        current_authority = managed_admin_authority(cookie, previous["principal"], current_session, trust)
        verify_renewed_admin(managed["authority"], current_authority)
    if guided_inventory is not None:
        def current():
            status, inventory, _ = api("/api/v1/inventory", cookie=cookie, trusted_cert=trust)
            if status != 200 or inventory.get("reconciliation_state") != "confirmed":
                return False
            return (inventory["instance_generation"], inventory["continuity_evidence"]["root_uuid"]) == guided_inventory and (
                inventory["source"]["provider_id"] == "ovsdb" and
                inventory["source"]["freshness"] == "fresh" and inventory["availability"] == "complete"
            )

        wait_until(current, "restored OVS inventory did not expose the reviewed generation and retained root")
    forwarding()


def verify_restore_install_trial(nonce, host, guide_sha256):
    import pwd
    from provision_dummy_ovs import UNIT

    state = ROOT / nonce
    witness = state / "restore-install-trial.json"
    secret = state / "restore-install-login.json"
    require((host["distribution"], host["release"]) == ("ubuntu", "24.04") and private_file(witness) and private_file(secret),
            "restore completion must consume the private Ubuntu DEB install trial")
    plan, login = (json.loads(path.read_bytes()) for path in (witness, secret))
    managed = plan.get("managed_tls")
    require(managed is None or guide_sha256 is not None, "managed TLS requires the guided restoration")
    replay = None
    if guide_sha256 is not None:
        from guide_rehearsal import BACKUP_GUIDE
        from guide_restore import PRE_REBOOT, Replay

        prefix = plan["operator_guide"]
        candidate = installed_guide_candidate(state, host)
        require(prefix == {"sha256": guide_sha256, "completed": list(PRE_REBOOT), "candidate": candidate},
                "exact guided restore prefix or installed package changed across the boot")
        replay = Replay(reviewed_guide(BACKUP_GUIDE, guide_sha256), prefix["completed"], managed_tls=managed is not None)
    boot = BOOT_ID.read_text().strip()
    require(boot != plan["boot"] and persistent_restore_masks() == plan["masks"] and
            file_identity(RESTORE_PENDING) == plan["pending"] and restore_slot_state() == plan["mixed"],
            "mixed pair, pending installation or management masks changed across reboot")
    require(ovs_config() == plan["ovs_config"] and OVS_DB.stat().st_ino == plan["ovs_inode"] and fixture_ovs_root() == plan["ovs_root"],
            "retained conf.db or its forwarding configuration changed across reboot")
    check_restore_isolation(True)
    expect_web_database_access(False)
    if managed is not None:
        managed_trust(state, managed)
        require_managed_keys_held()
    values = {"$restore_id": plan["options"][1], "$review_sha256": plan["options"][-1]}
    if replay is None:
        advance_restore_install(plan["options"], "verify", "installing")
    else:
        replay.run("verify-pending", values, restore_install_action)
    restore_install_stage("mixed-boot-verified")
    with watch_forwarding():
        if replay is None:
            installed = advance_restore_install(plan["options"], "install", "installed")
        else:
            installed = replay.run("install", values, restore_install_action)
        retry = advance_restore_install(plan["options"], "install", "installed")
        if replay is None:
            verified = advance_restore_install(plan["options"], "verify", "installed")
        else:
            verified = replay.run("verify-installed", values, restore_install_action)
        require(retry == verified == installed,
                "installation retry did not recover the same terminal receipt")
    prove_installed_slots(plan["original"], plan["desired"], 2)
    originals = DATABASES / f".restore-install-{plan['options'][1]}"
    info = originals.lstat()
    require(stat.S_ISDIR(info.st_mode) and (info.st_uid, info.st_gid, stat.S_IMODE(info.st_mode)) == (0, 0, 0o700),
            "original database archive is accessible outside root")
    for kind in ("manager", "web"):
        original = DATABASES / kind / f"{kind}.db"
        archived = originals / original.name
        require([*file_identity(archived), archived.stat().st_ino] == plan["original"][str(original)],
                "installed restore did not preserve the original closed database archive")
    require(restore_web_directory() == plan["original_web"] and persistent_restore_masks() == plan["masks"],
            "terminal installation did not restore directory metadata with the services still masked")
    check_restore_isolation(False)
    expect_web_database_access(True)
    restore_install_stage("terminal-verified")
    retained, retained_epoch = reconcile_installed_ovs(plan["generation"], plan["ovs_root"], "0" * 64,
                                                       (plan["previous_epoch"],), guide=replay)
    restore_install_stage("retained-ovs-reconciled")
    guided_inventory = (retained["generation"], plan["ovs_root"]) if replay is not None else None
    start_reconciled_application(state, login, plan["ovs_config"], guided_inventory=guided_inventory, managed=managed)
    guided = replay.finish(candidate) if replay is not None else None
    restore_install_stage("retained-auth-verified")

    # Reinstall a newly prepared pair from the same sealed source so the next
    # reconciliation exercises a fresh conf.db and independently rotated epochs.
    run("systemctl", "stop", *reversed(UNITS))
    OVERRIDE.rename(state / "restore-isolation-lifecycle-override.conf")
    run("systemctl", "mask", *UNITS)
    persistent_restore_masks()
    source, desired = prepared_install_source(state, nonce, plan["stage"], "fresh", pwd.getpwnam(ACCOUNT).pw_gid,
                                              managed_tls=managed is not None)
    previous = restore_slot_state()
    options = begin_restore_install(source, previous, desired)
    with watch_forwarding():
        advance_restore_install(options, "install", "installed")
    prove_installed_slots(previous, desired, 2)
    check_restore_isolation(False)

    # Only this VM's separately guarded OVS unit and private conf.db are
    # changed here. Restarting with an absent file initializes the fixture.
    ovs_identity()
    run("systemctl", "stop", UNIT)
    old_conf = state / "retained-conf.db"
    require(not os.path.lexists(old_conf), "fresh initialization would replace retained OVS evidence")
    original_conf = file_identity(OVS_DB)
    OVS_DB.rename(old_conf)
    run("systemctl", "start", UNIT, timeout=85)
    new_config, new_root = ovs_config(), fixture_ovs_root()
    require(file_identity(old_conf) == original_conf and new_config != plan["ovs_config"] and new_root != plan["ovs_root"] and
            OVS_DB.stat().st_ino != old_conf.stat().st_ino, "fresh conf.db reused the retained OVS identity")
    forwarding()
    restore_install_stage("fresh-confdb-started")
    fresh, _ = reconcile_installed_ovs(plan["generation"], new_root, retained["review_sha256"], (plan["previous_epoch"], retained_epoch))
    require(fresh["generation"] != retained["generation"], "fresh conf.db reused the retained accepted generation")
    restore_install_stage("fresh-ovs-reconciled")
    start_reconciled_application(state, login, new_config, managed=managed)
    secret.unlink()
    report = {
        "before_boot_id": plan["boot"], "after_boot_id": boot, "mixed_pair_survived_reboot": True,
        "lost_advance_report_recovered": True,
        "mixed_pair_abort_restored_original": True, "installed_pair_matches_review": True, "install_retry_verified": True,
        "original_directory_metadata_restored": True, "old_browser_session_revoked": True, "old_api_token_revoked": True,
        "operator_authenticated_with_restored_pair": True, "fresh_confdb_same_names_new_identities": True,
        "retained": retained, "fresh": fresh,
    }
    if guided is not None:
        report["operator_guide_restoration"] = guided
    if managed is not None:
        from guide_restore import TLS_PROOF

        report["operator_guide_managed_tls"] = {**managed["witness"], "post_restart": TLS_PROOF}
    print(json.dumps(report))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    modes = parser.add_subparsers(dest="mode", required=True)
    inspect = modes.add_parser("inspect", help="read package files and metadata without installing")
    inspect.add_argument("--format", choices=FORMATS, required=True)
    inspect.add_argument("--package", type=Path, required=True)
    inspect.add_argument("--sha256", required=True)
    inspect.add_argument("--arch", choices=TARGETS, required=True)
    lifecycle = modes.add_parser("exercise", help="exercise install, upgrade, remove, and reinstall in the isolated VM")
    lifecycle.add_argument("--nonce", required=True)
    lifecycle.add_argument("--format", choices=FORMATS, required=True)
    lifecycle.add_argument("--prior", type=Path, required=True)
    lifecycle.add_argument("--prior-sha256", required=True)
    lifecycle.add_argument("--candidate", type=Path, required=True)
    lifecycle.add_argument("--candidate-sha256", required=True)
    lifecycle.add_argument("--sqlite-checker-sha256", help="use the reviewed native checker for closed Alma fixture snapshots")
    lifecycle.add_argument("--verify-post-upgrade-recovery", action="store_true", help="exercise worker loss after a native Deb upgrade commits")
    lifecycle.add_argument("--verify-restore-install", action="store_true", help="retain private synthetic inputs for the Ubuntu restore install trial")
    lifecycle.add_argument("--operator-guide-sha256", help="rehearse the exact initialization guide in the disposable Ubuntu amd64 DEB trial")
    fresh = modes.add_parser("candidate-fresh-install", help="install and initialize the reviewed candidate in a clean disposable guest")
    fresh.add_argument("--nonce", required=True)
    fresh.add_argument("--candidate", type=Path, required=True)
    fresh.add_argument("--candidate-sha256", required=True)
    fresh.add_argument("--operator-guide-sha256", required=True)
    worker = modes.add_parser("upgrade-worker", help="execute the single preauthorized upgrade inside the lifecycle fixture")
    worker.add_argument("--nonce", required=True)
    worker.add_argument("--candidate", type=Path, required=True)
    worker.add_argument("--candidate-sha256", required=True)
    reboot = modes.add_parser("verify-reboot", help="verify after a harness-initiated VM reboot")
    reboot.add_argument("--nonce", required=True)
    isolation = modes.add_parser("prepare-restore-isolation")
    isolation.add_argument("--nonce", required=True)
    isolation.add_argument("--operator-guide-tls-sha256", help="execute reviewed managed TLS steps in the Noble amd64 DEB guest")
    modes.add_parser("verify-restore-isolation").add_argument("--nonce", required=True)
    preparation = modes.add_parser("prepare-restore-install")
    preparation.add_argument("--nonce", required=True)
    preparation.add_argument("--operator-guide-sha256", help="rehearse the exact backup guide in the disposable Ubuntu amd64 DEB trial")
    restoration = modes.add_parser("verify-restore-install")
    restoration.add_argument("--nonce", required=True)
    restoration.add_argument("--operator-guide-sha256", help="resume the exact backup guide after the disposable Noble amd64 DEB boot")
    args = parser.parse_args()
    if args.mode == "inspect":
        package = inspect_package(args.format, args.package, args.sha256, args.arch)
        print(json.dumps({**package_summary(package), "files": sorted(package["files"])}, indent=2))
    else:
        if args.mode == "exercise":
            exercise_stage("exercise-started")
        native, arch, host = guard(args.nonce, progress=exercise_stage if args.mode == "exercise" else None)
        if getattr(args, "operator_guide_sha256", None) is not None:
            require((host["distribution"], host["release"], native, arch) == ("ubuntu", "24.04", "deb", "amd64") and
                    re.fullmatch(r"[0-9a-f]{64}", args.operator_guide_sha256), "operator guide requires the Noble amd64 DEB fixture")
        if args.mode == "exercise":
            exercise_stage("exercise-guard-verified")
            require(args.format in (native, "tar"), "format is outside this VM's acceptance cell")
            require(not args.verify_post_upgrade_recovery or args.format == "deb", "post-upgrade recovery currently requires a native Deb cell")
            require(not args.verify_restore_install or (host["distribution"], args.format) == ("ubuntu", "deb"),
                    "restore installation currently requires an Ubuntu DEB cell")
            require(args.operator_guide_sha256 is None or args.verify_restore_install, "operator guide requires the restore trial")
            exercise(args, arch, host)
        elif args.mode == "candidate-fresh-install":
            candidate_fresh_install(args, host)
        elif args.mode == "upgrade-worker":
            require(native == "deb", "the upgrade worker requires a native Deb cell")
            upgrade_worker(args.nonce, arch, args.candidate, args.candidate_sha256)
        elif args.mode == "prepare-restore-isolation":
            if args.operator_guide_tls_sha256 is not None:
                require((host["distribution"], host["release"], native, arch) == ("ubuntu", "24.04", "deb", "amd64") and
                        re.fullmatch(r"[0-9a-f]{64}", args.operator_guide_tls_sha256),
                        "managed TLS guide requires the exact Noble amd64 DEB guest")
            prepare_restore_isolation_trial(args.nonce, arch, host, args.operator_guide_tls_sha256)
        elif args.mode == "verify-restore-isolation":
            verify_restore_isolation_trial(args.nonce, host)
        elif args.mode == "prepare-restore-install":
            prepare_restore_install_trial(args.nonce, host, args.operator_guide_sha256)
        elif args.mode == "verify-restore-install":
            verify_restore_install_trial(args.nonce, host, args.operator_guide_sha256)
        else:
            verify_reboot(args.nonce, native, arch)


if __name__ == "__main__":
    try:
        main()
    except (KeyError, OSError, RuntimeError, TypeError, ValueError, sqlite3.DatabaseError,
            tarfile.TarError, subprocess.TimeoutExpired) as error:
        raise SystemExit(f"package acceptance failed: {error}") from None
