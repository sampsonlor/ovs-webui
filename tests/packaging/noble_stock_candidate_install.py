"""Opt-in disposable Noble guest witness for the seven reviewed stock DEBs."""

import argparse
from collections import Counter
import json
import os
from pathlib import Path
import re
import secrets
import signal
import socket
import stat
import subprocess
import sys
import tempfile
from types import SimpleNamespace

import noble_apt_candidate as apt
import noble_ovs_boot_rehearsal as boot
import noble_ovs_daemon_rehearsal as daemon
import qemu_lifecycle as qemu
import qemu_readonly_inputs as media
import ubuntu_qemu_pilot as noble
from noble_ovs_conversion_rehearsal import MAX_MEMBER, json_bytes, read_regular, write_new
from noble_ovs_transition_inputs import NATIVE_MACHINE, require_native_host


SCOPE = "native-isolated-noble-stock-candidate-install"
ROOT = boot.ROOT
MARKER = ROOT / "stock-install-admission.json"
CANDIDATE = ROOT / "artifacts/signed/candidate"
POLICY = Path("/usr/sbin/policy-rc.d")
POLICY_BYTES = b"#!/bin/sh\nexit 101\n"
UNITS = ("openvswitch-switch.service", "ovs-record-hostname.service", "ovs-vswitchd.service", "ovsdb-server.service")
UNIT_ROOTS = (Path("/etc/systemd/system"), Path("/run/systemd/system"), Path("/usr/lib/systemd/system"))
ENABLEMENT = {
    "openvswitch-switch.service": UNIT_ROOTS[0] / "multi-user.target.wants/openvswitch-switch.service",
    "ovs-record-hostname.service": UNIT_ROOTS[0] / "openvswitch-switch.service.requires/ovs-record-hostname.service",
}
PRISTINE = tuple(map(Path, ("/etc/openvswitch", "/var/lib/openvswitch", "/run/openvswitch", "/var/log/openvswitch",
                            "/etc/default/openvswitch-switch", "/etc/init.d/openvswitch-switch", "/usr/bin/ovs-vsctl",
                            "/usr/sbin/ovs-vswitchd", "/usr/sbin/ovsdb-server", "/usr/share/openvswitch")))
VERSION = "3.3.9"
SCHEMA = Path("/usr/share/openvswitch/vswitch.ovsschema")
EXECUTABLES = {
    "ovsdb-server": ("/usr/sbin/ovsdb-server", "openvswitch-common"),
    "ovs-vswitchd": ("/usr/lib/openvswitch-switch/ovs-vswitchd", "openvswitch-switch"),
    "ovsdb-tool": ("/usr/bin/ovsdb-tool", "openvswitch-common"),
    "ovs-vsctl": ("/usr/bin/ovs-vsctl", "openvswitch-switch"),
    "ovs-ofctl": ("/usr/bin/ovs-ofctl", "openvswitch-common"),
    "ovs-appctl": ("/usr/bin/ovs-appctl", "openvswitch-common"),
}
OBSERVED = {
    "amd64": "125622ada00665f942eeb29383964f928d686fc8bbc7d7df7b0735879ab33fc1",
    "arm64": "454e26ab7b1d78d6addfb384d4a46eef8231472c986452453f37d68e93adfa56",
}
PYTHON_EXTENSION = {
    "amd64": "ea02d45a4aefc037c051094cc0fdab3730c5bcc698528a2edd0f46f986b3e815",
    "arm64": "8beda313f1c87f66c8a9fef6bbf8954afd70507276ad59f50f94b13a90e460ea",
}
ENV = {**apt.ENV, "PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "HOME": str(ROOT),
       "DEBIAN_FRONTEND": "noninteractive", "OVS_FORCE_RELOAD_KMOD": "no"}
MAX_COMMAND = 1 << 20
INSTALL_OPT_IN = "OVS_WEBUI_CI_NOBLE_STOCK_INSTALL"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def progress(message):
    print("package fixture stage: " + message, file=sys.stderr, flush=True)


def command(argv, work, *, timeout=15):
    # The reviewed stock package scripts are bounded independently. Do not
    # restrict native dpkg's executable and package database file writes.
    result = subprocess.run(argv, cwd=work, env=ENV, capture_output=True, stdin=subprocess.DEVNULL,
                            timeout=timeout, check=False)
    require(result.returncode == 0 and len(result.stdout) < MAX_COMMAND and len(result.stderr) < MAX_COMMAND,
            "fixed guest command failed: " + Path(argv[0]).name)
    return result.stdout


def marker(nonce, identity):
    return {"scope": SCOPE, "nonce": nonce, **identity}


def guest_guard(nonce, identity):
    boot.in_guest(CANDIDATE, nonce, identity)
    require(not os.path.samefile("/proc/self/ns/mnt", "/proc/1/ns/mnt"), "private guest mount namespace required")
    attr = MARKER.lstat()
    require(stat.S_ISREG(attr.st_mode) and attr.st_uid == 0 and attr.st_mode & 0o077 == 0
            and boot.load_json(read_regular(MARKER, 1024)) == marker(nonce, identity),
            "dedicated disposable stock-install admission differs")
    require(apt.current_boot() == identity["boot_id"], "guest boot changed")
    for tool in ("/usr/bin/dpkg", "/usr/bin/dpkg-query", "/usr/bin/systemctl", "/usr/bin/python3.12"):
        info = apt.trusted_path(Path(tool), stat.S_ISREG)
        require(info.st_mode & 0o111 and not info.st_mode & 0o6000, "unexpected guest executable")


def pristine_service_paths():
    mask_paths = tuple(root / unit for root in UNIT_ROOTS for unit in UNITS)
    absent = (*PRISTINE, *mask_paths, *ENABLEMENT.values(), POLICY)
    require(all(not os.path.lexists(path) for path in absent), "pre-existing OVS service or configuration state")
    for root in (UNIT_ROOTS[1], POLICY.parent):
        apt.trusted_path(root, stat.S_ISDIR)


def inventory(raw, arch):
    require(0 < len(raw) <= apt.MAX_STATUS and b"\x00" not in raw, "dpkg inventory size differs")
    result = {}
    for stanza in raw.decode("utf-8").strip("\n").split("\n\n"):
        fields = {}
        for line in stanza.splitlines():
            if line.startswith((" ", "\t")):
                continue
            name, colon, value = line.partition(":")
            require(colon and name not in fields and re.fullmatch(r"[A-Za-z0-9-]+", name),
                    "invalid dpkg inventory field")
            fields[name] = value.strip()
        package, native = fields.get("Package", ""), fields.get("Architecture", "")
        status, version = fields.get("Status", ""), fields.get("Version", "")
        key = package, native
        words = status.split()
        require(re.fullmatch(apt.NAME, package) and native in (arch, "all") and key not in result and
                len(words) == 3 and words[1] == "ok", "wrong or unhealthy dpkg identity")
        installed = words[0] in ("install", "hold") and words[2] == "installed" and re.fullmatch(apt.VERSION, version)
        residual = words[0] in ("deinstall", "purge", "unknown") and words[2] in ("config-files", "not-installed")
        require(installed or residual, "unsettled native dpkg package state")
        result[key] = (status, version)
    return result


def require_exact_additions(before, after, rows):
    require(all(after.get(key) == value for key, value in before.items()), "existing dpkg package state changed")
    wanted = {(name, row["architecture"]): ("install ok installed", row["version"]) for name, row in rows.items()}
    added = {key: value for key, value in after.items() if key not in before}
    require(added == wanted, "installed dpkg package delta differs from exact seven approved archives")
    return wanted


def install_order(plan, arch, boot_id, status, rows):
    require(plan["architecture"] == arch and plan["boot_id"] == boot_id and plan["simulated_only"] is True and
            plan["scope"] == apt.SCOPE and plan["stock_receipt_sha256"] == apt.STOCK_PINS[arch] and
            plan["dpkg_status_sha256"] == plan["dpkg_status_after_sha256"] == apt.digest(status),
            "simulation does not bind the current native dpkg bytes")
    actions = plan["actions"]
    canonical = json.dumps(actions, separators=(",", ":"), sort_keys=True).encode()
    require(apt.digest(canonical) == plan["actions_sha256"] == OBSERVED[arch],
            "resolver actions differ from reviewed native witness")
    counts = Counter((event["action"], event["package"]) for event in actions)
    require(counts == Counter((step, name) for step in ("Inst", "Conf") for name in rows),
            "resolver operations differ from the exact seven packages")
    for event in actions:
        row = rows[event["package"]]
        require(event["version"] == row["version"] and event["architecture"] == row["architecture"],
                "resolver action package identity differs")
    return [event["package"] for event in actions if event["action"] == "Inst"]


def fences(work, *, establish=False):
    masks = [UNIT_ROOTS[1] / unit for unit in UNITS]
    if establish:
        write_new(POLICY, POLICY_BYTES, mode=0o755)
        for mask in masks:
            mask.symlink_to("/dev/null")
        command(["/usr/bin/systemctl", "--system", "daemon-reload"], work)
    policy = apt.trusted_path(POLICY, stat.S_ISREG)
    require(policy.st_mode & 0o777 == 0o755 and apt.read_bounded(POLICY, 128) == POLICY_BYTES,
            "guest autostart policy changed")
    for mask in masks:
        item = mask.lstat()
        require(stat.S_ISLNK(item.st_mode) and item.st_uid == 0 and os.readlink(mask) == "/dev/null",
                "guest OVS runtime mask changed")
    recorded = {}
    for unit in UNITS:
        status = command(["/usr/bin/systemctl", "--system", "show", "--property=LoadState,ActiveState",
                          unit], work).decode("ascii").splitlines()
        require(set(status) == {"LoadState=masked", "ActiveState=inactive"}, "vendor OVS service escaped its mask")
    for unit, link in ENABLEMENT.items():
        if os.path.lexists(link):
            member = link.lstat()
            require(stat.S_ISLNK(member.st_mode) and member.st_uid == 0 and link.resolve(strict=True) == UNIT_ROOTS[2] / unit,
                    "unexpected vendor service enablement link")
            recorded[unit] = "package-enable-link-recorded"
        else:
            recorded[unit] = "enable-link-absent"
    return {"policy_exit": 101, "masked_inactive": list(UNITS), "vendor_enablement": recorded}


def dpkg_identity(work, rows):
    format_fields = "\\t".join("$" + "{" + field + "}" for field in ("Package", "Architecture", "Version", "Status"))
    fields = command(["/usr/bin/dpkg-query", "-W", "-f=" + format_fields + "\\n", *sorted(rows)],
                     work).decode("ascii").splitlines()
    inspected = {tuple(line.split("\t")) for line in fields}
    require(len(fields) == len(rows) and inspected == {
        (name, row["architecture"], row["version"], "install ok installed") for name, row in rows.items()
    }, "native dpkg-query tuple differs")
    require(not command(["/usr/bin/dpkg", "--audit"], work), "native dpkg audit is not clean")


def owner(work, path, package, arch):
    matches = command(["/usr/bin/dpkg-query", "-S", str(path)], work).decode("ascii").splitlines()
    require(len(matches) == 1 and matches[0] in (f"{package}: {path}", f"{package}:{arch}: {path}"),
            "installed runtime path has unexpected package owner")


def runtime_witness(work, arch, manifest):
    package_payloads = manifest["slots"]["candidate"]["packages"]
    runtime = {}
    for name, (pathname, package) in EXECUTABLES.items():
        path = Path(pathname)
        owner(work, path, package, arch)
        pin = package_payloads[package]["payload"]["bin/" + name]
        raw = apt.read_bounded(path, MAX_MEMBER)
        require((len(raw), apt.digest(raw)) == (pin["size"], pin["sha256"]), "installed OVS executable differs from signed payload")
        runtime[name] = {"path": path, "sha256": pin["sha256"]}
    require(Path("/usr/sbin/ovs-vswitchd").resolve(strict=True) == runtime["ovs-vswitchd"]["path"], "OVS alternatives target differs")
    owner(work, SCHEMA, "openvswitch-switch", arch)
    schema_pin = package_payloads["openvswitch-switch"]["payload"]["vswitch.ovsschema"]
    schema = apt.read_bounded(SCHEMA, MAX_MEMBER)
    require((len(schema), apt.digest(schema)) == (schema_pin["size"], schema_pin["sha256"]),
            "installed OVSDB schema differs from signed payload")
    schema_identity = json.loads(schema)
    require(schema_identity["name"] == "Open_vSwitch" and schema_identity["version"] == schema_pin["version"] == "8.5.1",
            "installed OVSDB schema identity differs")

    for name in daemon.DAEMON_NAMES:
        lines = daemon.native_command(work, work, runtime, name, "--version").splitlines()
        require(lines and lines[0] == f"{name} (Open vSwitch) {VERSION}", "installed OVS daemon version differs")
    native_python = command(["/usr/bin/python3.12", "-I", "-B", "-c",
                             "import ovs._json, ovs.version; print(ovs.version.VERSION); print(ovs._json.__file__)"],
                            work).decode("ascii").splitlines()
    extension = Path(f"/usr/lib/python3/dist-packages/ovs/_json.cpython-312-{NATIVE_MACHINE[arch]}-linux-gnu.so")
    require(native_python == [VERSION, str(extension)], "native Python OVS extension identity differs")
    owner(work, extension, "python3-openvswitch", arch)
    require(apt.digest(apt.read_bounded(extension, apt.MAX_DEB)) == PYTHON_EXTENSION[arch],
            "native Python OVS extension differs from signed payload")

    db_path = work / "native.db"
    daemon.native_command(work, work, runtime, "ovsdb-tool", "create", db_path, SCHEMA)
    with daemon.running_pair(work, runtime, db_path, "native") as (run, children):
        def call(name, *args):
            return daemon.native_command(work, run, runtime, name, *args)

        def rpc(method, params):
            return daemon.ovsdb_rpc(run / "db.sock", children["ovsdb-server"][0], method, params)

        live_schema = rpc("get_schema", ["Open_vSwitch"])
        limit = live_schema["tables"]["Flow_Table"]["columns"]["prefixes"]["type"]["max"]
        require((live_schema["name"], live_schema["version"], limit) == ("Open_vSwitch", "8.5.1", 4),
                "native live OVSDB schema differs from installed payload")
        bridge_marker = secrets.token_hex(16)
        daemon.seed_topology(call, rpc, run, bridge_marker)
        live_rows = daemon.rows(rpc)
        [bridge] = live_rows["Bridge"]
        [root] = live_rows["Open_vSwitch"]
        require(bridge["name"] == daemon.BRIDGE and bridge["datapath_type"] == "dummy" and
                dict(root["external_ids"][1]).get(daemon.MARKER_KEY) == bridge_marker,
                "private native OVSDB topology differs")
        socket = run / f"{daemon.BRIDGE}.mgmt"
        daemon.wait_for(socket.is_socket, children, "native dummy switch socket did not become ready")
        with daemon.connect_peer(socket, children["ovs-vswitchd"][0]):
            pass
        pids = {name: daemon.process_identity(*children[name], run, pidfile)
                for name, pidfile in zip(daemon.DAEMON_NAMES, ("db.pid", "switch.pid"))}
    return {"schema": live_schema["version"], "schema_sha256": schema_pin["sha256"], "processes": pids,
            "dummy_bridge_observed": True, "python_extension_sha256": PYTHON_EXTENSION[arch],
            "database_sha256": apt.digest(apt.read_bounded(db_path, 32 << 20))}


def guest_install(nonce, identity):
    guest_guard(nonce, identity)
    arch, guest_boot, daemon_sha = identity["architecture"], identity["boot_id"], identity["input_manifest_sha256"]
    pristine_service_paths()
    receipt = apt.read_bounded(CANDIDATE / apt.STOCK_RECEIPT, apt.MAX_OUTPUT)
    rows = apt.pinned_rows(receipt, arch, daemon_sha)
    manifest_raw = read_regular(CANDIDATE.parent / "manifest.json", apt.MAX_OUTPUT)
    require(apt.digest(manifest_raw) == daemon_sha, "guest signed daemon manifest changed")
    manifest = boot.load_json(manifest_raw)

    plan = apt.publish_and_probe(CANDIDATE, arch, guest_boot, daemon_sha)
    status_stamp, raw = apt.read_status()
    order = install_order(plan, arch, guest_boot, raw, rows)
    apt.parse_status(raw, arch, set(rows))
    prior = inventory(raw, arch)
    progress("noble-stock-install-preconditions-verified")

    with tempfile.TemporaryDirectory(dir=ROOT, prefix="si-") as temporary:
        work = Path(temporary)
        require(not command(["/usr/bin/dpkg", "--audit"], work), "baseline dpkg audit is not clean")
        paths = {}
        for name, source in apt.fixture_sources(CANDIDATE, rows).items():
            row = rows[name]
            target = work / row["basename"]
            write_new(target, apt.signed_bytes(source, row))
            paths[name] = target
        pristine_service_paths()
        guest_guard(nonce, identity)
        before_fences = fences(work, establish=True)
        for name, path in paths.items():
            apt.signed_bytes(path, rows[name])
        require(apt.read_status() == (status_stamp, raw) and apt.current_boot() == guest_boot,
                "live dpkg state or boot changed before mutation")

        command(["/usr/bin/dpkg", "--install", "--", *[str(paths[name]) for name in order]], work, timeout=180)
        progress("noble-stock-install-dpkg-completed")
        after_stamp, after = apt.read_status()
        require_exact_additions(prior, inventory(after, arch), rows)
        dpkg_identity(work, rows)
        fences(work)
        expected = Path("/etc/openvswitch/conf.db")
        require(expected.is_symlink() and os.readlink(expected) == "/var/lib/openvswitch/conf.db" and
                not expected.exists() and not os.path.lexists("/run/openvswitch/db.sock"),
                "stock package configuration or fenced daemon state differs")
        progress("noble-stock-install-inventory-verified")
        installed = runtime_witness(work, arch, manifest)
        service = fences(work)
        require(apt.read_status() == (after_stamp, after) and apt.current_boot() == guest_boot and
                not os.path.lexists("/run/openvswitch/db.sock"), "dpkg changed during native runtime witness")
        return {"scope": SCOPE, "architecture": arch, "boot_id": guest_boot,
                "stock_receipt_sha256": apt.STOCK_PINS[arch], "daemon_manifest_sha256": daemon_sha,
                "reviewed_simulation_actions_sha256": plan["actions_sha256"],
                "before_dpkg_status_sha256": apt.digest(raw), "after_dpkg_status_sha256": apt.digest(after),
                "installed_packages": [{"package": name, "version": rows[name]["version"],
                                        "architecture": rows[name]["architecture"], "sha256": rows[name]["sha256"]}
                                       for name in order],
                "package_method": "local-dpkg-install", "services_before": before_fences,
                "services_after": service, "installed_runtime": installed}


def build_install_inputs(work, arch, signed, libraries, daemon_sha):
    layout = {"manifest": ("artifacts/signed/manifest.json", apt.MAX_OUTPUT)}
    inputs = {"manifest": (signed / "manifest.json", daemon_sha)}
    for name in apt.OVS[:2]:
        key = "candidate-" + name
        layout[key] = ("artifacts/signed/candidate/" + name + ".deb", apt.MAX_DEB)
        inputs[key] = (signed / "candidate" / (name + ".deb"), boot.APPROVED_PACKAGES[arch]["candidate"][name])
    for name, row in boot.tool_libraries(arch, True).items():
        layout[name] = ("artifacts/libraries/" + name + ".deb", row["size"])
        inputs[name] = (libraries / (name + ".deb"), row["sha256"])
    for script in (*boot.SCRIPTS, Path(__file__).name):
        path = Path(__file__) if script == Path(__file__).name else Path(boot.__file__).with_name(script)
        layout[script] = ("launcher/tests/packaging/" + script, 1 << 20)
        inputs[script] = (path, apt.digest(read_regular(path, 1 << 20)))
    apt.add_inputs(work, arch, signed, daemon_sha, layout, inputs)
    return layout, media.build_validated(work, layout, inputs)


LABEL_OVERLAY = r"""
from pathlib import Path
import json,os,sys
identity = json.loads(STOCK_INSTALL_IDENTITY)
assert os.geteuid() == 0 and identity["machine_id"] == machine and identity["boot_id"] == boot
proof = {"scope": "native-isolated-noble-stock-candidate-install", "nonce": nonce, **identity}
with (root / "stock-install-admission.json").open("x", encoding="ascii") as stream:
    json.dump(proof, stream, separators=(",", ":"), sort_keys=True)
"""


def verify_host_report(report, identity, rows):
    arch = identity["architecture"]
    require(report["scope"] == SCOPE and report["architecture"] == arch and report["boot_id"] == identity["boot_id"] and
            report["daemon_manifest_sha256"] == identity["input_manifest_sha256"] and
            report["stock_receipt_sha256"] == apt.STOCK_PINS[arch] and
            report["reviewed_simulation_actions_sha256"] == OBSERVED[arch] and report["package_method"] == "local-dpkg-install",
            "native candidate install lineage differs")
    installs = report["installed_packages"]
    require(len(installs) == 7 and {row["package"]: row for row in installs} == {
        name: {key: value for key, value in row.items() if key in ("package", "version", "architecture", "sha256")}
        for name, row in rows.items()
    }, "native candidate install evidence contains different archives")
    require(report["before_dpkg_status_sha256"] != report["after_dpkg_status_sha256"] and all(
        apt.SHA.fullmatch(report[key]) for key in ("before_dpkg_status_sha256", "after_dpkg_status_sha256")),
        "native package install did not change dpkg state as expected")
    observed = report["installed_runtime"]
    require(observed["schema"] == "8.5.1" and set(observed["processes"]) == set(daemon.DAEMON_NAMES) and
            observed["dummy_bridge_observed"] is True and
            observed["python_extension_sha256"] == PYTHON_EXTENSION[arch], "native OVS runtime witness differs")
    return report


def run_host(args):
    require(os.environ.get(INSTALL_OPT_IN) == "1" and os.environ.get("GITHUB_ACTIONS") == "true" and
            os.environ.get("RUNNER_ENVIRONMENT") == "github-hosted" and
            os.environ.get("GITHUB_REPOSITORY") == "sampsonlor/ovs-webui",
            "native stock install requires the opt-in hosted repository runner")
    require_native_host(args.arch)
    require(60 <= args.boot_timeout <= 900 and apt.SHA.fullmatch(args.manifest_sha256),
            "unexpected native boot budget or signed manifest SHA256")
    os.umask(0o077)
    serial = args.arch == "arm64"
    nonce = secrets.token_hex(16)
    with tempfile.TemporaryDirectory(prefix="noble-stock-ovs-install-") as directory:
        work = Path(directory).resolve()
        layout, rows = build_install_inputs(work, args.arch, args.inputs, args.libraries, args.manifest_sha256)
        archived = apt.pinned_rows(apt.read_bounded(args.inputs / apt.STOCK_RECEIPT, apt.MAX_OUTPUT),
                                   args.arch, args.manifest_sha256)
        medium = work / media.MEDIA_FILE
        medium.chmod(0o400)
        media_sha = noble.digest(medium)
        image = noble.prepare_image(work, args.arch, "ubuntu")
        image.chmod(0o400)
        base_sha = noble.digest(image)
        qemu.copy_verified(image, work / "base.raw", base_sha, qemu.MAX_DISK, sparse=True)
        (work / "base.raw").chmod(0o400)
        if serial:
            from qemu_serial_ssh import HOST_KEY_PORT

            port = HOST_KEY_PORT
            (work / "serial-ssh-proxy.py").write_bytes(Path(boot.__file__).with_name("qemu_serial_ssh.py").read_bytes())
            boot.stage_arm_firmware(work)
        else:
            with socket.socket() as listener:
                listener.bind(("127.0.0.1", 0))
                port = listener.getsockname()[1]
        qemu.command(["qemu-img", "create", "-f", "qcow2", "-F", "raw", "-b", "base.raw", "overlay.qcow2"], work)
        overlay = work / "overlay.qcow2"
        original = overlay.lstat()
        overlay_sha = boot.overlay_identity(overlay, original, nonce)
        qemu.make_seed(work, nonce, port, package_network=True, loopback_banner=serial, serial_ssh=serial)
        vm_args = qemu.qemu_arguments(args.arch, port, serial, distribution="ubuntu", serial_ssh=serial) + media.qemu_args()
        probe = SimpleNamespace(arch=args.arch, distribution="ubuntu", release="24.04", guest_python="/usr/bin/python3",
                                boot_timeout=args.boot_timeout, manifest_sha256=args.manifest_sha256)
        with qemu.launched(vm_args, work) as vm:
            port = qemu.SerialEndpoint(port, vm.pid) if serial else port
            with qemu.boot_endpoint(work, port) as endpoint:
                guest = qemu.wait_guest(vm, work, endpoint, probe, nonce)
                identity = boot.boot_identity(probe, guest, overlay_sha)
                identity_json = json.dumps(identity, separators=(",", ":"), sort_keys=True)
                prepare = qemu.GUEST_PREPARE + "\nSTOCK_INSTALL_IDENTITY = " + repr(identity_json) + "\n" + LABEL_OVERLAY
                qemu.guest(work, endpoint, [probe.guest_python, "-I", "-B", "-c", prepare,
                                           nonce, guest["machine_id"], guest["boot_id"]], action="prepare")
                boot.load_guest_inputs(work, endpoint, probe.guest_python, nonce, guest, layout, rows)
                result = qemu.guest(work, endpoint,
                                    ["/usr/bin/unshare", "--net", "--mount", "--propagation", "private", "--",
                                     probe.guest_python, "-E", "-s", "-B",
                                     str(ROOT / "launcher/tests/packaging" / Path(__file__).name),
                                     "guest", nonce, identity_json], action="candidate-stock-install", timeout=330)
                require(0 < len(result.stdout) <= apt.MAX_OUTPUT, "native install evidence exceeds bound")
                report = verify_host_report(boot.load_json(result.stdout), identity, archived)
                qemu.require_qemu_running(vm, work, "native Noble stock candidate installed witness")
                require(boot.overlay_identity(overlay, original, nonce) == overlay_sha and noble.digest(medium) == media_sha,
                        "disposable stock overlay or input medium identity changed")
        return {**report, "overlay_sha256": overlay_sha, "input_media_sha256": media_sha, "base_raw_sha256": base_sha,
                "cloud_image_sha256": noble.IMAGE_SHA256[args.arch], "offline_input_count": len(rows)}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    modes = parser.add_subparsers(dest="mode", required=True)
    run = modes.add_parser("run")
    run.add_argument("--arch", choices=NATIVE_MACHINE, required=True)
    run.add_argument("--inputs", type=Path, required=True)
    run.add_argument("--libraries", type=Path, required=True)
    run.add_argument("--manifest-sha256", required=True)
    run.add_argument("--boot-timeout", type=int, default=450)
    guest = modes.add_parser("guest")
    guest.add_argument("nonce")
    guest.add_argument("identity")
    args = parser.parse_args()
    if args.mode == "guest":
        require(len(args.identity) < 512, "unexpected dedicated guest identity size")
        report = guest_install(args.nonce, boot.load_json(args.identity))
    else:
        signal.signal(signal.SIGTERM, lambda *_: sys.exit("native stock install interrupted"))
        report = run_host(args)
    sys.stdout.buffer.write(json_bytes(report))


if __name__ == "__main__":
    try:
        main()
    except ValueError as error:
        sys.exit(f"Noble stock install unavailable: {error}")
    except (OSError, RuntimeError, TypeError, KeyError, subprocess.SubprocessError) as error:
        sys.exit(f"Noble stock install unavailable ({type(error).__name__})")
