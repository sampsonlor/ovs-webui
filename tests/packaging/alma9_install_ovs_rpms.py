"""Install the signed native OVS dependency closure in a disposable Alma guest."""

import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import stat
import subprocess
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parent))
import alma9_acquire_selection as acquire
import alma9_asset_verify as assets
import alma9_dry_solve as solver
import alma9_stock_preflight as stock
from guest_os_release import read_guest_os_release


ROOT = Path("/var/lib/ovs-webui-package-ci")
MARKER = Path("/etc/ovs-webui-package-ci.json")
MACHINE = Path("/etc/machine-id")
BOOT = Path("/proc/sys/kernel/random/boot_id")
UNIT_NAMES = ("openvswitch.service", "ovsdb-server.service", "ovs-vswitchd.service", "ovs-delete-transient-ports.service")
NATIVE_DAEMONS = ("ovsdb-server", "ovs-vswitchd")
# Signed NFV binaries report a downstream runtime version distinct from the RPM NEVRA.
NATIVE_OVS_VERSION = "3.3.5-107.el9"
NATIVE_SBIN = Path("/usr/sbin")
PERSISTENT_UNITS = Path("/etc/systemd/system")
RUNTIME_UNITS = Path("/run/systemd/system")
SCOPE = "alma-native-ovs-rpm-install-only"
RPM_EVIDENCE_FIELDS = {"filename", "header_sha256", "payload_sha256"}
require = assets.require


def run(argv, *, bind_now=False):
    environment = {"LC_ALL": "C", "LD_BIND_NOW": "1"} if bind_now else {**os.environ, "LC_ALL": "C"}
    return subprocess.run(argv, capture_output=True, timeout=30, stdin=subprocess.DEVNULL,
                          env=environment)


def require_directory(path):
    info = path.lstat()
    require(path.resolve(strict=True) == path and stat.S_ISDIR(info.st_mode) and
            (info.st_uid, info.st_gid, stat.S_IMODE(info.st_mode)) == (0, 0, 0o700), "untrusted fixture directory")


@contextmanager
def private_asset(path, limit):
    with assets.open_asset(path, limit) as source:
        info = os.fstat(source.fileno())
        require((info.st_uid, info.st_gid, stat.S_IMODE(info.st_mode), info.st_nlink) == (0, 0, 0o600, 1),
                "untrusted staged input")
        yield source


def read_private(path, limit):
    with private_asset(path, limit) as source:
        data = source.read(limit + 1)
    require(0 < len(data) <= limit, "invalid staged input size")
    return data


def require_enforcing():
    require(stock.enforcement_state(run, "present") == ("Enforcing", "enforcing"), "SELinux enforcing evidence unavailable")


def guard(args):
    require(sys.platform == "linux" and os.geteuid() == 0 and os.environ.get("OVS_WEBUI_PACKAGE_VM") == "1" and
            bool(re.fullmatch(r"[a-f0-9]{32}", args.nonce)), "explicit disposable Linux VM opt-in required")
    require(bool(re.fullmatch(r"[a-f0-9]{32}", args.machine_id)) and args.machine_id != "0" * 32 and
            bool(stock.vm.BOOT.fullmatch(args.boot_id)) and MACHINE.read_text().strip() == args.machine_id and
            BOOT.read_text().strip() == args.boot_id and platform.node() == "ovs-webui-package-ci-" + args.nonce[:8],
            "unproved guest machine or boot identity")
    require(json.loads(read_private(MARKER, 512)) ==
            {"nonce": args.nonce, "machine_id": args.machine_id, "purpose": "ovs-webui-package-lifecycle"},
            "unproved package fixture marker")
    vm = run(["/usr/bin/systemd-detect-virt", "--vm"])
    require(vm.returncode == 0 and vm.stdout.strip() in (b"kvm", b"qemu") and
            run(["/usr/bin/systemd-detect-virt", "--container"]).returncode == 1 and
            Path("/proc/1/comm").read_text().strip() == "systemd", "requires a disposable systemd VM")
    require(read_guest_os_release() == {"ID": "almalinux", "VERSION_ID": stock.RELEASE} and
            platform.machine() == assets.NATIVE_ARCH[args.arch], "AlmaLinux image architecture or version differs")
    require_enforcing()
    for directory in (ROOT, ROOT / "artifacts", ROOT / "artifacts/alma-rpms", ROOT / "artifacts/alma-rpms/rpms"):
        require_directory(directory)


def verify_inputs(args, directory):
    require({entry.name for entry in directory.iterdir()} == {"stock.json", "acquisition.json", "rpms"},
            "unexpected RPM fixture input")
    receipt_raw = read_private(directory / "acquisition.json", acquire.MAX_SOLVE_REPORT)
    require(bool(assets.SHA256.fullmatch(args.acquisition_sha256)) and
            hashlib.sha256(receipt_raw).hexdigest() == args.acquisition_sha256, "reviewed acquisition digest differs")
    receipt = json.loads(receipt_raw)
    stock_raw = read_private(directory / "stock.json", stock.MAX_REPORT)
    report = json.loads(stock_raw)
    require(bool(re.fullmatch(r"[a-f0-9]{40}", args.commit)), "exact acquisition revision required")
    stock.validate_report(report, args.arch, args.commit)
    identity = solver.guest_report_identity(report, stock_raw, receipt["run_id"], receipt["run_attempt"], receipt["metadata_sha256"])
    identity["scope"] = "signed-rpm-materialization-only"
    require(set(receipt) == {*identity, "format", "state", "solver_sha256", "source_headers_sha256", "rpmdb_sha256",
                             "ovs_release", "packages"} and all(receipt[key] == value for key, value in identity.items()) and
            (receipt["format"], receipt["state"], receipt["ovs_release"]) == (acquire.FORMAT, "observed", "3.3.4-107.el9") and
            all(type(receipt[key]) is int and receipt[key] >= 1 for key in ("run_id", "run_attempt")) and
            all(assets.SHA256.fullmatch(receipt[key]) for key in
                ("solver_sha256", "source_headers_sha256", "rpmdb_sha256", "metadata_sha256")),
            "acquisition and signed stock provenance differ")
    observed = report["observations"]
    require(observed["selinux"]["enforcing_verified"] and observed["installed_rpms"]["state"] == "observed",
            "stock enforcing or installed RPM evidence unavailable")
    installed = {stock.nevra_key(row) for row in observed["installed_rpms"]["nevra"]}
    rows = receipt["packages"]
    require(isinstance(rows, list) and 2 <= len(rows) <= solver.MAX_PACKAGES and
            all(set(row) == acquire.SOURCE_FIELDS | RPM_EVIDENCE_FIELDS and assets.SHA256.fullmatch(row["header_sha256"]) and
                assets.SHA256.fullmatch(row["payload_sha256"]) for row in rows), "invalid signed acquisition package evidence")
    selection = {"candidate_selection": {"packages": [{key: row[key] for key in (*stock.NEVRA_FIELDS, "sha256")} for row in rows]},
                 "package_sources": [{key: row[key] for key in acquire.SOURCE_FIELDS} for row in rows]}
    selected = acquire.selected_sources(selection, args.arch, installed)
    require(len(selected) == len(rows) and
            all(row["filename"] == selected[stock.nevra_key(row)][1].filename for row in rows) and
            {entry.name for entry in (directory / "rpms").iterdir()} == {row["filename"] for row in rows},
            "staged RPM filenames differ from signed selection")
    return installed, rows


def verify_rpms(directory, rows):
    paths = []
    for row in rows:
        path = directory / "rpms" / row["filename"]
        with private_asset(path, row["size"]) as source:
            require(os.fstat(source.fileno()).st_size == row["size"], "staged RPM size differs")
            digest = hashlib.sha256()
            count = 0
            while chunk := source.read(min(1 << 20, row["size"] + 1 - count)):
                count += len(chunk)
                require(count <= row["size"], "staged RPM grew while being verified")
                digest.update(chunk)
        require(count == row["size"] and digest.hexdigest() == row["sha256"], "staged RPM size or digest differs")
        paths.append(str(path))
    return paths


def installed_rpms(arch):
    observed = stock.observe_installed_rpms(run, arch, "present")
    require(observed["state"] == "observed", "native RPM inventory unavailable")
    return {stock.nevra_key(row) for row in observed["nevra"]}


def require_vendor_units_inactive(masked):
    for unit in UNIT_NAMES:
        result = run(["/usr/bin/systemctl", "show", "--property=ActiveState", "--value", "--", unit])
        require(result.returncode == 0 and result.stdout.strip() == b"inactive", "vendor OVS unit is not inactive")
        if masked:
            result = run(["/usr/bin/systemctl", "is-enabled", "--", unit])
            require((PERSISTENT_UNITS / unit).readlink() == Path("/dev/null") and result.returncode != 0 and
                    result.stdout.strip() == b"masked", "persistent vendor OVS mask missing")


def require_ovs_inactive(masked):
    require_vendor_units_inactive(masked)
    for daemon in NATIVE_DAEMONS:
        require(run(["/usr/bin/pgrep", "-x", "--", daemon]).returncode == 1, "native OVS process already present")


def report_stage(stage):
    print(f"alma native RPM stage: {stage}", file=sys.stderr, flush=True)


def version_failure(result):
    if result.returncode < 0:
        return "signalled"
    detail = result.stderr[:4096]
    if b"error while loading shared libraries:" in detail:
        return "library-missing"
    if b"symbol lookup error:" in detail or (b"version `" in detail and b"not found" in detail):
        return "loader-abi"
    return "nonzero-exit"


def verify_native_loader(arch):
    machine = {"amd64": b"\x3e\x00", "arm64": b"\xb7\x00"}[arch]
    for daemon in NATIVE_DAEMONS:
        stage = f"post-{daemon}"
        report_stage(stage + "-file")
        path = NATIVE_SBIN / daemon
        info = path.lstat()
        require(stat.S_ISREG(info.st_mode) and info.st_uid == 0 and info.st_mode & 0o111 and not info.st_mode & 0o022,
                "native OVS executable identity unavailable")
        with path.open("rb") as stream:
            header = stream.read(20)
        require(len(header) == 20 and header.startswith(b"\x7fELF\x02\x01") and header[18:20] == machine,
                "native OVS executable architecture differs")
        report_stage(stage + "-version")
        try:
            result = run([str(path), "--version"], bind_now=True)
        except subprocess.TimeoutExpired:
            report_stage(stage + "-timeout")
            raise
        except OSError:
            report_stage(stage + "-launch")
            raise
        if result.returncode != 0:
            report_stage(stage + "-" + version_failure(result))
            raise ValueError("native OVS --version did not complete successfully")
        require(result.stdout.split(b"\n", 1)[0].strip() == f"{daemon} (Open vSwitch) {NATIVE_OVS_VERSION}".encode("ascii"),
                "reviewed native OVS runtime version differs")


def install_only(base, state, paths, expected, install_action, before_commit):
    conf = base.conf
    conf.installroot = "/"
    conf.cachedir, conf.persistdir, conf.logdir = (str(state / name) for name in ("cache", "persist", "logs"))
    for directory in (conf.cachedir, conf.persistdir, conf.logdir):
        Path(directory).mkdir(mode=0o700)
    conf.plugins = False
    conf.install_weak_deps = False
    conf.module_platform_id = "platform:el9"
    require(not list(base.repos.iter_enabled()), "ambient DNF repositories must stay disabled")
    base.fill_sack(load_system_repo=True, load_available_repos=False)
    packages = base.add_remote_rpms(paths, strict=True)
    require(len(packages) == len(expected) and {solver.native_key(pkg) for pkg in packages} == expected and
            all(pkg.reponame == "@commandline" for pkg in packages), "native RPM identity differs from reviewed bytes")
    for pkg in packages:
        base.package_install(pkg, strict=True)
    require(base.resolve(allow_erasing=False) and base.transaction is not None, "offline native RPM transaction could not resolve")
    transaction = list(base.transaction)
    require(len(transaction) == len(expected) and {solver.native_key(item.pkg) for item in transaction} == expected and
            all(item.action == install_action and item.pkg.reponame == "@commandline" for item in transaction),
            "native transaction would exceed reviewed new-only installs")
    before_commit()
    base.do_transaction()


def install(args):
    print("alma native RPM stage: guest-guard", file=sys.stderr, flush=True)
    guard(args)
    print("alma native RPM stage: staged-inputs", file=sys.stderr, flush=True)
    directory = ROOT / "artifacts/alma-rpms"
    initial, rows = verify_inputs(args, directory)
    require(installed_rpms(args.arch) == initial, "current guest RPM inventory differs from reviewed stock")
    paths = verify_rpms(directory, rows)
    expected = {stock.nevra_key(row) for row in rows}
    require_ovs_inactive(False)

    def before_commit():
        require_enforcing()
        require(BOOT.read_text().strip() == args.boot_id and installed_rpms(args.arch) == initial,
                "guest boot or stock inventory changed before transaction")
        verify_rpms(directory, rows)
        require_ovs_inactive(False)
        require(not any(os.path.lexists(root / unit) for root in (PERSISTENT_UNITS, RUNTIME_UNITS) for unit in UNIT_NAMES),
                "vendor OVS fixture unit already has a local override")
        mask = run(["/usr/bin/systemctl", "mask", "--", *UNIT_NAMES])
        require(mask.returncode == 0, "vendor OVS mask failed")
        require_ovs_inactive(True)
        print("alma native RPM stage: vendor-units-masked", file=sys.stderr, flush=True)

    import dnf
    from libdnf.transaction import TransactionItemAction_INSTALL

    os.umask(0o077)
    print("alma native RPM stage: transaction-review", file=sys.stderr, flush=True)
    with tempfile.TemporaryDirectory(dir=ROOT, prefix="alma-rpm-install-") as state, dnf.Base() as base:
        install_only(base, Path(state), paths, expected, TransactionItemAction_INSTALL, before_commit)
    report_stage("transaction-returned")
    verify_native_loader(args.arch)
    report_stage("post-selinux")
    require_enforcing()
    report_stage("post-vendor-units")
    require_ovs_inactive(True)
    report_stage("post-rpmdb")
    actual = installed_rpms(args.arch)
    require(BOOT.read_text().strip() == args.boot_id and actual == initial | expected,
            "native RPM inventory changed beyond reviewed dependencies")
    return {"scope": SCOPE, "state": "observed", "architecture": args.arch, "boot_id": args.boot_id,
            "acquisition_sha256": args.acquisition_sha256, "stock_count": len(initial), "installed_count": len(actual),
            "packages": [{key: row[key] for key in (*stock.NEVRA_FIELDS, "sha256")} for row in rows],
            "selinux_enforcing": True, "vendor_ovs_masked": True, "native_ovs_loader_verified": True}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", required=True, choices=assets.NATIVE_ARCH)
    for name in ("nonce", "machine-id", "boot-id", "commit", "acquisition-sha256"):
        parser.add_argument("--" + name, required=True)
    args = parser.parse_args()
    try:
        report = install(args)
    except Exception:
        print(json.dumps({"scope": SCOPE, "state": "unavailable"}))
        return 1
    print(json.dumps(report, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
