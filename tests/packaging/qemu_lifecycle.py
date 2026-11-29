"""Run one package lifecycle cell in a locally qualified disposable QEMU guest."""

import argparse
from contextlib import contextmanager
from dataclasses import dataclass
import hashlib
import inspect
import json
import os
from pathlib import Path
import re
import secrets
import shlex
import shutil
import signal
import socket
import stat
import subprocess
import sys
import tempfile
import time

from guest_os_release import read_guest_os_release
from provision_dummy_ovs import CONFINEMENT_CATEGORIES
from ubuntu_ovs_debs import MAX_DEB, MAX_MANIFEST, RELEASES, reviewed_manifest


ARCH = {"amd64": ("qemu-system-x86_64", "q35"), "arm64": ("qemu-system-aarch64", "virt")}
DISTRO = {"ubuntu": ("24.04", "deb"), "debian": ("13", "deb"), "rocky": ("9", "rpm"), "almalinux": ("9", "rpm")}
REPO = Path(__file__).resolve().parents[2]
GUEST_ROOT = "/var/lib/ovs-webui-package-ci"
GUEST_HARNESS = GUEST_ROOT + "/launcher/tests/packaging/lifecycle_vm.py"
GUEST_OVS = GUEST_ROOT + "/launcher/tests/packaging/provision_dummy_ovs.py"
GUEST_OFFLINE_OVS = GUEST_ROOT + "/launcher/tests/packaging/ubuntu_ovs_debs.py"
HASH = re.compile(r"[a-f0-9]{64}")
BOOT = re.compile(r"[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}")
MAX_DISK = 32 << 30
MAX_PACKAGE = 256 << 20
MAX_FIRMWARE = 128 << 20
QEMU_LOG_TAIL = 16 << 10
GUEST_SSH_IP = "10.0.2.15"
NOBLE_ARM64_SSH_PORT = 22022
NOBLE_ARM64_KEX = "curve25519-sha256"
NOBLE_ARM64_CONNECTED_PROBE_SECONDS = 65
NOBLE_ARM64_VIRTIO_DISABLED_OFFLOADS = (
    ",csum=off,guest_csum=off,gso=off,guest_tso4=off,guest_tso6=off,guest_ecn=off,guest_ufo=off,"
    "host_tso4=off,host_tso6=off,host_ecn=off,host_ufo=off,guest_uso4=off,guest_uso6=off,host_uso=off"
)
GUEST_NETWORK_MAC = "52:54:00:12:34:56"
QEMU_ERROR_PREFIXES = (b"qemu-system-x86_64:", b"qemu-system-aarch64:", b"qemu:")
QEMU_STARTUP_ERRORS = (
    ("seccomp-initialization", (b"seccomp support is disabled", b"failed to initialize seccomp",
                                b"failed to set seccomp", b"failed to add seccomp", b"failed to load seccomp")),
    ("host-ssh-forwarding", (b"could not set up host forwarding rule", b"invalid host forwarding rule")),
    ("firmware-flash", (b"if=pflash", b"failed to find romfile", b"could not load pc bios")),
    ("host-resource", (b"cannot allocate memory", b"out of memory", b"no space left on device")),
    ("machine-or-cpu", (b"unsupported machine type", b"unable to find cpu model", b"invalid accelerator")),
    ("invalid-qemu-option", (b"invalid option", b"unrecognized option", b"unsupported option")),
    ("virtual-disk", (b"could not open", b"failed to get \"write\" lock", b"image is not in")),
)
LIFECYCLE_STAGES = ("prior-installed", "operator-bootstrap-verified", "pre-upgrade-pair-verified",
                    "candidate-upgrade-verified", "manager-schema-admission-verified",
                    "default-removal-preserved-state", "reinstall-verified")
POST_UPGRADE_RECOVERY = "worker-terminated-after-deb-commit"
GUEST_ACTIONS = frozenset({"prepare", "upload-input", "stage-offline-ovs", "stage-native-ovs-rpms", "start-ovs-fixture", "observe-ovs-fixture",
                           "exercise", "reboot", "verify-reboot"})
GUEST_FIXTURE_STAGES = (
    "ovs-fixture-guard-verified", "ovs-fixture-inputs-verified", "ovs-fixture-unit-prepared",
    "ovs-fixture-unit-starting", "ovs-fixture-service-guard-verified", "ovs-fixture-service-paths-verified",
    "ovs-fixture-database-prepared", "ovs-fixture-db-listening", "ovs-fixture-switch-launched",
    "ovs-fixture-mgmt-listening", "ovs-fixture-flow-installed", "ovs-fixture-config-verified",
    "ovs-fixture-processes-verified", "ovs-fixture-forwarding-verified", "ovs-fixture-ready-published",
    "ovs-fixture-unit-ready",
)
GUEST_EXERCISE_STAGES = (
    "exercise-started", "exercise-guard-verified", "clean-guest-verified", "prior-artifact-verified",
    "candidate-artifact-verified", "ovs-configuration-verified", "ovs-processes-verified",
    "exercise-root-opt-in-verified", "exercise-marker-verified", "exercise-vm-isolation-verified",
    "exercise-platform-verified", "exercise-state-directory-verified", "exercise-artifact-directory-verified",
    "exercise-runtime-directory-verified", "exercise-db-socket-verified", "exercise-control-socket-verified",
    "exercise-management-socket-verified", "exercise-database-file-verified",
    "prior-report-ready", "prior-install-started",
    "prior-package-change-completed", "prior-unit-reload-completed",
    "prior-installed-files-verified", "prior-installed-versions-verified",
    "prior-application-state-absent", "prior-services-disabled", "prior-forwarding-witness-clean",
    "prior-apt-removal-disabled", "prior-apt-lock-unavailable", "prior-apt-dependency-error",
    "prior-apt-local-access-error", "prior-apt-dpkg-error", "prior-apt-archives-unavailable",
    "prior-apt-timeout", "prior-apt-exec-error", "prior-apt-failed",
    "schema-services-stopping", "schema-services-stop-timeout", "schema-services-stopped",
    "schema-manager-source-verified", "schema-manager-sidecars-clear", "schema-manager-snapshot-verified",
    "schema-manager-read-verified", "schema-prior-probe-ready", "schema-prior-probe-version-verified",
    "schema-prior-probe-exec-denied", "schema-prior-probe-timeout", "schema-prior-probe-refusal-verified",
    "schema-prior-probe-bytes-unchanged", "schema-prior-pair-unchanged", "schema-forwarding-witness-clean",
    "alma-ovs-collect-started", "alma-ovs-live-witness-verified", "alma-ovs-vendor-masks-verified",
)
GUEST_STAGE_MARKERS = {f"package fixture stage: {stage}".encode("ascii"): stage
                       for stage in (*GUEST_FIXTURE_STAGES, *GUEST_EXERCISE_STAGES,
                                     *LIFECYCLE_STAGES, "ovs-baseline-verified",
                                     "reboot-identity-verified", "boot-forwarding-verified")}
GUEST_STAGE_MARKERS.update({f"alma native RPM stage: {stage}".encode("ascii"): stage
                            for stage in ("guest-guard", "staged-inputs", "vendor-units-masked",
                                          "transaction-review", "transaction-returned", "post-selinux", "post-vendor-units",
                                          "post-rpmdb",
                                          *(f"post-{daemon}-{detail}" for daemon in ("ovsdb-server", "ovs-vswitchd")
                                            for detail in ("file", "version", "timeout", "launch", "signalled", "library-missing",
                                                           "loader-abi", "nonzero-exit")))})
GUEST_OVS_FAILURE_MARKERS = {f"package fixture category: {category}".encode("ascii"): category for category in (
    "fixture-tool-loader-missing-library", "fixture-tool-loader-abi", "fixture-unit-exec",
    "fixture-unit-namespace", "fixture-unit-timeout", "fixture-unit-failed", "fixture-ovsdb-temporary-storage",
    *CONFINEMENT_CATEGORIES,
)}
READINESS_MARKERS = {f"package fixture readiness: {stage}".encode("ascii"): stage for stage in (
    "root-user", "seeded-hostname", "systemd-pid1", "vm-detection", "container-exclusion", "reboot-fixture",
    "guest-os-release", "private-ssh-listener", "machine-identity", "guest-identity-report", "guest-identity-flushed")}
SSH_READINESS_ERRORS = (
    ("ssh-host-key", (b"host key verification failed", b"remote host identification has changed", b"no matching host key type")),
    ("ssh-kex-no-agreement", (b"no matching key exchange method found",)),
    ("ssh-public-key-authentication", (b"permission denied (publickey",)),
    ("ssh-connection-refused", (b"connection refused",)),
    ("ssh-transport-closed", (b"connection reset", b"connection closed", b"kex_exchange_identification")),
    ("ssh-transport-timeout", (b"connection timed out", b"operation timed out")),
)
SSH_READINESS_PHASES = tuple((phase, re.compile(pattern)) for phase, pattern in (
    ("tcp-connected", rb"debug1: Connection established\."),
    ("remote-identification", rb"debug1: Remote protocol version 2\.0, remote software version [^\r\n]{1,256}"),
    ("kex-proposal", rb"debug1: SSH2_MSG_KEXINIT received"),
    ("host-key-matched", rb"debug1: Host '[^'\r\n]{1,256}' is known and matches the ED25519 host key\."),
    ("newkeys-received", rb"debug1: SSH2_MSG_NEWKEYS received"),
    ("public-key-authenticated", rb'Authenticated to [^\r\n]{1,256} using "publickey"\.'),
    ("remote-command-request", rb"debug1: Sending command: [^\r\n]{1,4096}"),
    ("remote-exit-status", rb"debug1: Exit status (?:-1|[0-9]{1,3})"),
))
SERIAL_READINESS_MARKERS = (
    ("kernel-panic", (b"kernel panic - not syncing",)),
    ("firmware-no-bootable-device", (b"no bootable device", b"no bootable medium", b"not a bootable disk")),
    ("grub-debian-handoff", (b"booting debian gnu/linux", b"booting 'debian gnu/linux'")),
    ("ssh-service", (b"started ssh.service", b"started openssh server daemon", b"started openssh server")),
    ("cloud-init-nocloud", (b"datasource datasourcenocloud", b"using datasource: datasourcenocloud")),
    ("cloud-init", (b"cloud-init v.",)),
    ("systemd", (b"systemd[1]:", b"welcome to debian", b"welcome to ubuntu")),
    ("linux-kernel", (b"linux version ",)),
)
SEED_CONSOLE_MARKER = b"package fixture console: seed-consumed"
BOOT_CONSOLE_PREFIX = b"package fixture console: "
BOOT_CONSOLE_MARKERS = {
    BOOT_CONSOLE_PREFIX + state.encode("ascii"): state
    for state in ("snapshot-scheduled", "snapshot-unavailable", "snapshot-observing",
                  "nic-present", "nic-absent", "nic-unknown",
                  "ipv4-present", "ipv4-absent", "ipv4-unknown", "port22-listening", "port22-closed",
                  "port22-unknown", "ed25519-key-present", "ed25519-key-absent", "ed25519-key-unknown",
                  "private-sshd-keys-unavailable", "private-sshd-config-invalid", "private-sshd-exec-failed",
                  "private-sshd-config-verified", "private-sshd-unit-start-failed", "private-sshd-unit-accepted",
                  "private-sshd-start-failed", "private-sshd-listening", "private-ssh-banner-present",
                  "private-ssh-banner-unavailable", "private-sshd-pam-profile-invalid", "private-sshd-pam-mount-failed",
                  "private-sshd-pam-isolated")
}
GUEST_CONSOLE_WRITER = r"""
import os, stat

def emit_console(marker):
    message = b"\n" + marker + b"\n"
    serial = {"x86_64": "/dev/ttyS0", "aarch64": "/dev/ttyAMA0"}.get(os.uname().machine)
    for device in (serial, "/dev/console"):
        if device is None:
            continue
        try:
            fd = os.open(device, os.O_WRONLY | os.O_NONBLOCK | os.O_NOCTTY | os.O_NOFOLLOW)
            try:
                if stat.S_ISCHR(os.fstat(fd).st_mode) and os.write(fd, message) == len(message):
                    break
            finally:
                os.close(fd)
        except OSError:
            pass
"""
GUEST_SNAPSHOT_PROBES = GUEST_CONSOLE_WRITER + r"""
import json, signal, subprocess, sys, time

def observe_network(mac, ipv4):
    try:
        result = subprocess.run(["/usr/sbin/ip", "-j", "address", "show"], capture_output=True, check=True, timeout=5)
        links = json.loads(result.stdout)
        matches = [link for link in links if link.get("address") == mac]
        found_ip = any(address.get("family") == "inet" and address.get("local") == ipv4
                       for link in matches for address in link.get("addr_info", ()))
        return ("nic-present" if matches else "nic-absent", "ipv4-present" if found_ip else "ipv4-absent")
    except (OSError, subprocess.SubprocessError, ValueError, AttributeError, TypeError):
        return "nic-unknown", "ipv4-unknown"

def observe_listener():
    state = "port22-closed"
    for table in ("/proc/net/tcp", "/proc/net/tcp6"):
        try:
            with open(table, "rb") as sockets:
                lines = sockets.read((64 << 10) + 1)
            if len(lines) > (64 << 10):
                state = "port22-unknown"
                continue
            for line in lines.splitlines()[1:]:
                fields = line.split()
                if len(fields) >= 4 and fields[1].endswith(b":0016") and fields[3] == b"0A":
                    return "port22-listening"
        except OSError:
            state = "port22-unknown"
    return state

def observe_key():
    try:
        present = stat.S_ISREG(os.stat("/etc/ssh/ssh_host_ed25519_key", follow_symlinks=False).st_mode)
        return "ed25519-key-present" if present else "ed25519-key-absent"
    except FileNotFoundError:
        return "ed25519-key-absent"
    except OSError:
        return "ed25519-key-unknown"

def collect_snapshot(mac, ipv4):
    time.sleep(55)
    signal.alarm(12)
    emit_console(b"package fixture console: snapshot-observing")
    for state in (*observe_network(mac, ipv4), observe_listener(), observe_key()):
        emit_console(b"package fixture console: " + state.encode("ascii"))
"""

GUEST_BOOT_SNAPSHOT = GUEST_SNAPSHOT_PROBES + """
if __name__ == "__main__":
    collect_snapshot(*sys.argv[1:])
"""
def seed_console_program(snapshot=GUEST_BOOT_SNAPSHOT, extra_args=()):
    return GUEST_CONSOLE_WRITER + f"""
import subprocess

def launch_snapshot():
    emit_console({SEED_CONSOLE_MARKER!r})
    args = ["/usr/bin/python3", "-I", "-B", "-c", {snapshot!r}, {GUEST_NETWORK_MAC!r}, {GUEST_SSH_IP!r}, *{extra_args!r}]
    # bootcmd may run before the system bus. Avoid waiting on systemd or
    # retaining any pipes that cloud-init waits to close before continuing.
    try:
        subprocess.Popen(args, start_new_session=True, close_fds=True,
                         stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    except OSError:
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"snapshot-unavailable")
    else:
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"snapshot-scheduled")

if __name__ == "__main__":
    launch_snapshot()
"""


GUEST_SEED_CONSOLE = seed_console_program()
NOBLE_ARM64_SSH_RUNTIME = "/run/ovs-webui-package-ssh"
NOBLE_ARM64_SSH_UNIT = "ovs-webui-package-ssh.service"
NOBLE_ARM64_SSH_CONFIG_PATH = NOBLE_ARM64_SSH_RUNTIME + "/sshd_config"
NOBLE_ARM64_HOST_KEY = "/etc/ssh/ssh_host_ed25519_key"
NOBLE_ARM64_AUTHORIZED_KEYS = "/root/.ssh/authorized_keys"
NOBLE_ARM64_PAM_FILES = ("sshd", "common-session")
GUEST_NOBLE_ARM64_PAM_EXEC = GUEST_CONSOLE_WRITER + f"""
import subprocess, sys

def run_bound_sshd():
    try:
        if os.geteuid() != 0 or os.path.samefile("/proc/self/ns/mnt", "/proc/1/ns/mnt"):
            raise RuntimeError("requires the private SSH mount namespace")
        for name in {NOBLE_ARM64_PAM_FILES!r}:
            staged = {NOBLE_ARM64_SSH_RUNTIME!r} + "/pam-" + name
            stock = "/etc/pam.d/" + name
            subprocess.run(["/usr/bin/mount", "--bind", "--", staged, stock], capture_output=True, check=True, timeout=5)
            subprocess.run(["/usr/bin/mount", "-o", "remount,bind,ro", "--", stock], capture_output=True, check=True, timeout=5)
            if not os.path.samefile(staged, stock) or not os.statvfs(stock).f_flag & os.ST_RDONLY:
                raise RuntimeError("private PAM profile was not mounted read-only")
    except (OSError, RuntimeError, subprocess.SubprocessError):
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-pam-mount-failed")
        return 1
    emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-pam-isolated")
    executable = "/usr/sbin/sshd"
    try:
        os.execv(executable, [executable, "-D", "-e", "-f", {NOBLE_ARM64_SSH_CONFIG_PATH!r}])
    except OSError:
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-exec-failed")
        return 1

if __name__ == "__main__":
    sys.exit(run_bound_sshd())
"""
NOBLE_ARM64_SSH_CONFIG = f"""AddressFamily inet
Port {NOBLE_ARM64_SSH_PORT}
ListenAddress {GUEST_SSH_IP}:{NOBLE_ARM64_SSH_PORT}
PidFile none
HostKey {NOBLE_ARM64_HOST_KEY}
HostKeyAlgorithms ssh-ed25519
KexAlgorithms {NOBLE_ARM64_KEX}
AuthorizedKeysFile {NOBLE_ARM64_AUTHORIZED_KEYS}
PubkeyAcceptedAlgorithms ssh-ed25519
AllowUsers root
PermitRootLogin prohibit-password
StrictModes yes
UsePAM yes
UseDNS no
AuthenticationMethods publickey
PubkeyAuthentication yes
PasswordAuthentication no
PermitEmptyPasswords no
KbdInteractiveAuthentication no
HostbasedAuthentication no
GSSAPIAuthentication no
DisableForwarding yes
AllowTcpForwarding no
AllowAgentForwarding no
X11Forwarding no
PermitTunnel no
PermitTTY no
PermitUserRC no
PermitUserEnvironment no
LoginGraceTime 10
"""
GUEST_PRIVATE_SSH_CHECK = f"""
import os, re, subprocess

def private_ssh_listening():
    sockets = subprocess.run(["/usr/bin/ss", "-H", "-lnt", "sport = :{NOBLE_ARM64_SSH_PORT}"],
                             capture_output=True, check=True, timeout=3)
    rows = [line.split() for line in sockets.stdout.splitlines()]
    return len(rows) == 1 and len(rows[0]) >= 5 and rows[0][3] == {f'{GUEST_SSH_IP}:{NOBLE_ARM64_SSH_PORT}'.encode('ascii')!r}

def private_sshd_running():
    try:
        result = subprocess.run(["/usr/bin/systemctl", "show", "--property=MainPID", "--value", {NOBLE_ARM64_SSH_UNIT!r}],
                                capture_output=True, check=True, timeout=5)
        pid = result.stdout.strip()
        return bool(re.fullmatch(rb"[1-9][0-9]{{0,9}}", pid) and int(pid) > 1 and
                    os.path.samefile("/proc/" + pid.decode("ascii") + "/exe", "/usr/sbin/sshd"))
    except (OSError, subprocess.SubprocessError):
        return False
"""
GUEST_NOBLE_ARM64_SSH_FIXTURE = GUEST_SNAPSHOT_PROBES + GUEST_PRIVATE_SSH_CHECK + f"""
import socket

def trusted(path, kind, private=False):
    info = os.lstat(path)
    if (os.path.realpath(path) != path or not kind(info.st_mode) or info.st_uid != 0 or info.st_gid != 0
            or info.st_mode & (0o077 if private else 0o022)):
        raise RuntimeError("untrusted private SSH fixture path")
    if kind is stat.S_ISREG and (info.st_nlink != 1 or not 0 < info.st_size <= 4096):
        raise RuntimeError("invalid private SSH fixture file size or identity")

def require_seed_keys(expected):
    for directory in ("/etc", "/etc/ssh", "/root", "/root/.ssh"):
        trusted(directory, stat.S_ISDIR)
    trusted({NOBLE_ARM64_HOST_KEY!r}, stat.S_ISREG, private=True)
    path = {NOBLE_ARM64_AUTHORIZED_KEYS!r}
    trusted(path, stat.S_ISREG)
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_CLOEXEC | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as key_file:
        data = key_file.read(4097)
    lines = [line.split()[:3] for line in data.splitlines() if line.strip() and not line.lstrip().startswith(b"#")]
    key = expected.encode("ascii").split()[:3]
    if len(data) > 4096 or len(key) != 3 or key[:2] != [b"restrict", b"ssh-ed25519"] or lines != [key]:
        raise RuntimeError("the exact fixture client key is unavailable")

def private_config():
    trusted("/run", stat.S_ISDIR)
    try:
        os.mkdir("/run/sshd", 0o755)
    except FileExistsError:
        pass
    trusted("/run/sshd", stat.S_ISDIR)
    with os.scandir("/run/sshd") as entries:
        if next(entries, None) is not None:
            raise RuntimeError("unexpected SSH privilege separation directory content")
    os.mkdir({NOBLE_ARM64_SSH_RUNTIME!r}, 0o700)
    trusted({NOBLE_ARM64_SSH_RUNTIME!r}, stat.S_ISDIR, private=True)
    path = {NOBLE_ARM64_SSH_CONFIG_PATH!r}
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC, 0o600)
    with os.fdopen(fd, "wb") as config:
        config.write({NOBLE_ARM64_SSH_CONFIG.encode('ascii')!r})
    trusted(path, stat.S_ISREG, private=True)
    return path

def private_pam_profile(name, data):
    # Preserve the complete PAM stack apart from three stock optional session callbacks.
    optional = {{
        "sshd": ((b"pam_motd.so", b"motd=/run/motd.dynamic"), (b"pam_motd.so", b"noupdate")),
        "common-session": ((b"pam_systemd.so",),),
    }}[name]
    if not 0 < len(data) <= 4096 or any(byte not in (9, 10) and not 32 <= byte <= 126 for byte in data):
        raise RuntimeError("invalid stock PAM profile")
    lines = data.splitlines(keepends=True)
    rules = [tuple(line.split()) for line in lines]
    if name == "sshd" and not {{(b"@include", item) for item in (b"common-auth", b"common-account", b"common-session")}} <= set(rules):
        raise RuntimeError("required stock PAM includes differ")
    removed = [index for index, row in enumerate(rules)
               if row[:2] in ((b"session", b"optional"), (b"-session", b"optional")) and row[2:] in optional]
    if sorted(rules[index][2:] for index in removed) != sorted(optional):
        raise RuntimeError("optional stock PAM session callbacks differ")
    return b"".join(line for index, line in enumerate(lines) if index not in removed)


def prepare_private_pam():
    trusted("/etc/pam.d", stat.S_ISDIR)
    profiles = {{}}
    for name in {NOBLE_ARM64_PAM_FILES!r}:
        path = "/etc/pam.d/" + name
        trusted(path, stat.S_ISREG)
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_CLOEXEC | os.O_NONBLOCK)
        with os.fdopen(fd, "rb") as profile:
            info = os.fstat(profile.fileno())
            if info.st_uid != 0 or info.st_gid != 0 or not stat.S_ISREG(info.st_mode) or info.st_mode & 0o022 or info.st_nlink != 1:
                raise RuntimeError("untrusted stock PAM inode")
            profiles[name] = private_pam_profile(name, profile.read(4097))
    for name, data in profiles.items():
        target = {NOBLE_ARM64_SSH_RUNTIME!r} + "/pam-" + name
        fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC, 0o600)
        with os.fdopen(fd, "wb") as output:
            output.write(data)
        trusted(target, stat.S_ISREG, private=True)


def inspect_local_banner():
    try:
        deadline = time.monotonic() + 3
        banner = b""
        with socket.create_connection(({GUEST_SSH_IP!r}, {NOBLE_ARM64_SSH_PORT}), timeout=3) as connection:
            while len(banner) < 8 and time.monotonic() < deadline:
                connection.settimeout(max(0.01, deadline - time.monotonic()))
                part = connection.recv(8 - len(banner))
                if not part:
                    break
                banner += part
        return banner == b"SSH-2.0-"
    except OSError:
        return False

def start_private_sshd(expected_key):
    signal.alarm(85)
    key_deadline = time.monotonic() + 8
    while True:
        try:
            require_seed_keys(expected_key)
            break
        except (OSError, RuntimeError):
            if time.monotonic() >= key_deadline:
                emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-keys-unavailable")
                return
            time.sleep(0.25)
    executable = "/usr/sbin/sshd"
    environment = {{"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C"}}
    try:
        path = private_config()
    except (OSError, RuntimeError):
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-config-invalid")
        return
    try:
        result = subprocess.run([executable, "-t", "-f", path], capture_output=True, env=environment, timeout=5)
    except OSError:
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-exec-failed")
        return
    except subprocess.SubprocessError:
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-config-invalid")
        return
    if result.returncode != 0:
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-config-invalid")
        return
    emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-config-verified")
    try:
        prepare_private_pam()
    except (OSError, RuntimeError):
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-pam-profile-invalid")
        return
    # Have PID 1 own the listener and its sessions independently of cloud-init's bootcmd cgroup.
    launch = [
        "/usr/bin/systemd-run", "--quiet", "--no-ask-password", "--expand-environment=no",
        "--unit=" + {NOBLE_ARM64_SSH_UNIT!r}, "--service-type=exec", "--property=TimeoutStartSec=20s",
        "--property=RuntimeMaxSec=90min", "--property=StandardInput=null", "--property=StandardOutput=null",
        "--property=StandardError=journal", "--setenv=LC_ALL=C", "--",
        "/usr/bin/unshare", "--mount", "--propagation", "private", "--", "/usr/bin/python3",
        "-I", "-B", "-c", {GUEST_NOBLE_ARM64_PAM_EXEC!r},
    ]
    try:
        subprocess.run(launch, capture_output=True, env=environment, timeout=23, check=True)
    except OSError:
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-exec-failed")
        return
    except subprocess.SubprocessError:
        emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-unit-start-failed")
        return
    emit_console({BOOT_CONSOLE_PREFIX!r} + b"private-sshd-unit-accepted")
    listening = False
    deadline = time.monotonic() + 27
    while time.monotonic() < deadline:
        try:
            listening = private_sshd_running() and private_ssh_listening()
        except (OSError, subprocess.SubprocessError):
            break
        if listening:
            break
        time.sleep(0.2)
    emit_console({BOOT_CONSOLE_PREFIX!r} + (b"private-sshd-listening" if listening else b"private-sshd-start-failed"))
    valid = False
    if listening:
        for attempt in range(3):
            if not private_sshd_running():
                break
            if inspect_local_banner():
                valid = True
                break
            if attempt < 2:
                time.sleep(0.3)
    emit_console({BOOT_CONSOLE_PREFIX!r} + (b"private-ssh-banner-present" if valid else b"private-ssh-banner-unavailable"))

if __name__ == "__main__":
    collect_snapshot(*sys.argv[1:3])
    start_private_sshd(sys.argv[3])
"""


# Run only over the pinned, fresh guest SSH connection. Before producing an
# identity or allowing the marker, require the same isolation as the harness.
GUEST_PROBE = inspect.getsource(read_guest_os_release) + GUEST_PRIVATE_SSH_CHECK + r"""
import json, os, platform, re, subprocess, sys
from pathlib import Path

def stage(name):
    print('package fixture readiness: ' + name, file=sys.stderr, flush=True)

nonce = sys.argv[1]
hostname = 'ovs-webui-package-ci-' + nonce[:8]
stage('root-user')
assert os.geteuid() == 0
stage('seeded-hostname')
assert platform.node() == hostname
stage('systemd-pid1')
assert Path('/proc/1/comm').read_text().strip() == 'systemd'
stage('vm-detection')
assert subprocess.run(['systemd-detect-virt', '--vm'], capture_output=True).stdout.strip() in (b'qemu', b'kvm')
stage('container-exclusion')
assert subprocess.run(['systemd-detect-virt', '--container'], capture_output=True).returncode != 0
if sys.argv[2] == 'with-fixture':
    stage('reboot-fixture')
    run = Path('/run/ovs-webui-package-ci/ovs')
    assert all((run / name).is_socket() for name in ('db.sock', 'switch.ctl', 'ci-pkg.mgmt'))
    witness = json.loads((run / 'ready.json').read_bytes())
    assert witness == dict(nonce=nonce, boot_id=Path('/proc/sys/kernel/random/boot_id').read_text().strip())
stage('guest-os-release')
distro = read_guest_os_release()
if len(sys.argv) == 4 and sys.argv[3] == 'private-ssh-socket':
    stage('private-ssh-listener')
    assert (distro['ID'], distro['VERSION_ID'], platform.machine()) == ('ubuntu', '24.04', 'aarch64')
    assert private_sshd_running() and private_ssh_listening()
stage('machine-identity')
machine = Path('/etc/machine-id').read_text().strip()
assert re.fullmatch('[0-9a-f]{32}', machine) and machine != '0' * 32
stage('guest-identity-report')
print(json.dumps(dict(machine_id=machine, boot_id=Path('/proc/sys/kernel/random/boot_id').read_text().strip(),
    hostname=hostname, distribution=distro['ID'], release=distro['VERSION_ID'],
    arch={'x86_64':'amd64','aarch64':'arm64'}[platform.machine()])), flush=True)
stage('guest-identity-flushed')
"""

GUEST_PREPARE = r"""
import json, os, stat, sys
from pathlib import Path
root, nonce, machine, boot = Path('/var/lib/ovs-webui-package-ci'), *sys.argv[1:]
assert Path('/etc/machine-id').read_text().strip() == machine
assert Path('/proc/sys/kernel/random/boot_id').read_text().strip() == boot
info = root.parent.lstat()
assert root.parent.resolve() == root.parent and stat.S_ISDIR(info.st_mode) and info.st_uid == 0 and info.st_mode & 0o022 == 0
assert not os.path.lexists('/etc/ovs-webui-package-ci.json')
os.umask(0o077)
root.mkdir(mode=0o700)
artifacts = root / 'artifacts'
artifacts.mkdir(mode=0o700, exist_ok=True)
info = artifacts.lstat()
assert stat.S_ISDIR(info.st_mode) and info.st_uid == 0 and info.st_mode & 0o022 == 0
assert not any(artifacts.iterdir())
(root / 'launcher').mkdir(mode=0o700)
(root / 'launcher/packaging').mkdir(mode=0o700)
(root / 'launcher/tests').mkdir(mode=0o700)
(root / 'launcher/tests/packaging').mkdir(mode=0o700)
os.umask(0o077)
with Path('/etc/ovs-webui-package-ci.json').open('x') as marker:
    json.dump(dict(nonce=nonce, machine_id=machine, purpose='ovs-webui-package-lifecycle'), marker)
"""

GUEST_PUT = r"""
import hashlib, os, sys
from pathlib import Path
path, checksum, maximum = Path(sys.argv[1]), sys.argv[2], int(sys.argv[3])
os.umask(0o077)
total, sha = 0, hashlib.sha256()
with path.open('xb') as output:
    while block := sys.stdin.buffer.read(1 << 20):
        total += len(block)
        if total > maximum:
            raise RuntimeError('guest artifact exceeds its limit')
        output.write(block)
        sha.update(block)
if total == 0 or sha.hexdigest() != checksum:
    raise RuntimeError('guest artifact digest differs')
"""


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def release_supported(distribution, release, package_format):
    stable, native = DISTRO[distribution]
    same_release = release == stable or native == "rpm" and re.fullmatch(r"9\.[0-9]{1,2}", release)
    return bool(same_release and package_format in (native, "tar"))


def copy_verified(source, destination, checksum, maximum, *, sparse=False):
    """Verify the private bytes QEMU or the guest actually consumes."""
    require(HASH.fullmatch(checksum), "a lowercase SHA-256 is required")
    total, digest = 0, hashlib.sha256()
    flags = os.O_RDONLY | getattr(os, "O_BINARY", 0) | getattr(os, "O_NONBLOCK", 0) | getattr(os, "O_NOFOLLOW", 0)
    with os.fdopen(os.open(source, flags), "rb") as original:
        info = os.fstat(original.fileno())
        require(stat.S_ISREG(info.st_mode) and 0 < info.st_size <= maximum, "invalid local input size or type")
        with destination.open("xb") as private:
            while block := original.read(1 << 20):
                if sparse and total == 0:
                    require(not block.startswith(b"QFI\xfb"), "the local fixture disk must be raw")
                total += len(block)
                require(total <= maximum, "local input exceeds its limit")
                digest.update(block)
                if sparse and block.count(0) == len(block):
                    private.seek(len(block), os.SEEK_CUR)
                else:
                    private.write(block)
            private.truncate(total)
    require(total == info.st_size and digest.hexdigest() == checksum, "local input SHA-256 differs")


def command(args, work, *, timeout=30, stdin=None, check=True):
    # Local tools use this account's installed binaries and this work directory.
    # In particular, do not inherit SSH agent/proxy, cloud or QEMU variables.
    env = {"PATH": os.environ.get("PATH", os.defpath), "HOME": str(work),
           "LC_ALL": "C", "TMPDIR": str(work)}
    result = subprocess.run(args, cwd=work, env=env, stdin=stdin if stdin else subprocess.DEVNULL,
                            capture_output=True, timeout=timeout)
    if check:
        require(result.returncode == 0, f"{Path(args[0]).name} failed with status {result.returncode}")
    return result


def qemu_arguments(arch, port, firmware, *, distribution=None, private_ssh_socket=False):
    require(1024 <= port <= 65535 and (arch != "arm64" or firmware), "invalid QEMU port or missing arm64 firmware")
    binary, machine = ARCH[arch]
    require(not private_ssh_socket or (distribution, arch) == ("ubuntu", "arm64"), "unsupported private SSH fixture guest")
    guest_port = NOBLE_ARM64_SSH_PORT if private_ssh_socket else 22
    nic = f"virtio-net-pci,netdev=ssh,romfile=,mac={GUEST_NETWORK_MAC}"
    if private_ssh_socket:
        nic += NOBLE_ARM64_VIRTIO_DISABLED_OFFLOADS
    args = [binary, "-machine", machine, "-accel", "tcg,thread=multi", "-cpu", "max", "-smp", "2", "-m", "3072",
            "-nodefaults", "-no-user-config", "-display", "none", "-monitor", "none", "-serial", "file:serial.log",
            "-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
            "-netdev", f"user,id=ssh,restrict=on,ipv6=off,hostfwd=tcp:127.0.0.1:{port}-{GUEST_SSH_IP}:{guest_port}",
            "-device", nic,
            "-drive", "if=none,id=disk,file=overlay.qcow2,format=qcow2",
            "-device", "virtio-blk-pci,drive=disk,bootindex=1",
            "-drive", "if=none,id=seed,file=seed.iso,format=raw,readonly=on",
            "-device", "virtio-blk-pci,drive=seed"]
    if distribution == "debian" and arch == "amd64":
        # Debian BTS #1111240 describes a pre-kernel GRUB failure with an ISA
        # serial console and no video device. Expose VGA without opening a display.
        args.extend(["-device", "VGA"])
    if firmware:
        args.extend(["-drive", "if=pflash,file=firmware-code.fd,format=raw,readonly=on",
                     "-drive", "if=pflash,file=firmware-vars.fd,format=raw"])
    return args


def narrow_noble_arm64_ssh(args):
    return (args.distribution, args.release, args.arch) == ("ubuntu", "24.04", "arm64")


def make_seed(work, nonce, port, *, package_network=False, private_ssh_socket=False):
    require(not private_ssh_socket or package_network, "private SSH socket requires the isolated package network")
    for name in ("client-key", "guest-key"):
        command(["ssh-keygen", "-q", "-t", "ed25519", "-C", "ovs-package-fixture", "-N", "", "-f", name], work)
    guest_public = (work / "guest-key.pub").read_text().strip()
    client_public = "restrict " + (work / "client-key.pub").read_text().strip()
    user_data = {
        "hostname": "ovs-webui-package-ci-" + nonce[:8], "preserve_hostname": False,
        "disable_root": False, "ssh_pwauth": False, "allow_public_ssh_keys": False,
        "ssh_genkeytypes": [], "ssh_deletekeys": True, "ssh_publish_hostkeys": {"enabled": False},
        "ssh_keys": {"ed25519_private": (work / "guest-key").read_text(), "ed25519_public": guest_public},
        "users": [{"name": "root", "lock_passwd": True, "ssh_authorized_keys": [client_public]}],
    }
    (work / "known-hosts").write_text(f"[127.0.0.1]:{port} {guest_public}\n")
    metadata = f"instance-id: ovs-package-{nonce}\nlocal-hostname: {user_data['hostname']}\n"
    seed = ["cloud-localds", "--filesystem", "iso9660"]
    if package_network:
        # This boot uses a local CIDATA seed. Apply the seeded users and host
        # keys in cloud-init-local without waiting for network-online.
        metadata += "dsmode: local\n"
        snapshot = (seed_console_program(GUEST_NOBLE_ARM64_SSH_FIXTURE, (client_public,))
                    if private_ssh_socket else GUEST_SEED_CONSOLE)
        user_data["bootcmd"] = [["python3", "-I", "-B", "-c", snapshot]]
        # Give the one isolated NIC a route to the SLIRP SSH peer without
        # depending on image-specific DHCP or adding a default gateway.
        network = {"version": 1, "config": [{
            "type": "physical", "name": "pkgci0", "mac_address": GUEST_NETWORK_MAC,
            "subnets": [{"type": "static", "address": GUEST_SSH_IP, "netmask": "255.255.255.0"}],
        }]}
        (work / "network-config").write_text(json.dumps(network) + "\n", encoding="ascii")
        seed.append("--network-config=network-config")
    (work / "user-data").write_text("#cloud-config\n" + json.dumps(user_data) + "\n")
    (work / "meta-data").write_text(metadata)
    command(seed + ["seed.iso", "user-data", "meta-data"], work)


@dataclass(frozen=True)
class NobleARM64SSH:
    port: int


def ssh_arguments(port, *, readiness=False):
    private = isinstance(port, NobleARM64SSH)
    args = ["ssh", "-F", "/dev/null", "-T", "-p", str(port.port if private else port), "-i", "client-key",
            "-o", "UserKnownHostsFile=known-hosts", "-o", "GlobalKnownHostsFile=/dev/null",
            "-o", "StrictHostKeyChecking=yes", "-o", "HostKeyAlgorithms=ssh-ed25519", "-o", "UpdateHostKeys=no",
            "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes",
            "-o", "ProxyCommand=none", "-o", "ProxyJump=none", "-o", "ClearAllForwardings=yes",
            "-o", "ForwardAgent=no", "-o", "ControlMaster=no"]
    if private:
        args += ["-o", f"KexAlgorithms={NOBLE_ARM64_KEX}", "-o", "ConnectTimeout=12"]
        if readiness:
            args.append("-v")
    else:
        args += ["-o", "ConnectTimeout=4"]
    return args + ["root@127.0.0.1"]


APT_STATUS_MARKER = re.compile(rb"package fixture apt status: (-?[0-9]{1,3})")
APT_ERROR_MARKER = re.compile(rb"package fixture apt error: ([A-Za-z0-9 .,:;()!?=+_%\-\[\]]{1,160})")


def guest_failure(action, stderr, *, transport_timeout=False):
    stderr = stderr or b""
    tail = stderr[-(16 << 10):]
    if len(tail) < len(stderr):
        tail = tail.partition(b"\n")[2]
    lines = list(reversed(tail.rpartition(b"\n")[0].split(b"\n")))
    stage = next((GUEST_STAGE_MARKERS[line] for line in lines if line in GUEST_STAGE_MARKERS), "unreported")
    detail = f"last stage: {stage}"
    if transport_timeout:
        detail += ", deadline: host-ssh-command"
    if action == "exercise" and stage.startswith("prior-apt-"):
        status = next((match for line in lines if (match := APT_STATUS_MARKER.fullmatch(line))), None)
        if status is not None and 0 < abs(int(status[1])) <= 255:
            detail += f", apt exit: {int(status[1])}"
            errors = [match[1].decode("ascii") for line in lines if (match := APT_ERROR_MARKER.fullmatch(line))]
            if errors:
                detail += ", apt errors: " + " | ".join(reversed(errors[:3]))
    if action == "start-ovs-fixture":
        category = next((GUEST_OVS_FAILURE_MARKERS[line] for line in lines if line in GUEST_OVS_FAILURE_MARKERS), None)
        if category is not None:
            detail += f", category: {category}"
    return f"guest action {action} failed ({detail})"


def guest(work, port, args, *, action=None, timeout=30, stdin=None, check=True, readiness=False):
    require(action is None or action in GUEST_ACTIONS, "invalid guest action")
    try:
        result = command(ssh_arguments(port, readiness=readiness) + [shlex.join(args)], work, timeout=timeout, stdin=stdin, check=False)
    except (OSError, subprocess.TimeoutExpired) as error:
        if not check and action is None:
            raise
        transport_timeout = action == "exercise" and isinstance(error, subprocess.TimeoutExpired)
        raise RuntimeError(guest_failure(action or "remote-command", getattr(error, "stderr", None),
                                         transport_timeout=transport_timeout)) from None
    if check and result.returncode != 0:
        raise RuntimeError(guest_failure(action or "remote-command", result.stderr))
    require(len(result.stdout) < 128 << 10, "guest report exceeds its limit")
    return result


def check_guest(info, nonce, arch, distribution, release, previous):
    require(isinstance(info, dict) and info.get("hostname") == "ovs-webui-package-ci-" + nonce[:8] and info.get("arch") == arch and
            info.get("distribution") == distribution and info.get("release") == release and
            re.fullmatch(r"[a-f0-9]{32}", info.get("machine_id", "")) and BOOT.fullmatch(info.get("boot_id", "")),
            "guest fixture platform or identity differs")
    if previous:
        require(info["machine_id"] == previous["machine_id"], "guest instance changed during reboot")
        return info["boot_id"] != previous["boot_id"]
    return True


def wait_guest(vm, work, port, args, nonce, previous=None):
    deadline = time.monotonic() + args.boot_timeout
    private = isinstance(port, NobleARM64SSH)
    observed = set()
    furthest_ssh_phase = -1
    saw_seed = False
    boot_snapshot = set()
    while time.monotonic() < deadline:
        require_qemu_running(vm, work, "guest readiness")
        # The serial log spans both boots. A first-boot marker is never
        # presented as evidence of readiness after the reboot.
        if not previous:
            markers = console_lines(work)
            saw_seed |= SEED_CONSOLE_MARKER in markers
            boot_snapshot.update(BOOT_CONSOLE_MARKERS[line] for line in markers if line in BOOT_CONSOLE_MARKERS)
        try:
            mode = "with-fixture" if previous else "fresh-guest"
            probe = [args.guest_python, "-I", "-B", "-c", GUEST_PROBE, nonce, mode]
            if narrow_noble_arm64_ssh(args):
                probe.append("private-ssh-socket")
            attempt = min(NOBLE_ARM64_CONNECTED_PROBE_SECONDS, deadline - time.monotonic()) if private else 10
            if attempt <= 0:
                break
            result = guest(work, port, probe, timeout=attempt, check=False, readiness=private)
        except subprocess.TimeoutExpired as error:
            observed.add(readiness_category(error.stderr, "ssh-or-probe-timeout"))
            stderr = error.stderr
        else:
            stderr = result.stderr
            if result.returncode == 0:
                info = json.loads(result.stdout)
                if check_guest(info, nonce, args.arch, args.distribution, args.release, previous):
                    return info
                observed.add("previous-boot-still-active")
            else:
                fallback = "ssh-unclassified" if result.returncode == 255 else "probe-before-marker"
                observed.add(readiness_category(result.stderr, fallback))
        if private:
            furthest_ssh_phase = max(furthest_ssh_phase, ssh_readiness_phase(stderr))
            time.sleep(max(0, min(2, deadline - time.monotonic())))
        else:
            time.sleep(2)
    require_qemu_running(vm, work, "guest readiness")
    which = "a new boot" if previous else "a pinned guest SSH and systemd identity"
    categories = ",".join(sorted(observed)) or "no-attempt"
    detail = f"readiness={categories}, serial={serial_readiness(work)}"
    if furthest_ssh_phase >= 0:
        detail += ", ssh-progress=" + SSH_READINESS_PHASES[furthest_ssh_phase][0]
    if not previous:
        markers = console_lines(work)
        if saw_seed or SEED_CONSOLE_MARKER in markers:
            detail += ", seed=seed-consumed"
        boot_snapshot.update(BOOT_CONSOLE_MARKERS[line] for line in markers if line in BOOT_CONSOLE_MARKERS)
        if boot_snapshot:
            detail += ", guest-snapshot=" + ",".join(sorted(boot_snapshot))
    raise RuntimeError(f"did not observe {which} within the boot budget ({detail})")


def readiness_category(stderr, fallback):
    stderr = stderr or b""
    tail = stderr[-QEMU_LOG_TAIL:]
    if len(tail) != len(stderr):
        tail = tail.partition(b"\n")[2]
    for line in reversed(tail.splitlines()):
        if line in READINESS_MARKERS:
            return READINESS_MARKERS[line]
    tail = tail.lower()
    return next((category for category, markers in SSH_READINESS_ERRORS if any(marker in tail for marker in markers)), fallback)


def ssh_readiness_phase(stderr):
    stderr = stderr or b""
    tail = stderr[-QEMU_LOG_TAIL:]
    if len(tail) < len(stderr):
        tail = tail.partition(b"\n")[2]
    lines = tail.rpartition(b"\n")[0].splitlines()
    return max((index for index, (_, pattern) in enumerate(SSH_READINESS_PHASES)
                if any(pattern.fullmatch(line) for line in lines)), default=-1)


def console_lines(work):
    tail = bounded_log_tail(work / "serial.log") or b""
    complete, _, _ = tail.rpartition(b"\n")
    return {line.removesuffix(b"\r") for line in complete.split(b"\n")}


def serial_readiness(work):
    tail = bounded_log_tail(work / "serial.log")
    if not tail:
        return "missing-or-empty"
    tail = tail.lower()
    offset, latest = -1, "unclassified"
    for category, markers in SERIAL_READINESS_MARKERS:
        position = max(tail.rfind(marker) for marker in markers)
        if position > offset:
            offset, latest = position, category
    return latest


def bounded_log_tail(path):
    try:
        with path.open("rb") as log:
            offset = max(0, log.seek(0, os.SEEK_END) - QEMU_LOG_TAIL)
            log.seek(offset)
            tail = log.read(QEMU_LOG_TAIL)
    except OSError:
        return None
    if offset:
        # Discard any partial first line so embedded text cannot become a prefix.
        tail = tail.partition(b"\n")[2]
    return tail


def qemu_startup_category(work):
    tail = bounded_log_tail(work / "qemu.log")
    if tail is None:
        return "diagnostic-unavailable"
    for line in reversed(tail.lower().splitlines()):
        if line.startswith(QEMU_ERROR_PREFIXES):
            for category, markers in QEMU_STARTUP_ERRORS:
                if any(marker in line for marker in markers):
                    return category
    return "unclassified"


def require_qemu_running(vm, work, readiness):
    status = vm.poll()
    if status is None:
        return
    outcome = f"signal={-status}" if status < 0 else f"exit={status}"
    category = qemu_startup_category(work)
    raise RuntimeError(f"QEMU exited before {readiness} ({outcome}, category={category})")


@contextmanager
def launched(vm_args, work):
    with (work / "qemu.log").open("xb") as log:
        vm = subprocess.Popen(vm_args, cwd=work, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=log,
                              env={"PATH": os.environ.get("PATH", os.defpath), "HOME": str(work), "LC_ALL": "C"})
        try:
            yield vm
        finally:
            if vm.poll() is None:
                vm.terminate()
                try:
                    vm.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    vm.kill()
                    vm.wait(timeout=10)


def upload(work, port, interpreter, source, target, maximum, checksum=None):
    if checksum is None:
        require(source.stat().st_size <= maximum, "local harness file exceeds its limit")
        checksum = hashlib.sha256(source.read_bytes()).hexdigest()
    with source.open("rb") as stream:
        guest(work, port, [interpreter, "-I", "-B", "-c", GUEST_PUT, target, checksum, str(maximum)],
              action="upload-input", stdin=stream, timeout=180)


def prepare_offline_inputs(work, args):
    if args.offline_ovs_debs is None:
        return {}
    require(RELEASES.get(args.distribution) == args.release and
            args.format in {"deb", "tar"}, "offline OVS platform differs")
    manifest = work / f"{args.distribution}-ovs.json"
    copy_verified(args.offline_ovs_debs, manifest, args.offline_ovs_debs_sha256, MAX_MANIFEST)
    packages = reviewed_manifest(manifest.read_bytes(), args.offline_ovs_debs_sha256, args.arch, args.distribution)
    for name, details in packages.items():
        filename = name + ".deb"
        copy_verified(args.offline_ovs_debs.parent / filename, work / filename, details["sha256"], MAX_DEB)
    return packages


def stage_offline_ovs(work, port, args, nonce, before, packages):
    interpreter = args.guest_python
    upload(work, port, interpreter, REPO / "tests/packaging/ubuntu_ovs_debs.py", GUEST_OFFLINE_OVS, 1 << 20)
    guest_inputs = GUEST_ROOT + "/artifacts/"
    upload(work, port, interpreter, work / f"{args.distribution}-ovs.json", guest_inputs + f"{args.distribution}-ovs.json", MAX_MANIFEST,
           args.offline_ovs_debs_sha256)
    for name, details in packages.items():
        filename = name + ".deb"
        upload(work, port, interpreter, work / filename, guest_inputs + filename, MAX_DEB, details["sha256"])
    result = guest(work, port, ["env", "OVS_WEBUI_PACKAGE_VM=1", interpreter, "-I", "-B", GUEST_OFFLINE_OVS,
                                 nonce, before["boot_id"], args.arch, args.offline_ovs_debs_sha256, args.distribution],
                   action="stage-offline-ovs", timeout=300)
    require(json.loads(result.stdout) == {f"{args.distribution}_ovs_debs_sha256": args.offline_ovs_debs_sha256},
            "guest did not verify the reviewed offline OVS inputs")


def prepare_package_guest(work, port, args, nonce, before):
    interpreter = args.guest_python
    guest(work, port, [interpreter, "-I", "-B", "-c", GUEST_PREPARE, nonce, before["machine_id"], before["boot_id"]],
          action="prepare")
    upload(work, port, interpreter, REPO / "tests/packaging/lifecycle_vm.py", GUEST_HARNESS, 1 << 20)
    upload(work, port, interpreter, REPO / "tests/packaging/guest_os_release.py",
           GUEST_ROOT + "/launcher/tests/packaging/guest_os_release.py", 1 << 20)
    upload(work, port, interpreter, REPO / "packaging/build_artifacts.py", GUEST_ROOT + "/launcher/packaging/build_artifacts.py", 1 << 20)
    upload(work, port, interpreter, REPO / "tests/packaging/provision_dummy_ovs.py", GUEST_OVS, 1 << 20)


def exercise(work, port, args, nonce, before, offline_ovs=None):
    prepare_package_guest(work, port, args, nonce, before)
    if offline_ovs:
        stage_offline_ovs(work, port, args, nonce, before, offline_ovs)
    start_package_fixture(work, port, args.guest_python, nonce)
    return exercise_installed_packages(work, port, args, nonce, before)


def start_package_fixture(work, port, interpreter, nonce):
    guest(work, port, ["env", "OVS_WEBUI_PACKAGE_VM=1", interpreter, "-I", "-B", GUEST_OVS, "install", "--nonce", nonce],
          action="start-ovs-fixture", timeout=110)


def exercise_installed_packages(work, port, args, nonce, before):
    interpreter = args.guest_python
    prior = GUEST_ROOT + "/artifacts/prior." + args.format
    candidate = GUEST_ROOT + "/artifacts/candidate." + args.format
    upload(work, port, interpreter, work / "prior", prior, MAX_PACKAGE, args.prior_sha256)
    upload(work, port, interpreter, work / "candidate", candidate, MAX_PACKAGE, args.candidate_sha256)
    prefix = ["env", "OVS_WEBUI_PACKAGE_VM=1", interpreter, "-I", "-B", GUEST_HARNESS]
    operation = prefix + ["exercise", "--nonce", nonce, "--format", args.format, "--prior", prior,
                          "--prior-sha256", args.prior_sha256, "--candidate", candidate, "--candidate-sha256", args.candidate_sha256]
    if args.verify_post_upgrade_recovery:
        operation.append("--verify-post-upgrade-recovery")
    report = json.loads(guest(work, port, operation, action="exercise", timeout=900).stdout)
    require(report.get("boot_id_before") == before["boot_id"], "exercise boot evidence differs")
    verify_upgrade_recovery_report(args, report)
    reboot = guest(work, port, ["systemctl", "--no-block", "reboot"], action="reboot", timeout=15, check=False)
    if reboot.returncode not in (0, 255):
        raise RuntimeError(guest_failure("reboot", reboot.stderr))
    return prefix


def accept_report(args, before, after, report):
    require(before["boot_id"] != after["boot_id"] and report["boot_id_before"] == before["boot_id"] and
            report["boot_id_after"] == after["boot_id"] and
            report["prior"]["sha256"] == args.prior_sha256 and report["candidate"]["sha256"] == args.candidate_sha256 and
            report["format"] == args.format and report.get("boot_forwarding") is True and report["forwarding_samples"] > 0,
            "reboot, package or forwarding evidence differs")
    require(all(report["host"][key] == before[key] for key in ("arch", "distribution", "release")) and
            report["stages"] == list(LIFECYCLE_STAGES) and
            report.get("manager_schema_compatibility") in {"schema-unchanged", "prior-refused-newer-schema"},
            "incomplete lifecycle evidence")
    keys = ("host", "format", "prior", "candidate", "candidate_file", "boot_id_before", "boot_id_after", "ovs_config_sha256",
            "ovs_processes", "boot_ovs_processes", "ovs_version", "stages", "manager_schema_compatibility",
            "forwarding_samples", "boot_forwarding")
    verify_upgrade_recovery_report(args, report)
    if args.verify_post_upgrade_recovery:
        keys += ("post_upgrade_recovery",)
    return {"image_sha256": args.image_sha256, "lifecycle": {key: report[key] for key in keys}}


def verify_upgrade_recovery_report(args, report):
    if args.verify_post_upgrade_recovery:
        require(args.format == "deb" and report.get("post_upgrade_recovery") == POST_UPGRADE_RECOVERY,
                "missing exact post-upgrade recovery evidence")
    else:
        require("post_upgrade_recovery" not in report, "unexpected post-upgrade recovery evidence")


def qualification(args):
    with tempfile.TemporaryDirectory(prefix="ovs-package-qemu-") as tmp:
        work = Path(tmp).resolve()
        require(work.stat().st_mode & 0o077 == 0, "work directory is not private")
        nonce = secrets.token_hex(16)
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        # If another process claims the port before QEMU binds it, the fresh
        # pinned host key prevents the driver from sending files to that process.
        offline_ovs = prepare_offline_inputs(work, args)
        copy_verified(args.image, work / "base.raw", args.image_sha256, MAX_DISK, sparse=True)
        (work / "base.raw").chmod(0o400)
        for name, path, checksum in (("prior", args.prior, args.prior_sha256), ("candidate", args.candidate, args.candidate_sha256)):
            copy_verified(path, work / name, checksum, MAX_PACKAGE)
        if args.firmware_code:
            copy_verified(args.firmware_code, work / "firmware-code.fd", args.firmware_code_sha256, MAX_FIRMWARE)
            copy_verified(args.firmware_vars, work / "firmware-vars.fd", args.firmware_vars_sha256, MAX_FIRMWARE)
        command(["qemu-img", "create", "-f", "qcow2", "-F", "raw", "-b", "base.raw", "overlay.qcow2"], work)
        private_ssh_socket = narrow_noble_arm64_ssh(args)
        make_seed(work, nonce, port, package_network=True, private_ssh_socket=private_ssh_socket)
        qemu = qemu_arguments(args.arch, port, bool(args.firmware_code), distribution=args.distribution,
                              private_ssh_socket=private_ssh_socket)
        ssh_port = NobleARM64SSH(port) if private_ssh_socket else port
        with launched(qemu, work) as vm:
            before = wait_guest(vm, work, ssh_port, args, nonce)
            prefix = exercise(work, ssh_port, args, nonce, before, offline_ovs)
            after = wait_guest(vm, work, ssh_port, args, nonce, before)
            result = guest(work, ssh_port, prefix + ["verify-reboot", "--nonce", nonce], action="verify-reboot", timeout=300)
            report = accept_report(args, before, after, json.loads(result.stdout))
            if offline_ovs:
                report[f"{args.distribution}_ovs_debs_sha256"] = args.offline_ovs_debs_sha256
            return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=ARCH, required=True)
    parser.add_argument("--distribution", choices=DISTRO, required=True)
    parser.add_argument("--release", required=True)
    parser.add_argument("--format", choices=("deb", "rpm", "tar"), required=True)
    parser.add_argument("--guest-python", choices=("python3", "python3.9", "python3.10", "python3.11", "python3.12", "python3.13", "python3.14"),
                        default="python3", help="guest Python 3.9 or newer")
    for key in ("image", "prior", "candidate", "firmware-code", "firmware-vars"):
        required = not key.startswith("firmware")
        parser.add_argument("--" + key, type=Path, required=required)
        parser.add_argument("--" + key + "-sha256", required=required)
    parser.add_argument("--boot-timeout", type=int, default=300, help="limit in seconds for each of the two boots (60-900)")
    parser.add_argument("--verify-post-upgrade-recovery", action="store_true", help="exercise worker loss after a native Deb upgrade commits")
    parser.add_argument("--offline-ovs-debs", "--ubuntu-ovs-debs", type=Path,
                        help="reviewed Ubuntu 24.04 or Debian 13 OVS DEB manifest next to its exact packages")
    parser.add_argument("--offline-ovs-debs-sha256", "--ubuntu-ovs-debs-sha256",
                        help="independently reviewed SHA-256 of the offline OVS manifest")
    args = parser.parse_args()
    require(sys.platform == "linux" and os.geteuid() != 0, "run the launcher as an unprivileged Linux host user")
    require(release_supported(args.distribution, args.release, args.format), "unsupported distribution/release/format cell")
    require(not args.verify_post_upgrade_recovery or args.format == "deb", "post-upgrade recovery currently requires a native Deb cell")
    require((args.offline_ovs_debs is None) == (args.offline_ovs_debs_sha256 is None),
            "provide both offline OVS manifest and SHA-256")
    require(60 <= args.boot_timeout <= 900 and args.prior_sha256 != args.candidate_sha256, "invalid boot budget or package pair")
    firmware = [args.firmware_code, args.firmware_code_sha256, args.firmware_vars, args.firmware_vars_sha256]
    require(all(firmware) or args.arch == "amd64" and not any(firmware), "complete pinned firmware pair required")
    for binary in (ARCH[args.arch][0], "qemu-img", "cloud-localds", "genisoimage", "ssh-keygen", "ssh"):
        require(shutil.which(binary), f"required local tool unavailable: {binary}")
    os.umask(0o077)
    signal.signal(signal.SIGTERM, lambda *_: sys.exit("QEMU qualification interrupted"))
    print(json.dumps(qualification(args), indent=2))


if __name__ == "__main__":
    try:
        main()
    except (KeyError, OSError, RuntimeError, TypeError, ValueError, subprocess.TimeoutExpired) as error:
        raise SystemExit(f"QEMU package qualification failed: {error}") from None
