#!/usr/bin/env python3
"""Test the lifetime of a sampled Linux vport master link in private fixtures."""

import argparse
from contextlib import ExitStack, contextmanager
import errno
import json
import os
from pathlib import Path
import platform
import stat
import subprocess
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parent))
import afpacket_link_lifetime_probe as link
import ovs_vport_lifetime_probe as kernel


def mount_namespace(pid):
    namespace = os.stat(f"/proc/{pid}/ns/mnt")
    return namespace.st_dev, namespace.st_ino


@contextmanager
def private_sysfs():
    original, init = mount_namespace("self"), mount_namespace(1)
    os.unshare(os.CLONE_NEWNS)
    current = mount_namespace("self")
    link.require(current != original and current != init, "MOUNT_NAMESPACE_NOT_ISOLATED")
    link.run("mount", "-n", "--make-rprivate", "/")
    with tempfile.TemporaryDirectory(prefix="ovs-vport-sysfs-") as directory:
        link.run("mount", "-n", "-t", "sysfs", "-o", "ro,nosuid,nodev,noexec", "sysfs", directory)
        try:
            yield Path(directory) / "class" / "net"
        finally:
            link.run("umount", "-n", "--", directory)


def identity(node):
    link.require(stat.S_ISLNK(node.st_mode) and node.st_ino > 0, "MASTER_LINK_NOT_A_SYMLINK")
    return node.st_dev, node.st_ino


@contextmanager
def master_link(path):
    fd = os.open(path, os.O_PATH | os.O_NOFOLLOW | os.O_CLOEXEC)
    try:
        yield fd, identity(os.fstat(fd))
    finally:
        os.close(fd)


def require_absent(path):
    try:
        with master_link(path):
            raise link.ProbeError("MASTER_LINK_UNEXPECTEDLY_PRESENT")
    except FileNotFoundError:
        return


def verify_master(path, datapath_path, datapath):
    link.require(path.resolve(strict=True) == datapath_path.resolve(strict=True),
                 "MASTER_IS_NOT_THE_PRIVATE_DATAPATH")
    link.require((path / "ifindex").read_bytes() == f"{datapath}\n".encode(),
                 "MASTER_DATAPATH_INDEX_MISMATCH")


def verify_replacement(old_fd, old_node, new_node):
    link.require(identity(os.fstat(old_fd)) == old_node, "ORIGINAL_MASTER_DESCRIPTOR_CHANGED")
    link.require(new_node[0] == old_node[0] and new_node[1] != old_node[1],
                 "MASTER_LINK_IDENTITY_DID_NOT_CHANGE")


def run_probe(report):
    report["phase"] = "private-namespaces"
    link.isolated_namespace()
    link.require(Path("/sys/module/openvswitch").is_dir(), "PRELOADED_KERNEL_OVS_REQUIRED")
    report["phase"] = "private-sysfs-mount"
    with private_sysfs() as sysfs, ExitStack() as stack:
        link.require(set(p.name for p in sysfs.iterdir()) == {"lo"}, "SYSFS_NETWORK_VIEW_NOT_PRIVATE")
        report["phase"] = "private-datapath"
        owner = kernel.Requests(kernel.open_socket(stack))
        other = kernel.Requests(kernel.open_socket(stack))
        dp_family, _ = kernel.family(owner, b"ovs_datapath")
        vport_family, group = kernel.family(owner, b"ovs_vport", multicast=True)
        datapath = kernel.create_fixture_datapath(owner, dp_family)
        monitor = kernel.open_socket(stack)
        monitor.setsockopt(kernel.SOL_NETLINK, kernel.ADD_MEMBERSHIP, kernel.WORD.pack(group))
        scope = kernel.VportScope(monitor, vport_family, datapath)
        device = link.add_veth()
        master = sysfs / link.SUBJECT / "master"
        datapath_path = sysfs / kernel.DP_NAME.decode()
        link.require((sysfs / link.SUBJECT / "ifindex").read_bytes() == f"{device}\n".encode(),
                     "SYSFS_DEVICE_INDEX_MISMATCH")
        require_absent(master)
        handles = link.PacketBinding()
        held = stack.enter_context(handles.attach(device))
        expected = kernel.Vport(datapath, kernel.PORT_NUMBER, link.SUBJECT.encode() + b"\0", device)

        report["phase"] = "hold-original-master-link"
        first = scope.create(owner, handles, held, expected)
        with master_link(master) as (prior_fd, prior):
            verify_master(master, datapath_path, datapath)
            with master_link(master) as (_, same):
                link.require(same == prior, "STABLE_MASTER_LINK_IDENTITY_CHANGED")
            scope.assert_current(first, handles, held, scope.request(owner, kernel.OVS_GET))
            report["cases"].append("exact_private_vport_has_stable_held_master_symlink")

            report["phase"] = "same-device-vport-delete"
            link.require(scope.request(other, kernel.OVS_DEL) == expected, "VPORT_DELETE_MISMATCH")
            scope.next_event(kernel.OVS_DEL, expected, (other.portid, other.seq))
            require_absent(master)
            link.require(handles.index(held) == device and identity(os.fstat(prior_fd)) == prior,
                         "DELETE_RETIRED_DEVICE_OR_HELD_SYMLINK")
            report["cases"].append("vport_deletion_unlinked_master_while_both_descriptors_survived")

            report["phase"] = "same-device-vport-recreation"
            new = scope.create(other, handles, held, expected)
            scope.assert_current(new, handles, held, scope.request(owner, kernel.OVS_GET))
            with master_link(master) as (_, replacement):
                verify_master(master, datapath_path, datapath)
                verify_replacement(prior_fd, prior, replacement)
            kernel.require_rejected(lambda: scope.assert_current(first, handles, held, expected),
                                    "STALE_OVS_VPORT_LIFETIME")
            report["cases"].append("same_kernel_tuple_recreation_required_a_distinct_master_symlink")
    report["phase"] = "completed"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--disposable-vm", action="store_true", required=True)
    parser.add_argument("--report", type=Path, required=True)
    args = parser.parse_args()
    if (sys.platform != "linux" or platform.machine() not in {"x86_64", "aarch64"}
            or not all(hasattr(os, key) for key in ("unshare", "CLONE_NEWNET", "CLONE_NEWNS", "O_PATH"))
            or os.geteuid() != 0):
        parser.exit(1, "Requires native Linux amd64/arm64, Python 3.12+ and root in a disposable VM.\n")
    if args.report.exists():
        parser.exit(1, "A fresh report path is required.\n")
    report = {"architecture": platform.machine(), "kernel_release": platform.release(),
              "result": "failed", "cases": [], "manager_write_admission": False}
    try:
        run_probe(report)
        report["result"] = "sampled_master_link_distinguished_vport_recreation"
    except link.ProbeError as error:
        report["failure"] = str(error)
    except OSError as error:
        report["failure"] = errno.errorcode.get(error.errno, "OS_ERROR")
    except (subprocess.SubprocessError, ValueError) as error:
        report["failure"] = type(error).__name__
    with args.report.open("x", encoding="utf-8") as output:
        json.dump(report, output, indent=2)
        output.write("\n")
    print(json.dumps(report))
    return 1 if report["result"] == "failed" else 0


if __name__ == "__main__":
    sys.exit(main())
