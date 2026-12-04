#!/usr/bin/env python3
"""Check a protocol-zero Linux AF_PACKET device binding in private namespaces."""

import argparse
from contextlib import contextmanager
import ctypes
import errno
import json
import os
from pathlib import Path
import platform
import select
import socket
import subprocess
import sys


SUBJECT = "owl-a"
PEER = "owl-b"
ADDRESS = "192.0.2.1/32"
DETACHED = -1


class ProbeError(RuntimeError):
    """Only fixed evidence codes are reported from this exception."""


def require(condition, code):
    if not condition:
        raise ProbeError(code)


class SockaddrLL(ctypes.Structure):
    _fields_ = [
        ("family", ctypes.c_ushort), ("protocol", ctypes.c_ushort),
        ("ifindex", ctypes.c_int), ("hatype", ctypes.c_ushort),
        ("pkttype", ctypes.c_ubyte), ("halen", ctypes.c_ubyte),
        ("address", ctypes.c_ubyte * 8),
    ]


def binding_index(buffer, length, family):
    require(SockaddrLL.address.offset <= length <= len(buffer), "PACKET_SOCKADDR_LENGTH")
    address = SockaddrLL.from_buffer(buffer)
    require(address.family == family and address.protocol == 0, "PACKET_NOT_PROTOCOL_ZERO")
    require((address.ifindex == DETACHED and address.halen == 0)
            or (address.ifindex > 0 and address.halen > 0 and SockaddrLL.address.offset + address.halen <= length),
            "PACKET_BINDING_NOT_A_LIVE_OR_DETACHED_DEVICE")
    return address.ifindex


class PacketBinding:
    def __init__(self):
        self.libc = ctypes.CDLL(None, use_errno=True)
        self.libc.bind.argtypes = [ctypes.c_int, ctypes.c_void_p, ctypes.c_uint]
        self.libc.bind.restype = ctypes.c_int
        self.libc.getsockname.argtypes = [ctypes.c_int, ctypes.c_void_p, ctypes.POINTER(ctypes.c_uint)]
        self.libc.getsockname.restype = ctypes.c_int

    @contextmanager
    def attach(self, ifindex):
        # A fresh socket with protocol zero does not register a receive hook.
        # Use the numeric sockaddr_ll API to see -1 directly, including ABA.
        with socket.socket(socket.AF_PACKET, socket.SOCK_DGRAM | socket.SOCK_CLOEXEC, 0) as endpoint:
            address = SockaddrLL(family=socket.AF_PACKET, protocol=0, ifindex=ifindex)
            if self.libc.bind(endpoint.fileno(), ctypes.byref(address), ctypes.sizeof(address)) != 0:
                raise OSError(ctypes.get_errno(), "packet bind")
            yield endpoint

    def index(self, endpoint):
        result = (ctypes.c_ubyte * 128)()
        length = ctypes.c_uint(len(result))
        if self.libc.getsockname(endpoint.fileno(), ctypes.byref(result), ctypes.byref(length)) != 0:
            raise OSError(ctypes.get_errno(), "packet getsockname")
        return binding_index(result, length.value, socket.AF_PACKET)


def run(*command, pass_fds=()):
    return subprocess.run(command, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, pass_fds=pass_fds, check=True, timeout=5).stdout


def ip(*command):
    return run("ip", *command)


def namespace(pid):
    status = os.stat(f"/proc/{pid}/ns/net")
    return status.st_dev, status.st_ino


def isolated_namespace():
    original, init = namespace("self"), namespace(1)
    os.unshare(os.CLONE_NEWNET)
    current = namespace("self")
    require(current != original and current != init, "SOURCE_NAMESPACE_NOT_ISOLATED")


@contextmanager
def destination_namespace():
    # No named netns mounts are created. The held helper owns the destination
    # until the parent exits the context, including on timeout and failure.
    helper = subprocess.Popen(
        ["unshare", "--net", "--", sys.executable, "-I", "-B", "-c",
         "import sys; print('ready', flush=True); sys.stdin.buffer.read(1)"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
    )
    descriptor = None
    try:
        available, _, _ = select.select([helper.stdout], [], [], 5)
        require(available and helper.stdout.readline(6) == b"ready\n", "DESTINATION_NAMESPACE_NOT_READY")
        require(helper.poll() is None, "DESTINATION_NAMESPACE_NOT_READY")
        descriptor = os.open(f"/proc/{helper.pid}/ns/net", os.O_RDONLY | os.O_CLOEXEC)
        require(helper.poll() is None, "DESTINATION_NAMESPACE_NOT_READY")
        status = os.fstat(descriptor)
        require((status.st_dev, status.st_ino) not in {namespace("self"), namespace(1)},
                "DESTINATION_NAMESPACE_NOT_ISOLATED")
        yield descriptor
    finally:
        if descriptor is not None:
            os.close(descriptor)
        helper.stdin.close()
        try:
            helper.wait(timeout=5)
        except subprocess.TimeoutExpired:
            helper.kill()
            helper.wait(timeout=5)
        helper.stdout.close()
        helper.stderr.close()


def link_index(raw):
    links = json.loads(raw)
    require(isinstance(links, list) and len(links) == 1 and isinstance(links[0], dict), "EXPECTED_ONE_PRIVATE_LINK")
    link = links[0]
    require(link.get("ifname") == SUBJECT and link.get("linkinfo", {}).get("info_kind") == "veth"
            and "UP" not in link.get("flags", []), "EXPECTED_PRIVATE_VETH_DOWN")
    index = link.get("ifindex")
    require(type(index) is int and index > 0, "EXPECTED_POSITIVE_IFINDEX")
    return index


def add_veth(index=None):
    requested = ["index", str(index)] if index is not None else []
    ip("link", "add", "name", SUBJECT, *requested, "type", "veth", "peer", "name", PEER)
    return link_index(ip("-j", "-details", "link", "show", "dev", SUBJECT))


def address_present():
    links = json.loads(ip("-j", "-4", "address", "show", "dev", SUBJECT))
    return any(item.get("local") == "192.0.2.1" and item.get("prefixlen") == 32
               for link in links for item in link.get("addr_info", []))


def require_absent():
    try:
        socket.if_nametoindex(SUBJECT)
    except OSError as error:
        if error.errno in {errno.ENODEV, errno.ENXIO, errno.ENOENT, None}:
            return
        raise
    raise ProbeError("SUBJECT_STILL_PRESENT_IN_SOURCE")


def move_private_veth(destination):
    # iproute2 tries named namespace lookup before numeric PID lookup. Use
    # only the exact descriptor of the validated anonymous destination.
    path = f"/proc/self/fd/{destination}"
    run("ip", "link", "set", "dev", SUBJECT, "netns", path, pass_fds=(destination,))
    require_absent()
    link_index(run("nsenter", "--net=" + path, "--", "ip", "-j", "-details", "link", "show", "dev", SUBJECT,
                   pass_fds=(destination,)))


def run_probe(report):
    report["phase"] = "isolating"
    isolated_namespace()
    # Create the child before opening any AF_PACKET descriptor.
    with destination_namespace() as destination:
        handles = PacketBinding()
        report["phase"] = "first-binding"
        first_index = add_veth()
        with handles.attach(first_index) as first:
            require(handles.index(first) == first_index, "INITIAL_BINDING_MISMATCH")
            report["phase"] = "address-change"
            ip("address", "add", ADDRESS, "dev", SUBJECT, "scope", "link", "noprefixroute")
            require(address_present() and handles.index(first) == first_index, "ADDRESS_ADD_LOST_BINDING")
            ip("address", "del", ADDRESS, "dev", SUBJECT)
            require(not address_present() and handles.index(first) == first_index, "ADDRESS_DEL_LOST_BINDING")
            report["cases"].append("held_original_binding_across_private_address_add_and_delete")

            report["phase"] = "delete"
            ip("link", "delete", "dev", SUBJECT)
            require_absent()
            require(handles.index(first) == DETACHED, "OLD_BINDING_SURVIVED_DELETE")
            report["cases"].append("original_kernel_binding_detached_on_delete")

            report["phase"] = "exact_ifindex_reuse"
            reused_index = add_veth(first_index)
            require(reused_index == first_index, "IFINDEX_REUSE_NOT_ESTABLISHED")
            require(handles.index(first) == DETACHED, "OLD_BINDING_REATTACHED_ON_IFINDEX_REUSE")
            with handles.attach(reused_index) as second:
                require(handles.index(second) == reused_index, "FRESH_BINDING_MISMATCH")
                report["cases"].append("same_name_and_ifindex_reuse_did_not_revive_old_binding")

                report["phase"] = "namespace_move"
                move_private_veth(destination)
                require(handles.index(first) == DETACHED and handles.index(second) == DETACHED,
                        "OLD_BINDING_SURVIVED_NAMESPACE_MOVE")
                report["cases"].append("kernel_binding_detached_on_move_to_private_namespace")
    report["phase"] = "completed"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--disposable-vm", action="store_true", required=True)
    parser.add_argument("--report", type=Path, required=True)
    args = parser.parse_args()
    if (sys.platform != "linux" or platform.machine() not in {"x86_64", "aarch64"}
            or not hasattr(os, "unshare") or os.geteuid() != 0):
        parser.exit(1, "Requires native Linux amd64/arm64, Python 3.12+ and root in a disposable VM.\n")
    if args.report.exists():
        parser.exit(1, "A fresh report path is required.\n")
    report = {"architecture": platform.machine(), "kernel_release": platform.release(),
              "result": "failed", "cases": [], "manager_write_admission": False}
    try:
        run_probe(report)
        report["result"] = "lifetime_checks_passed_in_fixture"
    except ProbeError as error:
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
