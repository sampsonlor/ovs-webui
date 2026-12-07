#!/usr/bin/env python3
"""Check transaction ownership for a fresh vswitchd attach and a private restart."""

import argparse
from contextlib import ExitStack, contextmanager, redirect_stdout
import errno
import io
import json
import os
from pathlib import Path
import platform
import re
import socket
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
import afpacket_link_lifetime_probe as link
import ovs_vport_lifetime_probe as kernel
import qualify_stp_port_runtime as qual


CODES = {
    "CREATE_FAILED", "INITIAL_DEVICE_UNPROVEN", "CREATE_REPLY_UNPROVEN",
    "DEVICE_CHANGED_DURING_CREATE", "OWNED_NEW_HELD_LIVE", "ADOPTED_NO_OWNED_NEW",
}
INNER_SHA256 = "e57e60ff6b8c8a7c242f2132881d83b8facb7b722b221461ce0128a0c9bf6a17"


def read_vport(client, family):
    reply = client.transaction(family, 1, kernel.OVS_GET,
                               kernel.SIGNED.pack(0) + kernel.attr(3, link.SUBJECT.encode() + b"\0"))
    return kernel.decode_vport(reply, kernel.OVS_GET)


@contextmanager
def private_monitor(fixture):
    fixture.attest()
    with ExitStack() as stack:
        original = stack.enter_context(open("/proc/self/ns/net", "rb"))
        private = stack.enter_context(open(f"/proc/{fixture.vswitchd.pid}/ns/net", "rb"))
        status = os.fstat(private.fileno())
        qual.require((status.st_dev, status.st_ino) not in {link.namespace("self"), link.namespace(1)},
                     "DAEMON_NAMESPACE_NOT_PRIVATE")
        os.setns(private.fileno(), os.CLONE_NEWNET)
        try:
            client = kernel.Requests(kernel.open_socket(stack))
            family, group = kernel.family(client, b"ovs_vport", multicast=True)
            _, dp_group = kernel.family(client, b"ovs_datapath", multicast=True)
            monitor = kernel.open_socket(stack)
            for member in (group, dp_group):
                monitor.setsockopt(kernel.SOL_NETLINK, kernel.ADD_MEMBERSHIP, kernel.WORD.pack(member))
            handles = link.PacketBinding()
            held = stack.enter_context(handles.attach(socket.if_nametoindex(link.SUBJECT)))
        finally:
            os.setns(original.fileno(), os.CLONE_NEWNET)
        yield client, family, monitor, handles, held


def require_vport_absent(read):
    try:
        read()
    except OSError as error:
        qual.require(error.errno == errno.ENODEV, "PRIVATE_VPORT_ABSENCE_UNPROVEN")
    else:
        raise qual.QualificationError("FIXTURE_PORT_ALREADY_ATTACHED")


def attach_codes(path, offset):
    with path.open("rb") as log:
        log.seek(offset)
        payload = log.read(65537)
    qual.require(len(payload) <= 65536, "ATTACH_TRACE_BOUND")
    result = []
    for line in payload.split(b"\n")[:-1]:
        match = re.fullmatch(
            rb"[^|\r\n]*\|\d+\|(dpif_netlink|ofproto_dpif)(?:\([^|]*\))?\|INFO\|ovs-webui-owned-vport-diagnostic=([A-Z_]+)",
            line,
        )
        if match:
            module, code = (field.decode("ascii") for field in match.groups())
            qual.require(code in CODES, "UNEXPECTED_ATTACH_DIAGNOSTIC")
            qual.require((module == "ofproto_dpif") == (code == "ADOPTED_NO_OWNED_NEW"),
                         "ATTACH_DIAGNOSTIC_WRONG_PROVIDER")
            result.append(code)
    return result


def require_phase(codes, expected):
    qual.require(codes == [expected], "ATTACH_OWNERSHIP_NOT_PROVEN")


def watch_daemon_attachment(fixture, fixture_module, report, log):
    report["phase"] = "open-private-monitor"
    with private_monitor(fixture) as (client, family, monitor, handles, held):
        def read():
            return read_vport(client, family)

        report["phase"] = "daemon-owned-kernel-new"
        require_vport_absent(read)
        fixture.attest()
        offset = log.stat().st_size
        fixture.vsctl("add-port", qual.BRIDGE, link.SUBJECT, "--", "set", "Interface", link.SUBJECT, "type=system")
        initial = qual.settled_bridge(fixture)
        target = qual.tuple_for(fixture, fixture_module, link.SUBJECT)[0]
        kernel_record_before = read()
        qual.require(target["ifindex"] == kernel_record_before.ifindex, "FRESH_KERNEL_INTERFACE_MISMATCH")
        fixture.attest()
        report["fresh_codes"] = attach_codes(log, offset)
        require_phase(report["fresh_codes"], "OWNED_NEW_HELD_LIVE")
        # This isolated fixture is the sole mutator. Use a separate socket
        # retained from before the one controlled vport creation, with both
        # multicast groups subscribed. Any unexpected event withholds.
        scope = kernel.VportScope(monitor, family, kernel_record_before.datapath)
        proof = scope.confirm_new(handles, held, kernel_record_before, read)
        report["cases"].append("actual_attested_daemon_created_fresh_kernel_vport_with_held_device")

        report["phase"] = "serial-address-change"
        for action in ("add", "del"):
            fixture.network("address", action, link.ADDRESS, "dev", link.SUBJECT)
            addresses = json.loads(fixture.network("-j", "-4", "address", "show", "dev", link.SUBJECT))
            present = any(record.get("local") == "192.0.2.1" and record.get("prefixlen") == 32
                          for device in addresses for record in device.get("addr_info", []))
            qual.require(present == (action == "add"), "PRIVATE_ADDRESS_CHANGE_UNPROVEN")
            scope.assert_current(proof, handles, held, read())
            qual.require(qual.tuple_for(fixture, fixture_module, link.SUBJECT)[0] == target,
                         "SERIAL_ADDRESS_CHANGED_PORT_IDENTITY")
        fixture.attest()
        report["cases"].append("serial_address_change_preserved_the_attested_attachment")

        report["phase"] = "surviving_private_datapath"
        # Known fixture child only. Preserve the real kernel datapath across
        # restart, and prove that it still exists while no daemon is running.
        fixture.vswitchd.kill()
        fixture.vswitchd.wait(timeout=5)
        scope.assert_current(proof, handles, held, read())
        # The kernel tuple and descriptor can outlive the creating daemon.
        # Retire the old fixture capability as soon as its issuer exits.
        scope.active = None
        kernel.require_rejected(lambda: scope.assert_current(proof, handles, held, read()),
                                "STALE_OVS_VPORT_LIFETIME")
        (fixture.root / "vsd.ctl").unlink(missing_ok=True)
        offset = log.stat().st_size

        report["phase"] = "new_daemon_adoption"
        fixture.vswitchd = fixture.start("ovs-vswitchd", "--no-chdir",
                                         "--unixctl=" + str(fixture.root / "vsd.ctl"),
                                         "unix:" + str(fixture.root / "db.sock"))
        fixture.sync()
        updated = qual.settled_bridge(fixture)
        fixture.attest()
        qual.require(initial["daemon_instance_id"] != updated["daemon_instance_id"],
                     "RESTART_DID_NOT_CHANGE_DAEMON_IDENTITY")
        qual.require(read() == kernel_record_before
                     and qual.tuple_for(fixture, fixture_module, link.SUBJECT)[0] == target,
                     "KERNEL_OR_OVS_PORT_IDENTITY_CHANGED")
        report["restart_codes"] = attach_codes(log, offset)
        require_phase(report["restart_codes"], "ADOPTED_NO_OWNED_NEW")
        report["cases"].append("new_daemon_adopted_existing_vport_without_fresh_create_receipt")
        report["phase"] = "fixture-cleanup"


def run_probe(args, fixture_module, report):
    with fixture_module.Fixture(args.build, args.source, decoder=str(args.decoder)) as fixture:
        fixture.vsctl("set", "Bridge", qual.BRIDGE, "stp_enable=false", "rstp_enable=true")
        fixture.network("link", "add", "name", link.SUBJECT, "type", "veth", "peer", "name", link.PEER)
        fixture.network("link", "set", "dev", link.SUBJECT, "up")
        fixture.network("link", "set", "dev", link.PEER, "up")
        watch_daemon_attachment(fixture, fixture_module, report, fixture.root / "ovs-vswitchd.log")


def isolated_linux():
    return (__debug__ and sys.platform == "linux" and os.geteuid() == 0
            and platform.machine() in {"x86_64", "aarch64"} and hasattr(os, "setns")
            and os.stat("/proc/self/ns/net").st_ino != os.stat("/proc/1/ns/net").st_ino)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--disposable-vm", required=True, action="store_true")
    for name in ("repo", "source", "build", "manifest", "decoder", "report"):
        parser.add_argument("--" + name, type=Path, required=True)
    parser.add_argument("--manifest-sha256", required=True)
    parser.add_argument("--build-commit", required=True)
    args = parser.parse_args()
    if not isolated_linux() or args.report.exists():
        parser.exit(1, "Requires an outer network namespace in a disposable native Linux VM and a fresh report.\n")
    for name in ("repo", "source", "build", "manifest", "decoder", "report"):
        setattr(args, name, getattr(args, name).resolve())
    args.variant, args.version = "sanitized", "3.3.9"
    report = {"result": "failed", "phase": "build-provenance", "cases": [],
              "build_commit": args.build_commit, "architecture": platform.machine(), "manager_write_admission": False}
    try:
        patch = args.repo / "extensions/ovs-witness/3.3.9/rstp-port-witness-3.3.9.patch"
        qual.require(qual.sha256(patch) == INNER_SHA256, "WRONG_OWNED_VPORT_PATCH")
        header = (args.build / "config.h").read_text()
        qual.require(re.search(r"^#define ENABLE_OVS_WEBUI_OWNED_VPORT_DIAGNOSTICS 1$", header, flags=re.MULTILINE),
                     "OWNED_VPORT_DIAGNOSTICS_NOT_ENABLED")
        qual.approved_build(args)
        fixture = qual.load_fixture(args.repo, args.version)
        with redirect_stdout(io.StringIO()):
            run_probe(args, fixture, report)
        report.update(result="owned_new_and_adoption_differentiated_in_fixture", phase="completed")
    except Exception as error:
        report["failure"] = {"type": type(error).__name__}
        if isinstance(error, (qual.QualificationError, link.ProbeError)) and re.fullmatch(r"[A-Z_]{1,80}", str(error)):
            report["failure"]["assertion"] = str(error)
    with args.report.open("x", encoding="utf-8") as output:
        json.dump(report, output, indent=2)
        output.write("\n")
    print(json.dumps(report))
    return 1 if report["result"] == "failed" else 0


if __name__ == "__main__":
    sys.exit(main())
