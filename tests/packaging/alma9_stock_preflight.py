"""Observe the pinned AlmaLinux 9.9 stock image in one disposable QEMU boot."""

import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import signal
import socket
import subprocess
import sys
import tarfile
import tempfile
import time

import alma9_asset_verify as assets
import alma9_stock_rpmdb as rpmdb_evidence
import qemu_lifecycle as vm
import ubuntu_qemu_pilot as firmware


ALMA_REPO = "https://repo.almalinux.org/almalinux"
RELEASE = "9.9"
REPORT_FORMAT = "ovs-webui.alma-stock-preflight.v2"
KEY_NAME = "RPM-GPG-KEY-AlmaLinux-9"
KEY_MEMBER = f"etc/pki/rpm-gpg/{KEY_NAME}"
KEY_SHA256 = "387a8be6b70ecff4949d28778bf8abd06231654283b6e9515afc9305a1391458"  # gitleaks:allow SHA-256 of the public AlmaLinux signing key.
CLOUD_SIGNATURE_DATE = "2026-12-01"
CLOUD_FIXTURES = Path(__file__).resolve().parent / "fixtures" / "alma9-stock"
CLOUD_METADATA_SHA256 = {
    "amd64": {
        "CHECKSUM": "1aec634ed6e2c2d81678e09a4a9a5f769d411a203c2e012f5daaecf9171a837e",
        "CHECKSUM.asc": "811b538364cf4c551bf58e93328cbe6466ad86e5c40f27e8dc6e9727f0f7d23d",
    },
    "arm64": {
        "CHECKSUM": "9413cee80e38513d80b974940829c6371a6baebb104d3d94802cc70c3cff968f",
        "CHECKSUM.asc": "5f764f25405bdd441a25eaf48e8e667d223f78b48c598014e519cfc214b08f49",
    },
}
PROBE_RPM_SHA256 = {
    "amd64": "a5d61553ed99ab9beb20b7007f32e7e64f4f242694c7d5a02a427007adb4b566",
    "arm64": "5604df8a86bbc35f815d45430226d3570f1667e2b602c2014bf9d2a4b3b335a2",
}
PROBE_OUTPUT = 96 << 10
MAX_EXPANDED_PROBE = 256 << 10
RPMDB_OUTPUT = 256 << 10
MAX_INSTALLED_RPMS = 4096
MAX_REPORT = 2 << 20
RPM_QUERY_FORMAT = r"%{NAME}\t%{EPOCHNUM}\t%{VERSION}\t%{RELEASE}\t%{ARCH}\n"
STOCK_LIBRARIES = ("libc.so.6", "libm.so.6", "libcap-ng.so.0", "libcrypto.so.3", "libssl.so.3", "libunbound.so.8")
ARCH_LIBRARIES = {
    "amd64": ("ld-linux-x86-64.so.2", "libarchive.so.13", "libibverbs.so.1", "libmlx5.so.1", "libnuma.so.1"),
    "arm64": ("ld-linux-aarch64.so.1", "libatomic.so.1"),
}
OVS_LIBRARIES = ("libofproto-3.3.so.0", "libopenvswitch-3.3.so.0", "libovsdb-3.3.so.0", "libsflow-3.3.so.0", "libvtep-3.3.so.0")
POLICY_PATHS = {
    "/usr/sbin/ovsdb-server": "openvswitch_exec_t",
    "/usr/sbin/ovs-vswitchd": "openvswitch_exec_t",
    "/etc/openvswitch/conf.db": "openvswitch_rw_t",
    "/run/openvswitch/db.sock": "openvswitch_var_run_t",
}
TOOLS = {
    "python3": "/usr/bin/python3", "rpm": "/usr/bin/rpm", "rpm2archive": "/usr/bin/rpm2archive",
    "dnf": "/usr/bin/dnf", "ldconfig": "/usr/sbin/ldconfig", "getenforce": "/usr/sbin/getenforce",
    "semodule": "/usr/sbin/semodule", "matchpathcon": "/usr/sbin/matchpathcon",
    "semanage": "/usr/sbin/semanage", "restorecon": "/usr/sbin/restorecon",
}
PACKAGES = ("rpm", "dnf", "python3", "selinux-policy-targeted", "policycoreutils", "policycoreutils-python-utils",
            "openvswitch-selinux-extra-policy")
VERSION = re.compile(r"[A-Za-z0-9][A-Za-z0-9.+~_:-]{0,79}")
RPM_NAME = re.compile(r"[A-Za-z0-9_][A-Za-z0-9_.+-]{0,127}")
RPM_COMPONENT = re.compile(r"[A-Za-z0-9_.+~^]{1,128}")
RPM_EPOCH = re.compile(r"0|[1-9][0-9]{0,9}")
NEVRA_FIELDS = ("name", "epoch", "version", "release", "arch")

GUEST_IDENTITY = r"""
set -eu
test "$(/usr/bin/id -u)" = 0
test "$(/usr/bin/cat /proc/1/comm)" = systemd
case "$(/usr/bin/systemd-detect-virt --vm)" in qemu|kvm) :;; *) exit 1;; esac
if /usr/bin/systemd-detect-virt --container --quiet; then exit 1; fi
test ! -e /etc/ovs-webui-package-ci.json
test "$(/usr/bin/stat -Lc '%s' /etc/os-release)" -le 16384
/usr/bin/uname -m
/usr/bin/hostname
/usr/bin/cat /etc/machine-id /proc/sys/kernel/random/boot_id
/usr/bin/awk '/^(ID|VERSION_ID)=/' /etc/os-release
"""
GUEST_PYTHON = r"""
import importlib, json, sys

def available(name):
    try:
        module = importlib.import_module(name)
        return str(getattr(module, '__version__', 'available'))
    except (ImportError, OSError):
        return None

print(json.dumps(dict(version=list(sys.version_info[:3]), sqlite3=available('sqlite3'),
                      ssl=available('ssl'), dnf=available('dnf'), libdnf=available('libdnf'),
                      hawkey=available('hawkey'), rpm=available('rpm'))))
"""


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def fetch(url, path, limit):
    vm.command(["curl", "-q", "--fail", "--silent", "--show-error", "--proto", "=https", "--location",
                "--proto-redir", "=https", "--connect-timeout", "15", "--max-time", "510", "--max-filesize", str(limit),
                "--output", str(path), url], path.parent, timeout=520)
    require(0 < path.stat().st_size <= limit, "Alma stock asset size differs")


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def stage_cloud_metadata(work, arch):
    fixture = CLOUD_FIXTURES / assets.NATIVE_ARCH[arch]
    for name, expected in CLOUD_METADATA_SHA256[arch].items():
        payload = assets.read_asset(fixture / name, assets.MAX_METADATA)
        require(hashlib.sha256(payload).hexdigest() == expected, "reviewed Alma cloud metadata bytes differ")
        (work / name).write_bytes(payload)
    return work / "CHECKSUM", work / "CHECKSUM.asc"


def prepare_base(work, arch):
    native = assets.NATIVE_ARCH[arch]
    image_base = f"{ALMA_REPO}/9/cloud/{native}/images"
    keys = work / "gnupg"
    keys.mkdir(mode=0o700)
    key = work / KEY_NAME
    checksum, signature = stage_cloud_metadata(work, arch)
    fetch(f"{ALMA_REPO}/{KEY_NAME}", key, assets.MAX_METADATA)
    assets.verify_key(assets.gpg(keys, "--with-colons", "--show-keys", str(key)), assets.ALMA_KEY)
    assets.gpg(keys, "--import", str(key))
    assets.verify_signature_status(assets.gpg(keys, "--status-fd", "1", "--verify", str(signature), str(checksum)),
                                   assets.ALMA_KEY, CLOUD_SIGNATURE_DATE)
    assets.verify_cloud_metadata(checksum.read_text(encoding="ascii"), arch)
    name = assets.image_name(arch)
    qcow = work / name
    fetch(f"{image_base}/{name}", qcow, assets.MAX_IMAGE)
    assets.verify_image_bytes(qcow, assets.IMAGE_SHA256[arch])
    info = json.loads(vm.command(["qemu-img", "info", "--output=json", "-f", "qcow2", qcow.name], work).stdout)
    data = info.get("format-specific", {}).get("data", {})
    size = info.get("virtual-size", 0)
    require(info.get("format") == "qcow2" and not info.get("backing-filename") and not data.get("data-file") and
            not info.get("encrypted") and type(size) is int and 0 < size <= vm.MAX_DISK,
            "Alma stock image must be standalone QCOW2")
    vm.command(["qemu-img", "convert", "-f", "qcow2", "-O", "raw", "-S", "4k", qcow.name, "base.raw"], work, timeout=240)
    raw = work / "base.raw"
    require(raw.stat().st_size == size, "Alma stock raw size differs")
    raw.chmod(0o400)
    qcow.unlink()

    pin = assets.RPMPin("almalinux-gpg-keys", RELEASE, "1.el9", native, PROBE_RPM_SHA256[arch], assets.ALMA_KEY)
    probe = work / pin.filename
    fetch(f"{ALMA_REPO}/{RELEASE}/BaseOS/{native}/os/Packages/{pin.filename}", probe, 64 << 10)
    require(digest(probe) == pin.sha256, "Alma rpm2archive probe RPM bytes differ")
    signature, signed, _ = assets.rpm_metadata(probe.read_bytes(), pin)
    sig_path, signed_path = work / "rpm.sig", work / "rpm.header"
    sig_path.write_bytes(signature)
    signed_path.write_bytes(signed)
    assets.verify_signature_status(assets.gpg(keys, "--status-fd", "1", "--verify", str(sig_path), str(signed_path)), pin.signer)
    return ({"filename": name, "sha256": assets.IMAGE_SHA256[arch], "signer": assets.ALMA_KEY,
             "signature_date": CLOUD_SIGNATURE_DATE, "raw_sha256": digest(raw)},
            probe, {"filename": pin.filename, "sha256": pin.sha256, "signer": pin.signer})


def prepare_firmware(work, arch):
    if arch != "arm64":
        return None
    name = firmware.FIRMWARE_PACKAGE
    catalogs = firmware.download_archive_packages(work, arch, "ubuntu",
                                                   firmware.ubuntu_sources(arch, firmware_only=True),
                                                   {name: firmware.FIRMWARE_VERSION})
    _, evidence = firmware.stage_firmware(work, catalogs[name])
    for kind, record in (("code", evidence["code"]), ("vars", evidence["vars"])):
        vm.copy_verified(work / record["filename"], work / f"firmware-{kind}.fd", record["sha256"], vm.MAX_FIRMWARE)
    return evidence


def parse_identity(data, nonce, arch):
    lines = data.decode("ascii").splitlines()
    require(len(lines) == 6, "unexpected Alma guest identity response")
    native, hostname, machine, boot, *release = lines
    require(native == assets.NATIVE_ARCH[arch] and machine != "0" * 32, "Alma stock native architecture or machine differs")
    fields = dict(line.split("=", 1) for line in release)
    require(set(fields) == {"ID", "VERSION_ID"} and fields["ID"] in ("almalinux", '"almalinux"') and
            fields["VERSION_ID"] in (RELEASE, f'"{RELEASE}"'), "Alma stock release differs")
    info = {"arch": arch, "distribution": "almalinux", "release": RELEASE, "hostname": hostname, "machine_id": machine, "boot_id": boot}
    vm.check_guest(info, nonce, arch, "almalinux", RELEASE, None)
    return info


def wait_identity(process, work, port, nonce, arch):
    deadline = time.monotonic() + 450
    while time.monotonic() < deadline:
        vm.require_qemu_running(process, work, "Alma stock SSH was ready")
        try:
            result = vm.guest(work, port, ["/bin/sh", "-c", GUEST_IDENTITY], timeout=10, check=False)
        except subprocess.TimeoutExpired:
            result = None
        if result is not None and result.returncode == 0:
            return parse_identity(result.stdout, nonce, arch)
        time.sleep(2)
    raise RuntimeError("did not observe the pinned Alma stock guest within the boot budget")


def valid_archive_output(blob):
    if not 0 < len(blob) <= PROBE_OUTPUT:
        return False
    try:
        if blob.startswith(b"\x1f\x8b"):
            with gzip.GzipFile(fileobj=io.BytesIO(blob)) as compressed:
                blob = compressed.read(MAX_EXPANDED_PROBE + 1)
        if len(blob) > MAX_EXPANDED_PROBE:
            return False
        with tarfile.open(fileobj=io.BytesIO(blob), mode="r:") as archive:
            selected = [member for member in archive if member.name.removeprefix("./") == KEY_MEMBER]
            if len(selected) != 1 or not selected[0].isreg() or not 0 < selected[0].size <= 8192:
                return False
            with archive.extractfile(selected[0]) as key:
                value = key.read(8193)
        return hashlib.sha256(value).hexdigest() == KEY_SHA256
    except (tarfile.TarError, EOFError, OSError):
        return False


def observe_libraries(remote, arch, names):
    observed = dict.fromkeys(names, "unknown")
    result = remote([TOOLS["ldconfig"], "-p"])
    if result.returncode != 0:
        return observed
    rows = re.findall(r"(?m)^\s*(\S+) \([^)]+\) => (/\S+)$", result.stdout.decode("ascii"))
    require(rows, "stock loader cache has no parseable library rows")
    machine = {"amd64": b"\x3e\x00", "arm64": b"\xb7\x00"}[arch]
    for name in names:
        candidates = [path for key, path in rows if key == name]
        observed[name] = "missing" if not candidates else "unavailable"
        for path in candidates[:8]:
            if not re.fullmatch(r"/(?:usr/)?lib64(?:/[A-Za-z0-9_.+-]+)+", path) or ".." in path.split("/"):
                continue
            output = remote(["/usr/bin/od", "-An", "-tx1", "-N20", path])
            if output.returncode != 0:
                continue
            try:
                header = bytes.fromhex(output.stdout.decode("ascii"))
            except ValueError:
                continue
            if len(header) == 20 and header.startswith(b"\x7fELF\x02\x01") and header[18:20] == machine:
                observed[name] = "native-file"
                break
    return observed


def enforcement_state(remote, tool):
    mode = "unknown"
    if tool == "present":
        result = remote([TOOLS["getenforce"]])
        status = result.stdout.decode("ascii").strip()
        if result.returncode == 0 and status in ("Enforcing", "Permissive", "Disabled"):
            mode = status
    kernel = remote(["/usr/bin/cat", "/sys/fs/selinux/enforce"])
    kernel_mode = {b"1": "enforcing", b"0": "permissive"}.get(kernel.stdout.strip(), "unknown") if kernel.returncode == 0 else "unknown"
    return mode, kernel_mode


def nevra_key(row):
    return tuple(row[field] for field in NEVRA_FIELDS)


def valid_installed_rpms(rows, arch):
    if not isinstance(rows, list) or not 0 < len(rows) <= MAX_INSTALLED_RPMS:
        return False
    allowed_arch = {assets.NATIVE_ARCH[arch], "noarch"}
    if arch == "amd64":
        allowed_arch.add("i686")
    previous = None
    has_rpm = False
    for row in rows:
        if not isinstance(row, dict) or set(row) != set(NEVRA_FIELDS):
            return False
        name, epoch, version, release, rpm_arch = key = nevra_key(row)
        if (not all(isinstance(value, str) for value in (name, version, release, rpm_arch)) or
                name == "gpg-pubkey" or not RPM_NAME.fullmatch(name) or type(epoch) is not int or not 0 <= epoch < 2**32 or
                not RPM_COMPONENT.fullmatch(version) or not RPM_COMPONENT.fullmatch(release) or rpm_arch not in allowed_arch or
                previous is not None and key <= previous):
            return False
        has_rpm |= name == "rpm" and rpm_arch == assets.NATIVE_ARCH[arch]
        previous = key
    return has_rpm


def observe_installed_rpms(remote, arch, tool):
    if tool == "missing":
        return {"state": "missing", "nevra": []}
    unavailable = {"state": "unavailable", "nevra": []}
    result = remote(["/usr/bin/bash", "-o", "pipefail", "-c",
                     'limit=$1; shift; /usr/bin/timeout 12 "$@" 2>/dev/null | /usr/bin/head -c "$limit"',
                     "stock-installed-rpms", str(RPMDB_OUTPUT + 1), TOOLS["rpm"], "--noplugins", "-qa", "--qf", RPM_QUERY_FORMAT])
    if (result.returncode != 0 or not 0 < len(result.stdout) <= RPMDB_OUTPUT or
            not result.stdout.endswith(b"\n") or result.stdout.count(b"\n") > MAX_INSTALLED_RPMS):
        return unavailable
    try:
        rows = []
        for line in result.stdout[:-1].decode("ascii").split("\n"):
            name, epoch, version, release, rpm_arch = line.split("\t")
            if name == "gpg-pubkey":  # RPMDB trust records are not installed packages.
                continue
            if not RPM_EPOCH.fullmatch(epoch):
                return unavailable
            rows.append(dict(zip(NEVRA_FIELDS, (name, int(epoch), version, release, rpm_arch))))
    except ValueError:
        return unavailable
    rows.sort(key=nevra_key)
    return {"state": "observed", "nevra": rows} if valid_installed_rpms(rows, arch) else unavailable


def observe_stock(remote, arch, probe):
    discovered = remote(["/bin/sh", "-c", 'for item; do if test -f "$item" && test -x "$item"; then printf "1\\n"; else printf "0\\n"; fi; done',
                         "probe", *TOOLS.values()])
    found = discovered.stdout.decode("ascii").splitlines()
    require(discovered.returncode == 0 and len(found) == len(TOOLS) and set(found) <= {"0", "1"}, "invalid stock tool probe")
    tools = {key: "present" if value == "1" else "missing" for key, value in zip(TOOLS, found, strict=True)}
    enforcement, kernel = enforcement_state(remote, tools["getenforce"])
    installed_rpms = observe_installed_rpms(remote, arch, tools["rpm"])

    python = {"state": tools["python3"], "version": None, "sqlite3": "unknown", "ssl": "unknown", "dnf_python": "unknown"}
    if tools["python3"] == "present":
        result = remote([TOOLS["python3"], "-I", "-B", "-c", GUEST_PYTHON])
        python["state"] = "unavailable"
        if result.returncode == 0:
            values = json.loads(result.stdout)
            version = values["version"]
            require(isinstance(version, list) and len(version) == 3 and all(type(x) is int and 0 <= x <= 1000 for x in version),
                    "invalid stock Python version")
            python = {"state": "usable" if version >= [3, 9, 0] else "version-too-old", "version": ".".join(map(str, version)),
                      "sqlite3": "available" if values["sqlite3"] is not None else "unavailable",
                      "ssl": "available" if values["ssl"] is not None else "unavailable",
                      "dnf_python": "available" if all(values[name] is not None for name in ("dnf", "libdnf", "hawkey", "rpm")) else "unavailable"}

    rpmdb = {name: {"state": "unknown"} for name in PACKAGES}
    abi = "unknown"
    if tools["rpm"] == "present":
        for name in PACKAGES:
            result = remote([TOOLS["rpm"], "-q", "--qf", "%{VERSION}-%{RELEASE}.%{ARCH}\\n", name])
            text = result.stdout.decode("ascii").strip()
            if result.returncode == 0 and VERSION.fullmatch(text):
                rpmdb[name] = {"state": "present", "version": text}
            elif result.returncode == 1 and text == f"package {name} is not installed":
                rpmdb[name] = {"state": "missing"}
        if arch == "amd64":
            capability = "libmlx5.so.1(MLX5_1.24)(64bit)"
            result = remote([TOOLS["rpm"], "-q", "--whatprovides", capability])
            if result.returncode == 0 and result.stdout.strip():
                abi = "declared"
            elif result.returncode == 1 and f"no package provides {capability}".encode() in (result.stdout.strip(), result.stderr.strip()):
                abi = "not-declared"

    archive = tools["rpm2archive"]
    if archive == "present":
        with probe.open("rb") as source:
            result = remote(["/usr/bin/bash", "-o", "pipefail", "-c",
                             f"/usr/bin/timeout 12 /usr/bin/rpm2archive - | /usr/bin/head -c {PROBE_OUTPUT + 1}"], stdin=source)
        archive = "verified" if result.returncode == 0 and valid_archive_output(result.stdout) else "unavailable"

    dependencies = STOCK_LIBRARIES + ARCH_LIBRARIES[arch]
    names = dependencies + OVS_LIBRARIES
    components = observe_libraries(remote, arch, names) if tools["ldconfig"] == "present" else dict.fromkeys(names, "unknown")
    modules = {name: "unknown" for name in ("openvswitch", "openvswitch-custom")}
    if tools["semodule"] == "present":
        result = remote([TOOLS["semodule"], "-l"])
        if result.returncode == 0:
            installed = {row.split()[0] for row in result.stdout.decode("ascii").splitlines() if row.strip()}
            modules = {name: "enabled" if name in installed else "missing" for name in modules}
    labels = {path: {"expected_type": expected, "state": "unknown"} for path, expected in POLICY_PATHS.items()}
    if tools["matchpathcon"] == "present":
        for path, expected in POLICY_PATHS.items():
            result = remote([TOOLS["matchpathcon"], "-n", path])
            context = result.stdout.decode("ascii").strip().split(":")
            if result.returncode == 0 and len(context) >= 4 and re.fullmatch(r"[a-zA-Z0-9_]+", context[2]):
                labels[path].update(state="matches" if context[2] == expected else "different", policy_type=context[2])
    final_enforcement, final_kernel = enforcement_state(remote, tools["getenforce"])
    require((enforcement, kernel) == (final_enforcement, final_kernel), "SELinux mode changed during the stock probe")
    return {"tools": tools, "python": python, "rpmdb": rpmdb, "installed_rpms": installed_rpms, "rpm2archive_stdin": archive,
            "dependencies_in_loader_cache": {name: components[name] for name in dependencies},
            "ovs_libraries_in_loader_cache": {name: components[name] for name in OVS_LIBRARIES},
            "rpmdb_declares_mlx5_abi": abi if arch == "amd64" else "not-applicable",
            "selinux": {"mode": enforcement, "kernel_mode": kernel, "enforcing_verified": (enforcement, kernel) == ("Enforcing", "enforcing"),
                        "modules": modules, "expected_path_labels": labels}}


def qualification(arch, commit, collect_rpmdb=None, collect_solver=None):
    with tempfile.TemporaryDirectory(prefix="ovs-alma-stock-") as temp:
        work = Path(temp).resolve()
        require(work.stat().st_mode & 0o077 == 0 and shutil.disk_usage(work).free >= 6 << 30, "private Alma stock work space unavailable")
        image, probe, probe_rpm = prepare_base(work, arch)
        uefi = prepare_firmware(work, arch)
        nonce = secrets.token_hex(16)
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        vm.command(["qemu-img", "create", "-f", "qcow2", "-F", "raw", "-b", "base.raw", "overlay.qcow2"], work)
        vm.make_seed(work, nonce, port)
        with vm.launched(vm.qemu_arguments(arch, port, uefi is not None), work) as process:
            before = wait_identity(process, work, port, nonce, arch)

            def remote(args, stdin=None):
                return vm.guest(work, port, ["/usr/bin/env", "LC_ALL=C", *args], timeout=18, stdin=stdin, check=False)

            observations = observe_stock(remote, arch, probe)
            if collect_rpmdb is not None:
                collect_rpmdb(remote, lambda: rpmdb_evidence.guest_export(work, port), observations)
            again = remote(["/bin/sh", "-c", GUEST_IDENTITY])
            require(again.returncode == 0 and parse_identity(again.stdout, nonce, arch) == before,
                    "Alma stock observation spans different guest boots")
            result = {"format": REPORT_FORMAT, "scope": "stock-preflight", "commit": commit, "architecture": arch,
                      "distribution": "almalinux", "release": RELEASE, "boot_id": before["boot_id"],
                      "image": image, "uefi": uefi, "probe_rpm": probe_rpm, "observations": observations}
            if collect_solver is not None:
                collect_solver(work, port, nonce, before, remote, result)
            return result


def validate_report(report, arch, commit):
    require(set(report) == {"format", "scope", "commit", "architecture", "distribution", "release", "boot_id", "image",
                            "uefi", "probe_rpm", "observations"} and
            (report["format"], report["scope"], report["commit"], report["architecture"], report["distribution"], report["release"]) ==
            (REPORT_FORMAT, "stock-preflight", commit, arch, "almalinux", RELEASE) and vm.BOOT.fullmatch(report["boot_id"]),
            "stock preflight report scope or revision differs")
    image = report["image"]
    require(set(image) == {"filename", "sha256", "signer", "signature_date", "raw_sha256"} and
            (image["filename"], image["sha256"], image["signer"]) ==
            (assets.image_name(arch), assets.IMAGE_SHA256[arch], assets.ALMA_KEY) and
            image["signature_date"] in (assets.SIGNATURE_DATE, CLOUD_SIGNATURE_DATE) and
            vm.HASH.fullmatch(image["raw_sha256"]), "stock image report provenance differs")
    require(report["probe_rpm"] == {"filename": f"almalinux-gpg-keys-9.9-1.el9.{assets.NATIVE_ARCH[arch]}.rpm",
                                   "sha256": PROBE_RPM_SHA256[arch], "signer": assets.ALMA_KEY}, "stock RPM probe provenance differs")
    uefi = report["uefi"]
    if arch == "arm64":
        require(uefi["package"]["name"] == firmware.FIRMWARE_PACKAGE and uefi["package"]["version"] == firmware.FIRMWARE_VERSION and
                vm.HASH.fullmatch(uefi["package"]["sha256"]) and
                all(uefi[kind]["filename"] == name and vm.HASH.fullmatch(uefi[kind]["sha256"])
                    for kind, name in firmware.FIRMWARE_FILES.items()) and uefi["code"]["sha256"] != uefi["vars"]["sha256"],
                "stock arm64 UEFI provenance differs")
    else:
        require(uefi is None, "unexpected stock amd64 firmware")
    observed = report["observations"]
    require(set(observed) == {"tools", "python", "rpmdb", "installed_rpms", "rpm2archive_stdin", "dependencies_in_loader_cache", "ovs_libraries_in_loader_cache",
                              "rpmdb_declares_mlx5_abi", "selinux"} and set(observed["tools"]) == set(TOOLS) and
            set(observed["rpmdb"]) == set(PACKAGES) and observed["rpm2archive_stdin"] in ("verified", "missing", "unavailable") and
            (observed["rpm2archive_stdin"] == "missing") == (observed["tools"]["rpm2archive"] == "missing") and
            set(observed["dependencies_in_loader_cache"]) == set(STOCK_LIBRARIES + ARCH_LIBRARIES[arch]) and
            set(observed["ovs_libraries_in_loader_cache"]) == set(OVS_LIBRARIES), "stock observation coverage differs")
    installed = observed["installed_rpms"]
    require(isinstance(installed, dict) and set(installed) == {"state", "nevra"} and
            installed["state"] in ("observed", "unavailable", "missing") and
            observed["tools"]["rpm"] in ("present", "missing") and
            (installed["state"] == "missing") == (observed["tools"]["rpm"] == "missing") and
            (valid_installed_rpms(installed["nevra"], arch) if installed["state"] == "observed" else installed["nevra"] == []),
            "stock installed RPM evidence differs")
    security = observed["selinux"]
    require(set(security) == {"mode", "kernel_mode", "enforcing_verified", "modules", "expected_path_labels"} and security["mode"] in
            ("Enforcing", "Permissive", "Disabled", "unknown") and security["kernel_mode"] in ("enforcing", "permissive", "unknown") and
            security["enforcing_verified"] is ((security["mode"], security["kernel_mode"]) == ("Enforcing", "enforcing")) and
            set(security["modules"]) == {"openvswitch", "openvswitch-custom"} and set(security["expected_path_labels"]) == set(POLICY_PATHS),
            "stock SELinux observation coverage differs")


def stock_report_bytes(report):
    return (json.dumps(report, indent=2) + "\n").encode("ascii")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=assets.NATIVE_ARCH, required=True)
    parser.add_argument("--commit", required=True)
    parser.add_argument("--verify-report", type=Path, help="validate a retained stock-only JSON report without starting QEMU")
    parser.add_argument("--rpmdb-evidence", type=Path, help="optionally capture a separate RPMDB artifact in an existing empty directory")
    parser.add_argument("--run-id", type=int, help="exact workflow run for the separate RPMDB artifact")
    parser.add_argument("--run-attempt", type=int, help="exact workflow attempt for the separate RPMDB artifact")
    parser.add_argument("--solve-metadata", type=Path, help="optional verified signed metadata directory for same-boot dry solve")
    parser.add_argument("--solve-metadata-sha256", help="exact metadata.json SHA-256 for same-boot dry solve")
    parser.add_argument("--solve-report", type=Path, help="new separate same-boot dry solve receipt")
    args = parser.parse_args()
    require(re.fullmatch(r"[a-f0-9]{40}", args.commit), "exact stock preflight source revision required")
    if args.rpmdb_evidence is not None:
        require(args.verify_report is None, "use the separate RPMDB artifact verifier")
        rpmdb_evidence.check_run(args.run_id, args.run_attempt)
    else:
        require(args.run_id is None and args.run_attempt is None, "run and attempt are used only for RPMDB evidence")
    solve_requested = any((args.solve_metadata, args.solve_metadata_sha256, args.solve_report))
    if solve_requested:
        require(args.rpmdb_evidence is not None and args.solve_metadata is not None and args.solve_report is not None and
                assets.SHA256.fullmatch(args.solve_metadata_sha256 or "") and
                args.solve_report.parent.resolve(strict=True) == args.solve_report.absolute().parent and
                not os.path.lexists(args.solve_report), "use exact RPMDB evidence, metadata and a new solver receipt")
    if args.verify_report is not None:
        raw = assets.read_asset(args.verify_report.resolve(strict=True), MAX_REPORT)
        validate_report(json.loads(raw), args.arch, args.commit)
        return
    require(sys.platform == "linux" and os.geteuid() != 0 and os.uname().machine == assets.NATIVE_ARCH[args.arch],
            "run stock preflight on an unprivileged native Linux host")
    for binary in (vm.ARCH[args.arch][0], "qemu-img", "cloud-localds", "genisoimage", "ssh", "ssh-keygen", "curl", "gpg"):
        require(shutil.which(binary), f"stock preflight host tool unavailable: {binary}")
    os.umask(0o077)
    signal.signal(signal.SIGTERM, lambda *_: sys.exit("Alma stock preflight interrupted"))
    exported = None
    solver_result = None

    def collect(remote, export, observations):
        nonlocal exported
        exported = rpmdb_evidence.capture(remote, export, observations["installed_rpms"],
                                          lambda: observe_installed_rpms(remote, args.arch, observations["tools"]["rpm"]))

    def solve(work, port, nonce, before, remote, report):
        from alma9_dry_solve import bind_solver_boot, guest_report_identity, observe_in_guest

        nonlocal solver_result
        validate_report(report, args.arch, args.commit)
        raw = stock_report_bytes(report)
        result = observe_in_guest(work, port, nonce, before, report, raw, args.run_id, args.run_attempt,
                                  args.solve_metadata.absolute(), args.solve_metadata_sha256, exported)
        identity = guest_report_identity(report, raw, args.run_id, args.run_attempt, args.solve_metadata_sha256)
        solver_result = bind_solver_boot(result, identity, before, nonce, remote)

    result = qualification(args.arch, args.commit, collect if args.rpmdb_evidence is not None else None,
                           solve if solve_requested else None)
    validate_report(result, args.arch, args.commit)
    raw = stock_report_bytes(result)
    if args.rpmdb_evidence is not None:
        reason, headers = exported
        rpmdb_evidence.publish(args.rpmdb_evidence.absolute(), result, raw, args.run_id, args.run_attempt, reason, headers)
    if solve_requested:
        with args.solve_report.open("x", encoding="ascii", newline="\n") as receipt:
            json.dump(solver_result, receipt, indent=2)
            receipt.write("\n")
    sys.stdout.write(raw.decode("ascii"))


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, KeyError, TypeError, subprocess.TimeoutExpired) as error:
        raise SystemExit(f"Alma stock preflight failed: {error}") from None
