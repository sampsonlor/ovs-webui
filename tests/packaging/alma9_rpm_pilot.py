"""Qualify an AlmaLinux RPM lifecycle with a sealed native OVS RPM selection."""

import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import platform
import re
import secrets
import shutil
import socket
import sys
import tarfile
import tempfile
from types import SimpleNamespace

import alma9_asset_verify as assets
import alma9_stock_preflight as stock
from alma9_ovs_witness import BootWitness, FileWitness, ProcessIdentity, ProcessWitness, verify_boot, verify_reboot
import qemu_lifecycle as vm
from ubuntu_qemu_pilot import package_pair


ACQUISITION_FORMAT = "ovs-webui.alma-rpm-acquisition.v1"
SELECTED_SCOPE = "signed-rpm-materialization-only"
NATIVE_INSTALL_SCOPE = "alma-native-ovs-rpm-install-only"
GUEST_INPUT = vm.GUEST_ROOT + "/artifacts/alma-rpms"
GUEST_SCRIPTS = vm.GUEST_ROOT + "/launcher/tests/packaging"
MAX_SCHEMA_CHECKER = 32 << 20
GUEST_COLLECT = r'''
import json, pathlib, sys
from dataclasses import asdict

sys.path.insert(0, str(pathlib.Path(sys.argv[1]).parent))
from alma9_install_ovs_rpms import require_vendor_units_inactive, run
from alma9_ovs_collect import collect_boot

_, _, nonce, image, ovs_rpm, policy_rpm, hashes = sys.argv
print('package fixture stage: alma-ovs-collect-started', file=sys.stderr, flush=True)
witness = collect_boot(nonce, image_sha256=image, ovs_rpm_sha256=ovs_rpm,
                       policy_rpm_sha256=policy_rpm, executable_hashes=json.loads(hashes))
print('package fixture stage: alma-ovs-live-witness-verified', file=sys.stderr, flush=True)
require_vendor_units_inactive(masked=True)
for name, process in witness.processes.items():
    actual = run(["/usr/bin/pgrep", "-x", "--", name])
    if actual.returncode != 0 or actual.stdout.split() != [str(process.before.pid).encode("ascii")]:
        raise RuntimeError("unexpected additional native OVS process")
print('package fixture stage: alma-ovs-vendor-masks-verified', file=sys.stderr, flush=True)
print(json.dumps(asdict(witness)))
'''


def reviewed_inputs(directory, arch, evidence_commit, acquisition_sha):
    directory = directory.resolve(strict=True)
    stock_path, acquisition_path = directory / "stock.json", directory / "acquisition.json"
    stock_bytes = assets.read_asset(stock_path, stock.MAX_REPORT)
    report = json.loads(stock_bytes)
    stock.validate_report(report, arch, evidence_commit)
    inventory = report["observations"]["installed_rpms"]
    assets.require(inventory["state"] == "observed" and
                   report["observations"]["selinux"]["enforcing_verified"],
                   "stock RPM inventory or SELinux evidence is unavailable")
    raw = assets.read_asset(acquisition_path, assets.MAX_METADATA)
    assets.require(hashlib.sha256(raw).hexdigest() == acquisition_sha, "approved RPM acquisition digest differs")
    acquisition = json.loads(raw)
    expected = {
        "format": ACQUISITION_FORMAT, "scope": SELECTED_SCOPE, "state": "observed",
        "architecture": arch, "commit": evidence_commit, "boot_id": report["boot_id"],
        "image_sha256": report["image"]["sha256"], "stock_report_sha256": hashlib.sha256(stock_bytes).hexdigest(),
        "ovs_release": "3.3.4-107.el9",
    }
    assets.require(all(acquisition.get(key) == value for key, value in expected.items()),
                   "RPM acquisition and signed stock image evidence differ")
    packages = acquisition.get("packages")
    assets.require(isinstance(packages, list) and 2 <= len(packages) <= 24, "invalid reviewed RPM closure")
    filenames = set()
    root_pins = {package.filename: package.sha256 for package in assets.rpm_pins(arch)[:2]}
    for package in packages:
        name, epoch, version, release, native = (package[key] for key in stock.NEVRA_FIELDS)
        filename = package["filename"]
        assets.require(stock.RPM_NAME.fullmatch(name) and type(epoch) is int and 0 <= epoch < 2**32 and
                       stock.RPM_COMPONENT.fullmatch(version) and stock.RPM_COMPONENT.fullmatch(release) and
                       native in {assets.NATIVE_ARCH[arch], "noarch"} and filename == f"{name}-{version}-{release}.{native}.rpm" and
                       filename not in filenames and assets.SHA256.fullmatch(package["sha256"]) and
                       type(package["size"]) is int and 0 < package["size"] <= vm.MAX_PACKAGE,
                       "invalid reviewed RPM closure entry")
        if filename in root_pins:
            assets.require(package["sha256"] == root_pins.pop(filename), "reviewed OVS RPM root differs")
        else:
            assets.require(not name.startswith("openvswitch"), "unexpected OVS RPM root")
        filenames.add(filename)
    assets.require(not root_pins, "reviewed OVS RPM roots are missing")
    return report, acquisition


def daemon_digests(work, source, digest):
    approved = work / "native-ovs.rpm"
    vm.copy_verified(source, approved, digest, vm.MAX_PACKAGE)
    with approved.open("rb") as archive:
        payload = vm.command(["rpm2archive", "-"], work, stdin=archive, timeout=80).stdout
    assets.require(0 < len(payload) <= vm.MAX_PACKAGE, "native OVS archive size differs")
    prefix = "usr/sbin/"
    names = {prefix + name for name in ("ovsdb-server", "ovs-vswitchd")}
    rows = {}
    with tarfile.open(fileobj=io.BytesIO(payload), mode="r:*") as archive:
        for member in archive:
            path = member.name.removeprefix("./")
            if path not in names:
                continue
            name = Path(path).name
            assets.require(member.isreg() and (member.uid, member.gid) == (0, 0) and member.mode & 0o100 and
                           0 < member.size <= 64 << 20 and name not in rows, "unexpected native OVS daemon archive entry")
            with archive.extractfile(member) as body:
                rows[name] = hashlib.sha256(body.read()).hexdigest()
    assets.require(set(rows) == {Path(name).name for name in names}, "native OVS daemon bytes are unavailable")
    return rows


def decode_boot(value):
    def file(raw):
        return FileWitness(**{**raw, "identity": tuple(raw["identity"])})

    def process(raw):
        return ProcessIdentity(**{**raw, "executable_id": tuple(raw["executable_id"]), "netns": tuple(raw["netns"])})

    return BootWitness(**{
        **value,
        "guest_netns": tuple(value["guest_netns"]),
        "fixture_netns": tuple(value["fixture_netns"]),
        **{key: file(value[key]) for key in ("state_directory", "runtime_directory", "database")},
        "sockets": tuple(file(raw) for raw in value["sockets"]),
        "processes": {name: ProcessWitness(before=process(rows["before"]), after=process(rows["after"]),
                                           executable=file(rows["executable"]), sha256=rows["sha256"])
                      for name, rows in value["processes"].items()},
    })


def collect_boot(work, port, args, identity, nonce, acquisition, digests):
    interpreter = args.guest_python
    path = GUEST_SCRIPTS + "/alma9_ovs_collect.py"
    command = ["/usr/bin/env", "OVS_WEBUI_PACKAGE_VM=1", interpreter, "-I", "-B", "-c", GUEST_COLLECT, path, nonce,
               acquisition["image_sha256"], assets.OVS_SHA256[args.arch], assets.POLICY_SHA256,
               json.dumps(digests, sort_keys=True)]
    result = vm.guest(work, port, command, action="observe-ovs-fixture", timeout=75)
    witness = decode_boot(json.loads(result.stdout))
    verify_boot(witness, digests)
    assets.require((witness.fixture_nonce, witness.machine_id, witness.boot_id) ==
                   (nonce, identity["machine_id"], identity["boot_id"]), "native OVS witness spans different boots")
    return witness


def stage_native_rpms(work, port, args, identity, nonce, directory, report, acquisition):
    interpreter = args.guest_python
    vm.guest(work, port, ["/usr/bin/install", "-m", "0700", "-d", GUEST_INPUT, GUEST_INPUT + "/rpms"], action="prepare")
    scripts = ("alma9_install_ovs_rpms.py", "alma9_acquire_selection.py", "alma9_asset_verify.py",
               "alma9_dry_solve.py", "alma9_solver_metadata.py", "alma9_stock_preflight.py", "alma9_stock_rpmdb.py",
               "qemu_lifecycle.py", "ubuntu_qemu_pilot.py", "ubuntu_ovs_debs.py",
               "alma9_ovs_collect.py", "alma9_ovs_witness.py")
    for script in scripts:
        vm.upload(work, port, interpreter, vm.REPO / "tests/packaging" / script, GUEST_SCRIPTS + "/" + script, 1 << 20)
    for name, maximum, digest in (("stock.json", stock.MAX_REPORT, acquisition["stock_report_sha256"]),
                                  ("acquisition.json", assets.MAX_METADATA, args.acquisition_sha256)):
        vm.upload(work, port, interpreter, directory / name, GUEST_INPUT + "/" + name, maximum, digest)
    for row in acquisition["packages"]:
        name = row["filename"]
        vm.upload(work, port, interpreter, directory / "rpms" / name, GUEST_INPUT + "/rpms/" + name, row["size"], row["sha256"])
    command = ["/usr/bin/env", "OVS_WEBUI_PACKAGE_VM=1", interpreter, "-I", "-B",
               GUEST_SCRIPTS + "/alma9_install_ovs_rpms.py", "--nonce", nonce,
               "--machine-id", identity["machine_id"], "--boot-id", identity["boot_id"], "--arch", args.arch,
               "--commit", report["commit"], "--acquisition-sha256", args.acquisition_sha256]
    result = vm.guest(work, port, command, action="stage-native-ovs-rpms", timeout=330)
    receipt = json.loads(result.stdout)
    assets.require(receipt.get("scope") == NATIVE_INSTALL_SCOPE and receipt.get("vendor_ovs_masked") is True and
                   receipt.get("native_ovs_loader_verified") is True,
                   "isolated RPM guest did not report the approved transaction")
    return receipt


def qualification(args):
    assets.require(args.format in ("rpm", "tar") and (not args.ovs_only or args.format == "rpm"),
                   "manual tar requires the full application lifecycle")
    assets.require((args.sqlite_checker is None) == args.ovs_only, "only a full Alma lifecycle requires the native SQLite checker")
    host = platform.freedesktop_os_release()
    assets.require(sys.platform == "linux" and os.geteuid() != 0 and os.environ.get("RUNNER_ENVIRONMENT") == "github-hosted" and
                   platform.machine() == assets.NATIVE_ARCH[args.arch] and
                   (host.get("ID"), host.get("VERSION_ID")) == ("ubuntu", "24.04"),
                   "Alma pilot requires the disposable native Ubuntu GitHub runner")
    pair = package_pair(args.pair.resolve(strict=True), args.candidate, args.arch, args.format)
    directory = args.inputs.resolve(strict=True)
    reviewed_stock, acquisition = reviewed_inputs(directory, args.arch, args.evidence_commit, args.acquisition_sha256)
    runner_temp = Path(os.environ["RUNNER_TEMP"]).resolve(strict=True)
    assets.require(shutil.disk_usage(runner_temp).free >= 6 << 30, "Alma RPM pilot requires 6 GiB of free runner storage")
    with tempfile.TemporaryDirectory(prefix="ovs-alma-rpm-pilot-", dir=runner_temp) as folder:
        work = Path(folder).resolve(strict=True)
        base, _, _ = stock.prepare_base(work, args.arch)
        firmware = stock.prepare_firmware(work, args.arch)
        ovs = next(row for row in acquisition["packages"] if row["sha256"] == assets.OVS_SHA256[args.arch])
        digests = daemon_digests(work, directory / "rpms" / ovs["filename"], ovs["sha256"])
        # The retained report may use the earlier reviewed signature for these same image bytes.
        reviewed_image = {**reviewed_stock["image"], "signature_date": stock.CLOUD_SIGNATURE_DATE}
        assets.require(base == reviewed_image and firmware == reviewed_stock["uefi"],
                       "native RPM pilot must start from the reviewed stock guest image")
        for slot, record in pair.items():
            vm.copy_verified(record["file"], work / slot, record["sha256"], vm.MAX_PACKAGE)
        checker_sha256 = None
        if args.sqlite_checker is not None:
            checker = assets.read_asset(args.sqlite_checker, MAX_SCHEMA_CHECKER)
            elf_machine = {"amd64": 62, "arm64": 183}[args.arch]
            assets.require(checker[:6] == b"\x7fELF\x02\x01" and len(checker) >= 64 and
                           int.from_bytes(checker[18:20], "little") == elf_machine, "fixture SQLite checker must be a native Linux ELF")
            checker_sha256 = hashlib.sha256(checker).hexdigest()
        lifecycle = SimpleNamespace(
            arch=args.arch, distribution="almalinux", release=stock.RELEASE, format=args.format, boot_timeout=450,
            guest_python="python3", verify_post_upgrade_recovery=False, image_sha256=base["raw_sha256"],
            prior_sha256=pair["prior"]["sha256"], candidate_sha256=pair["candidate"]["sha256"],
            acquisition_sha256=args.acquisition_sha256,
        )
        nonce = secrets.token_hex(16)
        with socket.socket() as reservation:
            reservation.bind(("127.0.0.1", 0))
            port = reservation.getsockname()[1]
        vm.command(["qemu-img", "create", "-f", "qcow2", "-F", "raw", "-b", "base.raw", "overlay.qcow2"], work)
        vm.make_seed(work, nonce, port)
        qemu = vm.qemu_arguments(args.arch, port, firmware is not None)
        with vm.launched(qemu, work) as process:
            before = vm.wait_guest(process, work, port, lifecycle, nonce)
            vm.prepare_package_guest(work, port, lifecycle, nonce, before)
            installed = stage_native_rpms(work, port, lifecycle, before, nonce, directory, reviewed_stock, acquisition)
            vm.start_package_fixture(work, port, lifecycle.guest_python, nonce)
            initial_ovs = collect_boot(work, port, lifecycle, before, nonce, acquisition, digests)
            if args.ovs_only:
                reboot = vm.guest(work, port, ["systemctl", "--no-block", "reboot"], action="reboot", timeout=15, check=False)
                assets.require(reboot.returncode in (0, 255), "could not reboot the isolated native OVS fixture")
            else:
                vm.upload(work, port, lifecycle.guest_python, args.sqlite_checker, vm.GUEST_SCHEMA_CHECKER,
                          MAX_SCHEMA_CHECKER, checker_sha256)
                prefix = vm.exercise_installed_packages(work, port, lifecycle, nonce, before, schema_checker_sha256=checker_sha256)
            after = vm.wait_guest(process, work, port, lifecycle, nonce, previous=before)
            rebooted_ovs = collect_boot(work, port, lifecycle, after, nonce, acquisition, digests)
            witness = verify_reboot(initial_ovs, rebooted_ovs, digests)
            report = {"cloud_image": base, "uefi": firmware, "acquisition_sha256": args.acquisition_sha256,
                      "rpm_install": installed, "native_ovs": witness}
            if not args.ovs_only:
                raw = vm.guest(work, port, prefix + ["verify-reboot", "--nonce", nonce], action="verify-reboot", timeout=300)
                report.update(vm.accept_report(lifecycle, before, after, json.loads(raw.stdout)))
                report["package_pair_artifact"] = f"internal-linux-package-pair-{args.arch}"
            return report



def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=assets.NATIVE_ARCH, required=True)
    parser.add_argument("--pair", type=Path, required=True)
    parser.add_argument("--candidate", required=True)
    parser.add_argument("--inputs", type=Path, required=True)
    parser.add_argument("--evidence-commit", required=True)
    parser.add_argument("--acquisition-sha256", required=True)
    parser.add_argument("--format", choices=("rpm", "tar"), default="rpm")
    parser.add_argument("--ovs-only", action="store_true")
    parser.add_argument("--sqlite-checker", type=Path, help="native Go checker built from this exact checkout for a full pilot")
    args = parser.parse_args()
    assets.require(re.fullmatch(r"[a-f0-9]{40}", args.evidence_commit) and assets.SHA256.fullmatch(args.acquisition_sha256),
                   "explicit RPM evidence identity required")
    os.umask(0o077)
    print(json.dumps(qualification(args), indent=2))


if __name__ == "__main__":
    try:
        main()
    except (KeyError, OSError, RuntimeError, TypeError, ValueError) as error:
        raise SystemExit(f"Alma RPM pilot failed: {error}") from None
