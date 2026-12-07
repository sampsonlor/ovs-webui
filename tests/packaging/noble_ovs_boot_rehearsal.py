"""Exercise the signed Noble OVS transition and rollback across two isolated guest boots."""

import argparse
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import signal
import socket
import stat
import subprocess
import sys
import tempfile
from types import SimpleNamespace

import qemu_lifecycle as qemu
import qemu_readonly_inputs as media
import ubuntu_qemu_pilot as noble
from noble_ovs_conversion_rehearsal import (
    APPROVED_PACKAGES, APPROVED_SCHEMAS, MAX_MANIFEST, checksum, json_bytes, read_regular, stage_inputs,
    stage_tool_libraries, tool_libraries, write_new,
)
from noble_ovs_daemon_rehearsal import DAEMON_NAMES, DAEMON_VERSIONS, native_command, prepare_handoff, restore_handoff
from noble_ovs_transition_inputs import NATIVE_MACHINE, REVIEWED_SNAPSHOT, require, require_native_host
from ubuntu_ovs_debs import MAX_DEB, unique_object


SCHEMA = "noble-ovs-boot-bound-rollback.v1"
SCOPE = "isolated-noble-ovs-two-boot-rollback"
ROOT = Path(qemu.GUEST_ROOT)
MARKER = Path("/etc/ovs-webui-package-ci.json")
BOOT = Path("/proc/sys/kernel/random/boot_id")
MACHINE = Path("/etc/machine-id")
INTENT = "rollback.json"
HEX_ID = re.compile(r"[0-9a-f]{32}")
HEX_DIGEST = re.compile(r"[0-9a-f]{64}")
SCRIPTS = (
    "guest_os_release.py", "noble_ovs_boot_rehearsal.py", "noble_ovs_conversion_rehearsal.py",
    "noble_ovs_daemon_rehearsal.py", "noble_ovs_transition_inputs.py", "provision_dummy_ovs.py",
    "qemu_lifecycle.py", "qemu_readonly_inputs.py", "ubuntu_ovs_debs.py", "ubuntu_qemu_pilot.py",
)
DAEMON_PACKAGES = dict(zip(DAEMON_NAMES, ("openvswitch-common", "openvswitch-switch")))


def load_json(raw):
    return json.loads(raw, object_pairs_hook=unique_object)


def fsync_path(path):
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def public_phase(boot, phase):
    rows = phase["rows"]
    return {"boot_id": boot, "schema": phase["schema"], "rows_sha256": checksum(json_bytes(rows)),
            "base_rows_sha256": checksum(json_bytes({key: row for key, row in rows.items() if key != "Flow_Table"})),
            "flow_table_id_sha256": checksum(json_bytes([row["_uuid"] for row in rows["Flow_Table"]])),
            "processes": phase["processes"], "forwarding": phase["forwarding"]}


def validate_identity(identity):
    require(set(identity) == {"architecture", "machine_id", "boot_id", "overlay_sha256", "input_manifest_sha256"} and
            identity["architecture"] in NATIVE_MACHINE and HEX_ID.fullmatch(identity["machine_id"]) and
            identity["machine_id"] != "0" * 32 and qemu.BOOT.fullmatch(identity["boot_id"]) and
            all(HEX_DIGEST.fullmatch(identity[key]) for key in ("overlay_sha256", "input_manifest_sha256")),
            "invalid boot evidence identity")


def require_changed_boot(before, after):
    validate_identity(before)
    validate_identity(after)
    require(before["boot_id"] != after["boot_id"] and all(before[key] == after[key] for key in before if key != "boot_id"),
            "rollback requires the same staged guest and a different boot")


def durable_intent(root, identity, handoff):
    value = {"schema": SCHEMA, "first_boot": identity, "handoff": handoff}
    encoded = json_bytes(value)
    require(len(encoded) <= MAX_MANIFEST, "rollback intent exceeds its size bound")
    for path in ("original.db", "converted.db", "seal"):
        fsync_path(root / path)
    temporary = root / ".rollback-pending"
    write_new(temporary, encoded, 0o400)
    # Linking publishes the completed record without replacing an existing intent.
    os.link(temporary, root / INTENT)
    temporary.unlink()
    fsync_path(root)
    return checksum(encoded)


def read_intent(root, expected, identity):
    encoded = read_regular(root / INTENT, MAX_MANIFEST)
    require(HEX_DIGEST.fullmatch(expected) and checksum(encoded) == expected, "rollback intent digest differs")
    intent = load_json(encoded)
    require(set(intent) == {"schema", "first_boot", "handoff"} and intent["schema"] == SCHEMA,
            "rollback intent schema differs")
    require_changed_boot(intent["first_boot"], identity)
    return intent["handoff"]


def in_guest(root, nonce, identity):
    validate_identity(identity)
    require(sys.platform == "linux" and os.geteuid() == 0 and HEX_ID.fullmatch(nonce) and
            os.uname().nodename == "ovs-webui-package-ci-" + nonce[:8] and
            os.uname().machine == NATIVE_MACHINE[identity["architecture"]], "guest root or platform differs")
    distro = qemu.read_guest_os_release()
    require((distro.get("ID"), distro.get("VERSION_ID")) == ("ubuntu", "24.04") and
            Path("/proc/1/comm").read_text().strip() == "systemd" and
            not os.path.samefile("/proc/self/ns/net", "/proc/1/ns/net"), "guest namespace or distribution differs")
    for flag, expected in (("--vm", True), ("--container", False)):
        observed = subprocess.run(["/usr/bin/systemd-detect-virt", flag], capture_output=True, timeout=5, check=False)
        require((observed.returncode == 0 and observed.stdout.strip() in (b"qemu", b"kvm")) if expected else
                observed.returncode == 1, "guest virtualization proof differs")
    marker = MARKER.lstat()
    require(stat.S_ISREG(marker.st_mode) and marker.st_uid == 0 and not marker.st_mode & 0o077 and
            load_json(read_regular(MARKER, 512)) == {"nonce": nonce, "machine_id": identity["machine_id"],
                                                   "purpose": "ovs-webui-package-lifecycle"} and
            MACHINE.read_text().strip() == identity["machine_id"] and BOOT.read_text().strip() == identity["boot_id"],
            "guest seed or boot identity differs")
    for path in (ROOT, root, ROOT / "artifacts", ROOT / "artifacts/libraries"):
        media.private_directory(path)


def stage_runtime(staged, arch, manifest_sha256):
    slots = stage_inputs(ROOT / "artifacts/signed", manifest_sha256, staged, arch, daemons=True)
    stage_tool_libraries(staged, arch, daemons=True, source=ROOT / "artifacts/libraries")
    for slot, version in DAEMON_VERSIONS.items():
        for name in DAEMON_NAMES:
            lines = native_command(staged, staged, slots[slot]["runtime"], name, "--version").splitlines()
            require(lines and lines[0] == f"{name} (Open vSwitch) {version}", "staged daemon version differs")
    return slots


def stage(name):
    print("package fixture stage: " + name, file=sys.stderr, flush=True)


def run_guest(mode, nonce, identity, intent_sha256):
    root = ROOT / "ovsr"
    os.umask(0o077)
    if mode == "prepare":
        # Verify the seeded guest before creating any rehearsal state.
        in_guest(ROOT, nonce, identity)
        root.mkdir(mode=0o700)
    else:
        in_guest(root, nonce, identity)
    stage("noble-ovs-guest-verified")
    if mode == "prepare":
        slots = stage_runtime(root, identity["architecture"], identity["input_manifest_sha256"])
        stage("noble-ovs-inputs-verified")
        handoff = prepare_handoff(root, slots, nonce)
        digest = durable_intent(root, identity, handoff)
        stage("noble-ovs-intent-published")
        return {"intent_sha256": digest,
                "sealed_database_sha256": handoff["seal"]["database_sha256"],
                "candidate_database_sha256": handoff["candidate_database_sha256"],
                "phases": {key: public_phase(identity["boot_id"], value) for key, value in handoff["phases"].items()}}
    handoff = read_intent(root, intent_sha256, identity)
    stage("noble-ovs-intent-verified")
    resumed = root / "second"
    resumed.mkdir(mode=0o700)
    slots = stage_runtime(resumed, identity["architecture"], identity["input_manifest_sha256"])
    result = restore_handoff(root, resumed, slots["prior"], handoff)
    stage("noble-ovs-recovered-forwarding-verified")
    return {"intent_sha256": intent_sha256, "restored_database_sha256": handoff["seal"]["database_sha256"],
            "phase": public_phase(identity["boot_id"], result)}


def checked_phase(phase, boot, slot, executables):
    require(set(phase) == {"boot_id", "schema", "rows_sha256", "base_rows_sha256", "flow_table_id_sha256", "processes", "forwarding"} and
            phase["boot_id"] == boot and phase["schema"] == APPROVED_SCHEMAS[slot][0] and
            all(HEX_DIGEST.fullmatch(phase[field]) for field in ("rows_sha256", "base_rows_sha256", "flow_table_id_sha256")),
            "live phase boot, schema or rows evidence differs")
    process = phase["processes"]
    require(set(process) == set(DAEMON_NAMES), "live phase daemon set differs")
    for name, info in process.items():
        require(set(info) == {"pid", "start_ticks", "sha256"} and type(info["pid"]) is int and info["pid"] > 0 and
                type(info["start_ticks"]) is int and info["start_ticks"] > 0 and info["sha256"] == executables[slot][name],
                "live phase daemon executable or process identity differs")
    forwarding = phase["forwarding"]
    require(set(forwarding) == {"before", "after"} and all(type(value) is int for value in forwarding.values()) and
            0 <= forwarding["before"] < forwarding["after"], "live phase forwarding proof differs")
    return {(boot, info["pid"], info["start_ticks"]) for info in process.values()}


def verify_first(before, first, executables):
    validate_identity(before)
    require(set(first) == {"intent_sha256", "sealed_database_sha256", "candidate_database_sha256", "phases"} and
            set(first["phases"]) == {"prior", "candidate"} and
            all(HEX_DIGEST.fullmatch(first[key]) for key in ("intent_sha256", "sealed_database_sha256", "candidate_database_sha256")) and
            first["sealed_database_sha256"] != first["candidate_database_sha256"], "initial rollback byte evidence differs")
    prior, candidate = first["phases"]["prior"], first["phases"]["candidate"]
    instances = checked_phase(prior, before["boot_id"], "prior", executables) | checked_phase(
        candidate, before["boot_id"], "candidate", executables)
    require(len(instances) == 4 and prior["rows_sha256"] != candidate["rows_sha256"] and
            all(prior[key] == candidate[key] for key in ("base_rows_sha256", "flow_table_id_sha256")),
            "first boot rows or independent daemon identities differ")
    return instances


def verify_evidence(before, after, first, second, executables):
    require_changed_boot(before, after)
    instances = verify_first(before, first, executables)
    require(set(second) == {"intent_sha256", "restored_database_sha256", "phase"} and
            second["intent_sha256"] == first["intent_sha256"] and
            second["restored_database_sha256"] == first["sealed_database_sha256"], "restored rollback byte evidence differs")
    prior, candidate, restored = first["phases"]["prior"], first["phases"]["candidate"], second["phase"]
    instances |= checked_phase(restored, after["boot_id"], "prior", executables)
    require(len(instances) == 6 and all(prior[key] == restored[key] for key in (
        "rows_sha256", "base_rows_sha256", "flow_table_id_sha256")),
            "live phase rows or independent daemon identities differ")
    return {"scope": SCOPE, "guest_reboot_observed": True, "architecture": before["architecture"], "snapshot": REVIEWED_SNAPSHOT,
            "machine_identity_sha256": checksum(before["machine_id"].encode("ascii")),
            "overlay_sha256": before["overlay_sha256"], "input_manifest_sha256": before["input_manifest_sha256"],
            "boot_ids": {"before": before["boot_id"], "after": after["boot_id"]},
            **{key: first[key] for key in first if key != "phases"},
            "restored_database_sha256": second["restored_database_sha256"],
            "phases": {"prior": prior, "candidate": candidate, "restored": restored}}


def build_inputs(work, args):
    manifest = args.inputs / "manifest.json"
    raw = read_regular(manifest, MAX_MANIFEST)
    require(checksum(raw) == args.manifest_sha256, "signed input manifest digest differs")
    signed = load_json(raw)
    require((signed["architecture"], signed["snapshot"]) == (args.arch, REVIEWED_SNAPSHOT), "signed input manifest scope differs")
    slots = signed["slots"]
    layout = {"manifest": ("artifacts/signed/manifest.json", MAX_MANIFEST)}
    inputs = {"manifest": (manifest, args.manifest_sha256)}
    for slot, packages in APPROVED_PACKAGES[args.arch].items():
        for name, digest in packages.items():
            filename = name + ".deb"
            key = slot + "-" + name
            layout[key] = (f"artifacts/signed/{slot}/{filename}", MAX_DEB)
            inputs[key] = (args.inputs / slot / filename, digest)
    for name, metadata in tool_libraries(args.arch, True).items():
        filename = name + ".deb"
        layout[name] = ("artifacts/libraries/" + filename, metadata["size"])
        inputs[name] = (args.libraries / filename, metadata["sha256"])
    for script in SCRIPTS:
        layout[script] = ("launcher/tests/packaging/" + script, 1 << 20)
        inputs[script] = (Path(__file__).with_name(script), None)
    executable_digests = {slot: {name: slots[slot]["packages"][package]["payload"]["bin/" + name]["sha256"]
                                 for name, package in DAEMON_PACKAGES.items()} for slot in APPROVED_PACKAGES[args.arch]}
    require(all(HEX_DIGEST.fullmatch(digest) for slot in executable_digests.values() for digest in slot.values()),
            "signed daemon payload digest differs")
    if getattr(args, "candidate_apt_preflight", False):
        from noble_apt_candidate import add_inputs

        add_inputs(work, args.arch, args.inputs, args.manifest_sha256, layout, inputs)
    return layout, media.build_validated(work, layout, inputs), executable_digests


def load_guest_inputs(work, endpoint, python, nonce, boot, layout, rows):
    # Send only the fixed read-only device loader and tiny metadata over SSH.
    # All package and fixture bytes travel on a read-only block device.
    loader = Path(media.__file__).read_text(encoding="ascii")
    bootstrap = f"scope = {{'__name__': 'fixture_media'}}\nexec({loader!r}, scope)\nglobals().update(scope)\n"
    bootstrap += r"""
nonce, machine, boot, specification = sys.argv[1:]
root = GUEST_ROOT
private_directory(root)
assert os.geteuid() == 0 and os.uname().nodename == 'ovs-webui-package-ci-' + nonce[:8]
assert read_small('/etc/machine-id', 40) == machine
assert read_small('/proc/sys/kernel/random/boot_id', 40) == boot
assert json.loads(read_small('/etc/ovs-webui-package-ci.json', 512)) == {
    'nonce': nonce, 'machine_id': machine, 'purpose': 'ovs-webui-package-lifecycle',
}
layout, rows = json.loads(specification)
validate_layout(layout, rows)
private_directory(root / 'artifacts')
(root / 'artifacts/signed').mkdir(mode=0o700)
(root / 'artifacts/signed/prior').mkdir(mode=0o700)
(root / 'artifacts/signed/candidate').mkdir(mode=0o700)
(root / 'artifacts/libraries').mkdir(mode=0o700)
source, capacity = open_device()
with source:
    extract_validated(source, capacity, root, layout, rows)
print(json.dumps({'verified': len(rows)}))
"""
    result = qemu.guest(work, endpoint, [python, "-I", "-B", "-c", bootstrap,
                        nonce, boot["machine_id"], boot["boot_id"], json.dumps([layout, rows], separators=(",", ":"))],
                        action="readonly-inputs", timeout=120)
    require(load_json(result.stdout) == {"verified": len(rows)}, "read-only guest input count differs")


def overlay_identity(path, observed, nonce):
    current = path.lstat()
    require(stat.S_ISREG(current.st_mode) and os.path.samestat(observed, current) and current.st_uid == os.geteuid() and
            current.st_nlink == 1 and not current.st_mode & 0o077, "disposable guest overlay identity differs")
    return checksum(json_bytes({"nonce": nonce, "device": current.st_dev, "inode": current.st_ino}))


def boot_identity(args, guest, overlay_sha256):
    return {"architecture": args.arch, "machine_id": guest["machine_id"], "boot_id": guest["boot_id"],
            "overlay_sha256": overlay_sha256, "input_manifest_sha256": args.manifest_sha256}


def guest_phase(work, endpoint, mode, nonce, identity, intent_sha256=None):
    script = ROOT / "launcher/tests/packaging/noble_ovs_boot_rehearsal.py"
    # -E and -s disable environment and user imports while retaining the
    # script's freshly provisioned, root-owned import directory.
    args = ["/usr/bin/unshare", "--net", "--", "/usr/bin/python3", "-E", "-s", "-B",
            str(script), "guest", mode, nonce, json.dumps(identity, separators=(",", ":"))]
    if intent_sha256 is not None:
        args.append(intent_sha256)
    action = "exercise" if mode == "prepare" else "verify-reboot"
    try:
        result = qemu.guest(work, endpoint, args, action=action, timeout=250)
    except RuntimeError as error:
        match = re.match(r"guest action (?:exercise|verify-reboot) failed \(last stage: ([a-z0-9-]+)", str(error))
        if match and match[1] in qemu.GUEST_EXERCISE_STAGES:
            stage(match[1])
        raise
    return load_json(result.stdout)


def guest_candidate_apt_plan(work, endpoint, nonce, identity):
    from noble_apt_candidate import SCOPE as PLAN_SCOPE, SNAPSHOT as PLAN_SNAPSHOT, STOCK_PINS

    script = ROOT / "launcher/tests/packaging/noble_ovs_boot_rehearsal.py"
    args = ["/usr/bin/unshare", "--net", "--mount", "--propagation", "private", "--",
            "/usr/bin/python3", "-E", "-s", "-B", str(script), "guest-candidate-apt", nonce,
            json.dumps(identity, separators=(",", ":"))]
    result = qemu.guest(work, endpoint, args, action="candidate-apt-setup-plan", timeout=100)
    require(0 < len(result.stdout) <= (64 << 10), "unexpected guest APT evidence size")
    plan = load_json(result.stdout)
    require(plan["scope"] == PLAN_SCOPE and plan["snapshot"] == PLAN_SNAPSHOT and
            plan["architecture"] == identity["architecture"] and plan["boot_id"] == identity["boot_id"] and
            plan["daemon_manifest_sha256"] == identity["input_manifest_sha256"] and
            plan["stock_receipt_sha256"] == STOCK_PINS[identity["architecture"]] and plan["simulated_only"] is True and
            HEX_DIGEST.fullmatch(plan["dpkg_status_sha256"]) and
            plan["dpkg_status_sha256"] == plan["dpkg_status_after_sha256"] and
            HEX_DIGEST.fullmatch(plan["native_plan_output_sha256"]) and
            plan["actions_sha256"] == checksum(json.dumps(plan["actions"], separators=(",", ":"), sort_keys=True).encode()) and
            len(plan["actions"]) == 14 and len(plan["inputs"]) == 7,
            "native candidate APT plan proof differs")
    return plan


def stage_arm_firmware(work):
    selected = noble.download_archive_packages(work, "arm64", "ubuntu",
                                               noble.ubuntu_sources("arm64", firmware_only=True),
                                               {noble.FIRMWARE_PACKAGE: noble.FIRMWARE_VERSION})
    _, evidence = noble.stage_firmware(work, selected[noble.FIRMWARE_PACKAGE])
    for role, filename in noble.FIRMWARE_FILES.items():
        qemu.copy_verified(work / filename, work / f"firmware-{role}.fd", evidence[role]["sha256"], qemu.MAX_FIRMWARE)


def qualification(args):
    serial = args.arch == "arm64"
    nonce = secrets.token_hex(16)
    with tempfile.TemporaryDirectory(prefix="noble-ovs-boot-") as directory:
        work = Path(directory).resolve()
        layout, rows, executables = build_inputs(work, args)
        input_media = work / media.MEDIA_FILE
        input_media.chmod(0o400)
        input_media_digest = noble.digest(input_media)
        image = noble.prepare_image(work, args.arch, "ubuntu")
        image.chmod(0o400)
        base_digest = noble.digest(image)
        qemu.copy_verified(image, work / "base.raw", base_digest, qemu.MAX_DISK, sparse=True)
        (work / "base.raw").chmod(0o400)
        stage("noble-ovs-base-image-verified")
        if serial:
            from qemu_serial_ssh import HOST_KEY_PORT

            port = HOST_KEY_PORT
            (work / "serial-ssh-proxy.py").write_bytes(Path(__file__).with_name("qemu_serial_ssh.py").read_bytes())
            stage_arm_firmware(work)
            stage("noble-ovs-arm-firmware-verified")
        else:
            with socket.socket() as listener:
                listener.bind(("127.0.0.1", 0))
                port = listener.getsockname()[1]
        qemu.command(["qemu-img", "create", "-f", "qcow2", "-F", "raw", "-b", "base.raw", "overlay.qcow2"], work)
        overlay = work / "overlay.qcow2"
        original = overlay.lstat()
        overlay_sha = overlay_identity(overlay, original, nonce)
        qemu.make_seed(work, nonce, port, package_network=True, loopback_banner=serial, serial_ssh=serial)
        stage("noble-ovs-overlay-and-seed-verified")
        vm_args = qemu.qemu_arguments(args.arch, port, serial, distribution="ubuntu", serial_ssh=serial) + media.qemu_args()
        probe = SimpleNamespace(arch=args.arch, distribution="ubuntu", release="24.04", guest_python="/usr/bin/python3",
                                boot_timeout=args.boot_timeout)
        with qemu.launched(vm_args, work) as vm:
            stage("noble-ovs-qemu-launched")
            port = qemu.SerialEndpoint(port, vm.pid) if serial else port
            with qemu.boot_endpoint(work, port) as endpoint:
                guest = qemu.wait_guest(vm, work, endpoint, probe, nonce)
                stage("noble-ovs-first-boot-authenticated")
                before = boot_identity(args, guest, overlay_sha)
                qemu.guest(work, endpoint, [probe.guest_python, "-I", "-B", "-c", qemu.GUEST_PREPARE,
                                           nonce, before["machine_id"], before["boot_id"]], action="prepare")
                load_guest_inputs(work, endpoint, probe.guest_python, nonce, guest, layout, rows)
                stage("noble-ovs-readonly-inputs-verified")
                apt_plan = None
                if args.candidate_apt_preflight:
                    apt_plan = guest_candidate_apt_plan(work, endpoint, nonce, before)
                    stage("noble-stock-candidate-apt-plan-verified")
                first = guest_phase(work, endpoint, "prepare", nonce, before)
                verify_first(before, first, executables)
                stage("noble-ovs-first-handoff-verified")
                intent = first["intent_sha256"]
                reboot = qemu.guest(work, endpoint, ["systemctl", "--no-block", "reboot"], action="reboot",
                                    timeout=30, check=False)
                require(reboot.returncode in (0, 255), "isolated guest did not accept reboot")
            with qemu.boot_endpoint(work, port, control_path=qemu.SERIAL_AFTER_BOOT) as endpoint:
                guest_after = qemu.wait_guest(vm, work, endpoint, probe, nonce, guest, require_package_fixture=False)
                after = boot_identity(args, guest_after, overlay_identity(overlay, original, nonce))
                require_changed_boot(before, after)
                stage("noble-ovs-second-boot-authenticated")
                recovered = guest_phase(work, endpoint, "restore", nonce, after, intent)
                qemu.require_qemu_running(vm, work, "final OVS recovery witness")
                require(overlay_identity(overlay, original, nonce) == overlay_sha, "disposable guest overlay changed")
        require(noble.digest(input_media) == input_media_digest, "boot rehearsal input medium changed")
        return {**verify_evidence(before, after, first, recovered, executables),
                "daemon_versions": {**DAEMON_VERSIONS, "restored": DAEMON_VERSIONS["prior"]},
                "cloud_image": {"build": noble.IMAGE_DATE[args.arch], "sha256": noble.IMAGE_SHA256[args.arch],
                                "signer": noble.CLOUD_KEY, "base_raw_sha256": base_digest},
                "input_media_sha256": input_media_digest, "offline_input_count": len(rows),
                **({"candidate_apt_setup": {**apt_plan, "overlay_sha256": overlay_sha,
                                            "input_media_sha256": input_media_digest}} if apt_plan else {})}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    modes = parser.add_subparsers(dest="mode", required=True)
    host = modes.add_parser("run")
    host.add_argument("--arch", choices=NATIVE_MACHINE, required=True)
    host.add_argument("--inputs", type=Path, required=True)
    host.add_argument("--libraries", type=Path, required=True)
    host.add_argument("--manifest-sha256", required=True)
    host.add_argument("--boot-timeout", type=int, default=450)
    host.add_argument("--candidate-apt-preflight", action="store_true",
                      help="simulate initial OVS setup before staging the private runtime")
    apt_guest = modes.add_parser("guest-candidate-apt")
    apt_guest.add_argument("nonce")
    apt_guest.add_argument("identity")
    fixture = modes.add_parser("guest")
    fixture.add_argument("operation", choices=("prepare", "restore"))
    fixture.add_argument("nonce")
    fixture.add_argument("identity")
    fixture.add_argument("intent_sha256", nargs="?")
    args = parser.parse_args()
    if args.mode == "guest":
        require((args.intent_sha256 is None) == (args.operation == "prepare") and len(args.identity) < 512,
                "guest phase arguments differ")
        report = run_guest(args.operation, args.nonce, load_json(args.identity), args.intent_sha256)
    elif args.mode == "guest-candidate-apt":
        from noble_apt_candidate import publish_and_probe

        require(len(args.identity) < 512, "guest APT plan identity size differs")
        identity = load_json(args.identity)
        staged = ROOT / "artifacts/signed/candidate"
        in_guest(staged, args.nonce, identity)
        report = publish_and_probe(staged, identity["architecture"], identity["boot_id"],
                                   identity["input_manifest_sha256"])
    else:
        require_native_host(args.arch)
        require(60 <= args.boot_timeout <= 900 and HEX_DIGEST.fullmatch(args.manifest_sha256),
                "invalid boot budget or signed manifest digest")
        for binary in (qemu.ARCH[args.arch][0], "qemu-img", "cloud-localds", "genisoimage", "ssh-keygen", "ssh"):
            require(shutil.which(binary), "required host tool unavailable: " + binary)
        os.umask(0o077)
        signal.signal(signal.SIGTERM, lambda *_: sys.exit("Noble OVS boot rehearsal interrupted"))
        report = qualification(args)
    sys.stdout.buffer.write(json_bytes(report))


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, TypeError, KeyError, subprocess.SubprocessError) as error:
        raise SystemExit(f"Noble OVS boot rehearsal unavailable ({type(error).__name__})") from None
