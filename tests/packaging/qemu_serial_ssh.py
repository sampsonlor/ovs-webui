"""Private raw OpenSSH transport for the isolated Noble arm64 package VM."""

import os
from pathlib import Path
import socket
import stat
import struct
import sys
import time

SOCKET_NAME = "guest-serial-ssh.sock"
PORT_NAME = "org.ovs-webui.package.ssh"
HOST_KEY_PORT = 22222
READY = b"OVS-WEBUI-SERIAL-SSH-1\n"
PREAUTH_SECONDS = 6.0


def read_ready(peer, deadline):
    """Read only the exact per-connection marker and leave SSH bytes untouched."""
    received = bytearray()
    while len(received) < len(READY):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError
        peer.settimeout(remaining)
        chunk = peer.recv(len(READY) - len(received))
        if not chunk:
            raise ConnectionError("serial transport closed before setup")
        received.extend(chunk)
    if bytes(received) != READY:
        raise ConnectionError("serial transport setup marker differs")


def connected_port(expected_pid):
    work = Path.cwd()
    socket_path = work / SOCKET_NAME
    private = work.stat()
    entry = socket_path.lstat()
    if (expected_pid <= 1 or private.st_uid != os.geteuid() or private.st_mode & 0o077 or
            not stat.S_ISSOCK(entry.st_mode) or entry.st_uid != private.st_uid or entry.st_mode & 0o077):
        raise PermissionError("serial transport path or owner differs")
    deadline = time.monotonic() + PREAUTH_SECONDS
    for _ in range(2):
        peer = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        try:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise TimeoutError
            peer.settimeout(min(2.8, remaining))
            # Use the canonical private cwd and a short relative socket name.
            peer.connect(SOCKET_NAME)
            credentials = "3i"
            pid, uid, _ = struct.unpack(credentials, peer.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED,
                                                                    struct.calcsize(credentials)))
            if (pid, uid) != (expected_pid, private.st_uid):
                raise PermissionError("serial transport is not the launched QEMU")
            read_ready(peer, min(deadline, time.monotonic() + 2.8))
            peer.settimeout(None)
            return peer
        except PermissionError:
            peer.close()
            raise
        except OSError:
            peer.close()
            time.sleep(max(0, min(0.35, deadline - time.monotonic())))
    raise ConnectionError("private serial transport unavailable")


def pass_fd(expected_pid, stdout):
    with connected_port(expected_pid) as peer:
        if socket.send_fds(stdout, [b"\0"], [peer.fileno()]) != 1:
            raise OSError("failed to pass private serial socket")


GUEST_RELAY = f"""
import re, select

SERIAL_PORT_NAME = {PORT_NAME!r}
SERIAL_READY = {READY!r}
SERIAL_NETCAT = "/usr/bin/nc.openbsd"


def serial_guest_fd():
    path = os.path.realpath("/dev/virtio-ports/" + SERIAL_PORT_NAME)
    if not re.fullmatch(r"/dev/vport[0-9]{{1,3}}p[0-9]{{1,3}}", path):
        raise FileNotFoundError
    with open("/sys/class/virtio-ports/" + os.path.basename(path) + "/name", encoding="ascii") as source:
        if source.read(128).strip() != SERIAL_PORT_NAME:
            raise PermissionError
    fd = os.open(path, os.O_RDWR | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_NOCTTY | os.O_CLOEXEC)
    info = os.fstat(fd)
    if not stat.S_ISCHR(info.st_mode) or info.st_uid != 0 or info.st_mode & 0o022:
        os.close(fd)
        raise PermissionError
    return fd


def serve_serial_guest(nonce):
    if (os.geteuid() != 0 or os.uname().machine != "aarch64" or not re.fullmatch(r"[a-f0-9]{{32}}", nonce) or
            os.uname().nodename != "ovs-webui-package-ci-" + nonce[:8]):
        emit_console(b"package fixture console: serial-relay-guard-failed")
        return
    try:
        binary = os.stat(SERIAL_NETCAT, follow_symlinks=False)
        if not stat.S_ISREG(binary.st_mode) or binary.st_uid != 0 or binary.st_mode & 0o022:
            raise PermissionError
        fd = serial_guest_fd()
    except (OSError, ValueError):
        emit_console(b"package fixture console: serial-relay-unavailable")
        return
    emit_console(b"package fixture console: serial-relay-ready")
    deadline = time.monotonic() + 1900
    try:
        while time.monotonic() < deadline:
            poll = select.poll()
            poll.register(fd, select.POLLOUT)
            for _, events in poll.poll(250):
                if events & select.POLLOUT and not events & (select.POLLHUP | select.POLLERR | select.POLLNVAL):
                    # Do not admit another SSH stream through this process
                    # until the host has observed and closed its session.
                    if os.write(fd, SERIAL_READY) != len(SERIAL_READY):
                        return
                    try:
                        completed = subprocess.run([SERIAL_NETCAT, "-n", "-q", "0", "-w", "920", "127.0.0.1", "22"],
                                       stdin=fd, stdout=fd, stderr=subprocess.DEVNULL, timeout=925,
                                       env={{"PATH": "/usr/bin:/bin", "LC_ALL": "C"}})
                        if completed.returncode:
                            emit_console(b"package fixture console: serial-relay-session-failed")
                    except (OSError, subprocess.SubprocessError):
                        emit_console(b"package fixture console: serial-relay-session-failed")
                    while time.monotonic() < deadline:
                        if any(event & select.POLLHUP for _, event in poll.poll(100)):
                            break
                        time.sleep(0.1)
                    # Closing the guest port discards any previous-session
                    # input retained in the virtio character driver.
                    os.close(fd)
                    fd = None
                    fd = serial_guest_fd()
                    break
            time.sleep(0.05)
    except (OSError, ValueError):
        emit_console(b"package fixture console: serial-relay-session-failed")
    finally:
        if fd is not None:
            os.close(fd)
"""


def main():
    if sys.platform != "linux" or len(sys.argv) != 2 or not sys.argv[1].isascii() or not sys.argv[1].isdecimal():
        raise SystemExit("private QEMU serial transport is unavailable")
    try:
        with socket.socket(fileno=os.dup(sys.stdout.fileno())) as stdout:
            pass_fd(int(sys.argv[1]), stdout)
    except (OSError, ValueError):
        raise SystemExit("private QEMU serial transport is unavailable") from None


if __name__ == "__main__":
    main()
