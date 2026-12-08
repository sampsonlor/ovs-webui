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
GUEST_SCHEMA_CHECKER = GUEST_ROOT + "/artifacts/sqlite-snapshot-check"
GUEST_OVS = GUEST_ROOT + "/launcher/tests/packaging/provision_dummy_ovs.py"
GUEST_OFFLINE_OVS = GUEST_ROOT + "/launcher/tests/packaging/ubuntu_ovs_debs.py"
HASH = re.compile(r"[a-f0-9]{64}")
BOOT = re.compile(r"[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}")
MAX_DISK = 32 << 30
MAX_PACKAGE = 256 << 20
MAX_FIRMWARE = 128 << 20
QEMU_LOG_TAIL = 16 << 10
GUEST_SSH_IP = "10.0.2.15"
NOBLE_ARM64_PROBE_SECONDS = 30
SERIAL_BEFORE_BOOT = "serial-before.sock"
SERIAL_AFTER_BOOT = "serial-after.sock"
SERIAL_ISOLATION_BOOT = "serial-isolation.sock"
SERIAL_INSTALL_BOOT = "serial-install.sock"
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
GUEST_ACTIONS = frozenset({"prepare", "upload-input", "readonly-inputs", "stage-offline-ovs", "stage-native-ovs-rpms", "start-ovs-fixture", "observe-ovs-fixture",
                           "exercise", "candidate-fresh-install", "reboot", "verify-reboot", "candidate-apt-setup-plan", "candidate-stock-install", "stock-noble-transition", "prepare-restore-isolation", "verify-restore-isolation",
                           "prepare-restore-install", "verify-restore-install"})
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
    "noble-ovs-guest-verified", "noble-ovs-inputs-verified", "noble-ovs-intent-published",
    "noble-ovs-intent-verified", "noble-ovs-recovered-forwarding-verified",
    "stock-forward-dpkg-dispatch-admitted", "stock-forward-prior-sealed", "stock-forward-candidate-converted",
    "stock-reverse-plan-refused", "stock-reverse-admission-refused", "stock-reverse-dispatch-recorded",
    "stock-reverse-checkpoint-uncertain", "stock-reverse-packages-verified", "stock-reverse-post-dispatch-failure",
    "stock-reverse-private-recovery-verified", "stock-writer-fence-sources-verified",
    "stock-writer-fence-ext4-verified", "stock-writer-fence-permissions-verified",
    "stock-writer-fence-lease-conflicts-verified", "stock-writer-fence-privileged-swap-verified",
    "stock-writer-fence-drift-refused", "stock-writer-fence-completed",
    "candidate-artifact-verified", "ovs-configuration-verified", "ovs-processes-verified",
    "exercise-root-opt-in-verified", "exercise-marker-verified", "exercise-vm-isolation-verified",
    "exercise-platform-verified", "exercise-state-directory-verified", "exercise-artifact-directory-verified",
    "exercise-runtime-directory-verified", "exercise-db-socket-verified", "exercise-control-socket-verified",
    "exercise-management-socket-verified", "exercise-database-file-verified",
    "prior-report-ready", "prior-install-started",
    "prior-app-account-ready", "prior-app-tls-created", "prior-app-unit-configured",
    "prior-app-manager-data-initialized", "prior-app-web-data-initialized", "prior-app-admin-initialized",
    "prior-app-services-started", "prior-app-tls-ipc-ready", "prior-app-credentials-seeded",
    "prior-app-login-started", "prior-app-login-reply", "prior-app-elevation-started", "prior-app-elevation-reply",
    "prior-app-token-started", "prior-app-token-reply",
    "prior-package-change-completed", "prior-unit-reload-completed",
    "prior-installed-files-verified", "prior-installed-versions-verified",
    "prior-application-state-absent", "prior-services-disabled", "prior-forwarding-witness-clean",
    "prior-apt-removal-disabled", "prior-apt-lock-unavailable", "prior-apt-dependency-error",
    "prior-apt-local-access-error", "prior-apt-dpkg-error", "prior-apt-archives-unavailable",
    "prior-apt-timeout", "prior-apt-exec-error", "prior-apt-failed",
    "schema-checker-verified", "pre-upgrade-services-stopped", "pre-upgrade-pair-snapshotted",
    "pre-upgrade-archive-created", "pre-upgrade-manager-identity-read", "pre-upgrade-web-identity-read",
    "pre-upgrade-manager-source-verified", "pre-upgrade-manager-sidecars-clear", "pre-upgrade-manager-snapshot-verified",
    "pre-upgrade-web-source-verified", "pre-upgrade-web-sidecars-clear", "pre-upgrade-web-snapshot-verified",
    *(f"pre-upgrade-{role}-sidecar-{kind}-stop-{outcome}"
      for role in ("manager", "web") for kind in ("wal", "journal", "shm")
      for outcome in ("success", "timeout", "signal", "other")),
    "schema-services-stopping", "schema-services-stop-timeout", "schema-services-stopped",
    "schema-manager-source-verified", "schema-manager-sidecars-clear", "schema-manager-snapshot-verified",
    "schema-manager-read-verified", "schema-prior-probe-ready", "schema-prior-probe-version-verified",
    "schema-prior-probe-exec-denied", "schema-prior-probe-timeout", "schema-prior-probe-refusal-verified",
    "schema-prior-probe-bytes-unchanged", "schema-prior-pair-unchanged", "schema-forwarding-witness-clean",
    "alma-ovs-collect-started", "alma-ovs-live-witness-verified", "alma-ovs-vendor-masks-verified",
    "upload-opened", "upload-stream-complete", "upload-verified",
)
GUEST_STAGE_MARKERS = {f"package fixture stage: {stage}".encode("ascii"): stage
                       for stage in (*GUEST_FIXTURE_STAGES, *GUEST_EXERCISE_STAGES,
                                     *LIFECYCLE_STAGES, "ovs-baseline-verified", "readonly-inputs-guest-verified",
                                     "readonly-inputs-device-verified", "candidate-fresh-clean-state-verified",
                                     "candidate-fresh-installed-versions-verified", "candidate-fresh-app-admin-initialized",
                                     "candidate-fresh-app-services-started", "candidate-fresh-https-verified",
                                     "candidate-fresh-session-verified", "candidate-fresh-about-verified",
                                     "candidate-fresh-inventory-verified",
                                     "candidate-fresh-scoped-token-verified", "candidate-fresh-support-bundle-verified",
                                     "reboot-identity-verified", "boot-forwarding-verified",
                                     "restore-isolation-negative-cases-verified", "restore-isolation-masks-installed",
                                     "restore-isolation-fresh-preflight-verified", "restore-isolation-persistent-masks-verified",
                                     "restore-isolation-prepared", "restore-isolation-boot-verified", "restore-isolation-preflight-verified",
                                     "restore-custody-competing-descriptor-verified", "restore-custody-held",
                                     "restore-custody-reopened", "restore-custody-released",
                                     "restore-install-backup-sealed", "restore-install-candidate-prepared",
                                     "restore-install-abort-verified", "restore-install-mixed-pair",
                                     "restore-install-mixed-boot-verified", "restore-install-terminal-verified",
                                     "restore-install-retained-ovs-reconciled", "restore-install-retained-auth-verified",
                                     "restore-install-fresh-confdb-started", "restore-install-fresh-ovs-reconciled")}
MANAGED_TLS_STAGE_MARKERS = {f"package fixture stage: {stage}".encode("ascii"): stage for stage in (
    "managed-tls-restore-preflight-started", "managed-tls-source-review-started", "managed-tls-guide-read-started",
    "managed-tls-bootstrap-started", "managed-tls-public-certificate-started", "managed-tls-session-rotation-started",
    "managed-tls-trust-file-started", "managed-tls-runtime-configuration-started", "managed-tls-key-custody-started",
    "managed-tls-units-starting", "managed-tls-trust-readiness-started", "managed-tls-peer-identity-started",
    "managed-tls-prior-session-started", "managed-tls-admin-authority-started",
    "managed-tls-units-stopping", "managed-tls-units-stopped", "managed-tls-initialization-verified",
)}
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
    "guest-os-release", "machine-identity", "guest-identity-report", "guest-identity-flushed")}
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
                  "port22-unknown", "ed25519-key-present", "ed25519-key-absent", "ed25519-key-unknown",  # gitleaks:allow Enumerated probe result labels.
                  "loopback-banner-probing", "loopback-banner-observed", "loopback-banner-refused", "loopback-banner-timeout",
                  "loopback-banner-invalid", "loopback-banner-unavailable", "serial-relay-guard-failed",
                  "serial-relay-unavailable", "serial-relay-ready", "serial-relay-session-failed")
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
import json, re, signal, socket, subprocess, sys, time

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

def observe_loopback_banner():
    deadline = time.monotonic() + 3
    try:
        with socket.create_connection(("127.0.0.1", 22), timeout=3) as peer:
            banner = bytearray()
            while len(banner) < 255 and b"\n" not in banner:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    return "loopback-banner-timeout"
                peer.settimeout(remaining)
                chunk = peer.recv(255 - len(banner))
                if not chunk:
                    break
                banner.extend(chunk)
    except ConnectionRefusedError:
        return "loopback-banner-refused"
    except TimeoutError:
        return "loopback-banner-timeout"
    except OSError:
        return "loopback-banner-unavailable"
    first = bytes(banner).partition(b"\n")
    if first[1] and re.fullmatch(rb"SSH-2\.0-OpenSSH_[\x21-\x7e]+(?: [\x20-\x7e]*)?\r", first[0]):
        return "loopback-banner-observed"
    return "loopback-banner-invalid"


def collect_snapshot(mac, ipv4, option="", nonce=""):
    time.sleep(55)
    signal.alarm(48 if option == "serial-relay" else 12)
    emit_console(b"package fixture console: snapshot-observing")
    if option == "serial-relay":
        # Probe the local service independently of the emulated NIC and procfs listener diagnostics.
        emit_console(b"package fixture console: loopback-banner-probing")
        for attempt in range(8):
            banner = observe_loopback_banner()
            emit_console(b"package fixture console: " + banner.encode("ascii"))
            if banner == "loopback-banner-observed":
                signal.alarm(0)
                serve_serial_guest(nonce)
                return
            if attempt < 7:
                time.sleep(2)
        return
    states = (*observe_network(mac, ipv4), observe_listener(), observe_key())
    if option == "loopback-banner":
        states += (observe_loopback_banner(),)
    for state in states:
        emit_console(b"package fixture console: " + state.encode("ascii"))
"""

GUEST_SNAPSHOT_MAIN = """
if __name__ == "__main__":
    collect_snapshot(*sys.argv[1:])
"""
GUEST_BOOT_SNAPSHOT = GUEST_SNAPSHOT_PROBES + GUEST_SNAPSHOT_MAIN


def guest_bootcmd(snapshot):
    return GUEST_CONSOLE_WRITER + f"""
import subprocess, sys

def launch_snapshot(options=()):
    emit_console({SEED_CONSOLE_MARKER!r})
    args = ["/usr/bin/python3", "-I", "-B", "-c", {snapshot!r}, {GUEST_NETWORK_MAC!r}, {GUEST_SSH_IP!r}, *options]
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
    launch_snapshot(sys.argv[1:])
"""


GUEST_SEED_CONSOLE = guest_bootcmd(GUEST_BOOT_SNAPSHOT)


# Run only over the pinned, fresh guest SSH connection. Before producing an
# identity or allowing the marker, require the same isolation as the harness.
GUEST_PROBE = inspect.getsource(read_guest_os_release) + r"""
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
    print('package fixture stage: upload-opened', file=sys.stderr, flush=True)
    while block := sys.stdin.buffer.read(1 << 20):
        total += len(block)
        if total > maximum:
            raise RuntimeError('guest artifact exceeds its limit')
        output.write(block)
        sha.update(block)
print('package fixture stage: upload-stream-complete', file=sys.stderr, flush=True)
if total == 0 or sha.hexdigest() != checksum:
    raise RuntimeError('guest artifact digest differs')
print('package fixture stage: upload-verified', file=sys.stderr, flush=True)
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


@dataclass(frozen=True)
class SerialEndpoint:
    host_key_port: int
    qemu_pid: int
    control_path: str = ""


def qemu_arguments(arch, port, firmware, *, distribution=None, serial_ssh=False):
    require(1024 <= port <= 65535 and (arch != "arm64" or firmware), "invalid QEMU port or missing arm64 firmware")
    require(not serial_ssh or (distribution, arch) == ("ubuntu", "arm64"), "serial SSH requires Ubuntu arm64")
    binary, machine = ARCH[arch]
    nic = f"virtio-net-pci,netdev=ssh,romfile=,mac={GUEST_NETWORK_MAC}"
    network = "user,id=ssh,restrict=on,ipv6=off"
    if not serial_ssh:
        network += f",hostfwd=tcp:127.0.0.1:{port}-{GUEST_SSH_IP}:22"
    cpu = "neoverse-n1" if serial_ssh else "max"
    args = [binary, "-machine", machine, "-accel", "tcg,thread=multi", "-cpu", cpu, "-smp", "2", "-m", "3072",
            "-nodefaults", "-no-user-config", "-display", "none", "-monitor", "none", "-serial", "file:serial.log",
            "-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
            "-netdev", network,
            "-device", nic,
            "-drive", "if=none,id=disk,file=overlay.qcow2,format=qcow2",
            "-device", "virtio-blk-pci,drive=disk,bootindex=1",
            "-drive", "if=none,id=seed,file=seed.iso,format=raw,readonly=on",
            "-device", "virtio-blk-pci,drive=seed"]
    if serial_ssh:
        from qemu_serial_ssh import PORT_NAME, SOCKET_NAME

        args.extend(["-chardev", f"socket,id=serialssh,path={SOCKET_NAME},server=on,wait=off",
                     "-device", "virtio-serial-pci",
                     "-device", f"virtserialport,nr=1,chardev=serialssh,name={PORT_NAME}"])
    if distribution == "debian" and arch == "amd64":
        # Debian BTS #1111240 describes a pre-kernel GRUB failure with an ISA
        # serial console and no video device. Expose VGA without opening a display.
        args.extend(["-device", "VGA"])
    if firmware:
        args.extend(["-drive", "if=pflash,file=firmware-code.fd,format=raw,readonly=on",
                     "-drive", "if=pflash,file=firmware-vars.fd,format=raw"])
    return args


def trace_ssh_readiness(args):
    return (args.distribution, args.release, args.arch) == ("ubuntu", "24.04", "arm64")


def make_seed(work, nonce, port, *, package_network=False, loopback_banner=False, serial_ssh=False):
    require(not loopback_banner or package_network, "loopback banner requires the package guest seed")
    require(not serial_ssh or loopback_banner, "serial SSH requires an authenticated guest seed and loopback banner")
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
        bootcmd = ["python3", "-I", "-B", "-c", GUEST_SEED_CONSOLE]
        if serial_ssh:
            from qemu_serial_ssh import GUEST_RELAY

            bootcmd[-1] = guest_bootcmd(GUEST_SNAPSHOT_PROBES + GUEST_RELAY + GUEST_SNAPSHOT_MAIN)
            bootcmd.extend(["serial-relay", nonce])
        elif loopback_banner:
            bootcmd.append("loopback-banner")
        user_data["bootcmd"] = [bootcmd]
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


def ssh_arguments(port, *, readiness=False, boot_probe=False):
    serial = isinstance(port, SerialEndpoint)
    require(not boot_probe or serial and readiness, "serial master admission requires a boot probe")
    if serial:
        require(type(port.qemu_pid) is int and port.qemu_pid > 1, "invalid serial guest process")
        require(port.control_path in (SERIAL_BEFORE_BOOT, SERIAL_AFTER_BOOT, SERIAL_ISOLATION_BOOT, SERIAL_INSTALL_BOOT),
                "invalid serial boot control socket")
    proxy = "/usr/bin/false" if serial else "none"
    if boot_probe:
        proxy = f"/usr/bin/python3 -I -B serial-ssh-proxy.py {port.qemu_pid}"
    args = ["ssh", "-F", "/dev/null", "-T", "-p", str(port.host_key_port if serial else port), "-i", "client-key",
            "-o", "UserKnownHostsFile=known-hosts", "-o", "GlobalKnownHostsFile=/dev/null",
            "-o", "StrictHostKeyChecking=yes", "-o", "HostKeyAlgorithms=ssh-ed25519", "-o", "UpdateHostKeys=no",
            "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes",
            "-o", f"ProxyCommand={proxy}", "-o", "ProxyJump=none", "-o", "ClearAllForwardings=yes",
            "-o", "ForwardAgent=no", "-o", "ControlMaster=auto" if boot_probe else "ControlMaster=no"]
    args += ["-o", "ConnectTimeout=12" if readiness or serial else "ConnectTimeout=4"]
    if serial:
        # Socket chardev stays alive across a guest reset. SSH keepalives bound
        # connection loss without resubmitting an already authenticated command.
        args += ["-S", port.control_path, "-o", "ProxyUseFdpass=yes" if boot_probe else "ProxyUseFdpass=no",
                 "-o", "ControlPersist=90s" if boot_probe else "ControlPersist=no",
                 "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2"]
        if boot_probe:
            # A daemonized OpenSSH master would otherwise retain the captured
            # stderr pipe when -v is set, even after the probe command exits.
            args += ["-E", port.control_path + ".log"]
    if readiness:
        args.append("-v")
    return args + ["root@127.0.0.1"]


APT_STATUS_MARKER = re.compile(rb"package fixture apt status: (-?[0-9]{1,3})")
AUTH_DIAGNOSTIC_MARKERS = (
    (re.compile(rb"package fixture auth status: ([1-5][0-9]{2})"), "auth HTTP status"),
    (re.compile(rb"package fixture auth elapsed ms: ([0-9]{1,7})"), "auth elapsed ms"),
    (re.compile(rb"package fixture auth transport: ((?:timeout|eof|tls|invalid-response|io|http) [0-9]{1,7})"), "auth transport"),
    (re.compile(rb"package fixture auth IPC: ((?:storage_busy|storage_canceled|storage_commit_unknown|storage_unavailable|"
                rb"storage_not_found|deadline_exceeded|canceled|domain_rejection|transport_timeout|ipc_queue_full) "
                rb"(?:active|deadline_exceeded|canceled))"), "auth IPC"),
    (re.compile(rb"package fixture bootstrap elapsed ms: ([0-9]{1,7})"), "bootstrap elapsed ms"),
)
APT_ERROR_MARKER = re.compile(rb"package fixture apt error: ([A-Za-z0-9 .,:;()!?=+_%\-\[\]]{1,160})")
RESTORE_PREFLIGHT_MARKER = re.compile(
    rb"package fixture restore preflight: ((?:RESTORE_[A-Z_]{1,48}|STORAGE_COMMIT_UNKNOWN|OVSDB_NOT_OBSERVED|"
    rb"OVSDB_RECONCILIATION_EVIDENCE_UNAVAILABLE|RECONCILIATION_EVIDENCE_CHANGED) [a-z_]{1,32})"
)


def guest_failure(action, stderr, *, transport_timeout=False, exit_status=None):
    stderr = stderr or b""
    tail = stderr[-(16 << 10):]
    if len(tail) < len(stderr):
        tail = tail.partition(b"\n")[2]
    lines = list(reversed(tail.rpartition(b"\n")[0].split(b"\n")))
    markers = GUEST_STAGE_MARKERS
    if action == "prepare-restore-isolation":
        markers = markers | MANAGED_TLS_STAGE_MARKERS
    stage = next((markers[line] for line in lines if line in markers), "unreported")
    detail = f"last stage: {stage}"
    if transport_timeout:
        detail += ", deadline: host-ssh-command"
    if action in {"upload-input", "exercise"}:
        if exit_status is not None:
            detail += f", exit: {exit_status}"
        phase = ssh_readiness_phase(stderr)
        if phase >= 0:
            detail += ", ssh-progress: " + SSH_READINESS_PHASES[phase][0]
    if action == "exercise" and stage.startswith(("prior-app-login-", "prior-app-elevation-", "prior-app-token-")):
        for pattern, label in AUTH_DIAGNOSTIC_MARKERS:
            value = next((match[1] for line in lines if (match := pattern.fullmatch(line))), None)
            if value is not None:
                detail += f", {label}: {value.decode('ascii')}"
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
    if action in {"prepare-restore-isolation", "verify-restore-isolation", "prepare-restore-install", "verify-restore-install"}:
        failure = next((match[1] for line in lines if (match := RESTORE_PREFLIGHT_MARKER.fullmatch(line))), None)
        if failure is not None:
            detail += f", preflight: {failure.decode('ascii')}"
    return f"guest action {action} failed ({detail})"


def guest(work, port, args, *, action=None, timeout=30, stdin=None, check=True, readiness=False, boot_probe=False):
    require(action is None or action in GUEST_ACTIONS, "invalid guest action")
    if boot_probe:
        require(action is None and not check and stdin is None and args[1:5] == ["-I", "-B", "-c", GUEST_PROBE],
                "SSH master admission is restricted to the read-only boot probe")
    try:
        result = command(ssh_arguments(port, readiness=readiness, boot_probe=boot_probe) + [shlex.join(args)],
                         work, timeout=timeout, stdin=stdin, check=False)
    except (OSError, subprocess.TimeoutExpired) as error:
        if not check and action is None:
            raise
        transport_timeout = action in {"exercise", "upload-input"} and isinstance(error, subprocess.TimeoutExpired)
        raise RuntimeError(guest_failure(action or "remote-command", getattr(error, "stderr", None),
                                         transport_timeout=transport_timeout)) from None
    finally:
        if boot_probe:
            # Failed fresh handshakes may have disconnected the relay.
            time.sleep(0.75)
    if check and result.returncode != 0:
        raise RuntimeError(guest_failure(action or "remote-command", result.stderr, exit_status=result.returncode))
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


def serial_master_control(work, endpoint, operation, timeout=3):
    require(operation in ("check", "exit"), "invalid serial master control operation")
    if timeout <= 0 or not os.path.lexists(work / endpoint.control_path):
        return False
    args = ssh_arguments(endpoint)
    try:
        result = command(args[:-1] + ["-O", operation, args[-1]], work, timeout=timeout, check=False)
    except (OSError, subprocess.TimeoutExpired):
        return False
    return result.returncode == 0


@contextmanager
def boot_endpoint(work, port, *, control_path=SERIAL_BEFORE_BOOT):
    if not isinstance(port, SerialEndpoint):
        yield port
        return
    endpoint = SerialEndpoint(port.host_key_port, port.qemu_pid, control_path)
    require(not os.path.lexists(work / endpoint.control_path), "serial control socket already exists")
    try:
        yield endpoint
    finally:
        serial_master_control(work, endpoint, "exit")
        time.sleep(0.75)


def serial_readiness_stderr(work, endpoint, stderr):
    if not isinstance(endpoint, SerialEndpoint):
        return stderr
    # Keep only bounded diagnostic tails; the file never becomes an artifact.
    log = bounded_log_tail(work / (endpoint.control_path + ".log")) or b""
    return log + b"\n" + (stderr or b"")[-QEMU_LOG_TAIL:]


def wait_guest(vm, work, port, args, nonce, previous=None, *, require_package_fixture=True):
    deadline = time.monotonic() + args.boot_timeout
    trace = trace_ssh_readiness(args)
    serial = isinstance(port, SerialEndpoint)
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
            mode = "with-fixture" if previous and require_package_fixture else "fresh-guest"
            probe = [args.guest_python, "-I", "-B", "-c", GUEST_PROBE, nonce, mode]
            attempt = min(NOBLE_ARM64_PROBE_SECONDS, deadline - time.monotonic()) if trace else 10
            if attempt <= 0:
                break
            result = guest(work, port, probe, timeout=attempt, check=False, readiness=trace, boot_probe=serial)
        except subprocess.TimeoutExpired as error:
            stderr = serial_readiness_stderr(work, port, error.stderr)
            observed.add(readiness_category(stderr, "ssh-or-probe-timeout"))
        else:
            stderr = serial_readiness_stderr(work, port, result.stderr)
            if result.returncode == 0:
                info = json.loads(result.stdout)
                if not check_guest(info, nonce, args.arch, args.distribution, args.release, previous):
                    observed.add("previous-boot-still-active")
                elif not serial or serial_master_control(work, port, "check", min(3, deadline - time.monotonic())):
                    return info
                else:
                    observed.add("serial-master-unavailable")
            else:
                fallback = "ssh-unclassified" if result.returncode == 255 else "probe-before-marker"
                observed.add(readiness_category(stderr, fallback))
        if trace:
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
        vm = subprocess.Popen(vm_args, cwd=work, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=log, umask=0o077,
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
    serial = isinstance(port, SerialEndpoint)
    timeout = 360 if serial and source.stat().st_size >= 1 << 20 else 180
    with source.open("rb") as stream:
        try:
            guest(work, port, [interpreter, "-I", "-B", "-c", GUEST_PUT, target, checksum, str(maximum)],
                  action="upload-input", stdin=stream, timeout=timeout, readiness=serial)
        except RuntimeError as error:
            if target.startswith(GUEST_ROOT + "/launcher/"):
                role = "fixture-code"
            elif target.startswith(GUEST_ROOT + "/artifacts/prior."):
                role = "prior-package"
            elif target.startswith(GUEST_ROOT + "/artifacts/candidate."):
                role = "candidate-package"
            else:
                role = "fixture-assets"
            raise RuntimeError(f"{error} (input role: {role})") from None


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


def stage_offline_ovs(work, port, args, nonce, before, packages, *, inputs_staged=False):
    interpreter = args.guest_python
    if not inputs_staged:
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


def guide_input(name):
    return REPO / "docs/implementation" / name


def reviewed_guide_digests(args):
    fresh = getattr(args, "operator_guide_fresh_install", False)
    rehearsal = getattr(args, "operator_guide_rehearsal", False)
    managed_tls = getattr(args, "operator_guide_managed_tls", False)
    require(not managed_tls or rehearsal and not fresh, "managed TLS requires the guided retained-OVS restoration")
    if not fresh and not rehearsal:
        return {}
    from guide_rehearsal import GUIDES, MAX_GUIDE, OPERATOR_GUIDE

    require((args.distribution, args.release, args.arch, args.format) == ("ubuntu", "24.04", "amd64", "deb") and
            not args.virtio_serial_ssh and not args.readonly_inputs, "operator guide rehearsal requires Noble amd64 DEB")
    require(not fresh or not (args.verify_post_upgrade_recovery or args.verify_restore_isolation or args.verify_restore_install),
            "fresh candidate requires an independent boot without upgrade or restore")
    require(not fresh or args.offline_ovs_debs is not None and HASH.fullmatch(args.offline_ovs_debs_sha256 or ""),
            "fresh candidate requires reviewed offline Ubuntu OVS inputs")
    require(fresh or args.verify_restore_isolation and args.verify_restore_install,
            "operator guide preparation requires the restore trial")
    names = (OPERATOR_GUIDE,) if fresh else GUIDES
    if managed_tls:
        from guide_restore import TLS_GUIDE

        names = (*names, TLS_GUIDE)
    digests = {}
    for name in names:
        path = guide_input(name)
        require(0 < path.stat().st_size <= MAX_GUIDE, "invalid checked-out operator guide size")
        digests[name] = hashlib.sha256(path.read_bytes()).hexdigest()
    return digests


def prepare_package_guest(work, port, args, nonce, before, *, readonly_rows=None, guide_digests=None):
    interpreter = args.guest_python
    guest(work, port, [interpreter, "-I", "-B", "-c", GUEST_PREPARE, nonce, before["machine_id"], before["boot_id"]],
          action="prepare")
    if readonly_rows is not None:
        script = Path(__file__).with_name("qemu_readonly_inputs.py").read_text(encoding="ascii")
        result = guest(work, port, [interpreter, "-I", "-B", "-c", script, nonce, before["machine_id"], before["boot_id"],
                                    args.format, json.dumps(readonly_rows, separators=(",", ":"))],
                       action="readonly-inputs", timeout=360)
        require(json.loads(result.stdout) == {"readonly_inputs_verified": len(readonly_rows)},
                "read-only guest input proof differs")
        return
    upload(work, port, interpreter, REPO / "tests/packaging/lifecycle_vm.py", GUEST_HARNESS, 1 << 20)
    upload(work, port, interpreter, REPO / "tests/packaging/guest_os_release.py",
           GUEST_ROOT + "/launcher/tests/packaging/guest_os_release.py", 1 << 20)
    upload(work, port, interpreter, REPO / "packaging/build_artifacts.py", GUEST_ROOT + "/launcher/packaging/build_artifacts.py", 1 << 20)
    upload(work, port, interpreter, REPO / "tests/packaging/provision_dummy_ovs.py", GUEST_OVS, 1 << 20)
    if guide_digests:
        from guide_rehearsal import BACKUP_GUIDE, MAX_GUIDE

        script_directory = GUEST_ROOT + "/launcher/tests/packaging/"
        upload(work, port, interpreter, REPO / "tests/packaging/guide_rehearsal.py",
               script_directory + "guide_rehearsal.py", 1 << 20)
        for name, digest in guide_digests.items():
            upload(work, port, interpreter, guide_input(name), script_directory + name, MAX_GUIDE, digest)
        if BACKUP_GUIDE in guide_digests:
            upload(work, port, interpreter, REPO / "tests/packaging/guide_restore.py",
                   script_directory + "guide_restore.py", 1 << 20)


def exercise(work, port, args, nonce, before, offline_ovs=None, *, readonly_rows=None, guide_digests=None):
    prepare_package_guest(work, port, args, nonce, before, readonly_rows=readonly_rows, guide_digests=guide_digests)
    staged = readonly_rows is not None
    if offline_ovs:
        stage_offline_ovs(work, port, args, nonce, before, offline_ovs, inputs_staged=staged)
    start_package_fixture(work, port, args.guest_python, nonce)
    return exercise_installed_packages(work, port, args, nonce, before, inputs_staged=staged, guide_digests=guide_digests)


def fresh_candidate_trial(work, port, args, nonce, before, offline_ovs, guide_digests):
    from guide_rehearsal import (
        FRESH_INITIALIZATION_PHASE, OPERATOR_GUIDE, UUID4, accept_evidence, accept_fresh_support_evidence, accept_fresh_token_evidence,
    )

    prepare_package_guest(work, port, args, nonce, before, guide_digests=guide_digests)
    if offline_ovs:
        stage_offline_ovs(work, port, args, nonce, before, offline_ovs)
    start_package_fixture(work, port, args.guest_python, nonce)
    candidate = GUEST_ROOT + "/artifacts/candidate.deb"
    upload(work, port, args.guest_python, work / "candidate", candidate, MAX_PACKAGE, args.candidate_sha256)
    checksum = guide_digests[OPERATOR_GUIDE]
    operation = [
        "env", "OVS_WEBUI_PACKAGE_VM=1", args.guest_python, "-I", "-B", GUEST_HARNESS, "candidate-fresh-install",
        "--nonce", nonce, "--candidate", candidate, "--candidate-sha256", args.candidate_sha256, "--operator-guide-sha256", checksum,
    ]
    report = json.loads(guest(work, port, operation, action="candidate-fresh-install", timeout=420).stdout)
    package = report["candidate"]
    fixed = {"format": "deb", "package_absent_before_install": True, "tls_verified": True, "healthz": 200,
             "readyz": 200, "runtime": 200, "local_login": 201, "current_session": 200}
    required = {*fixed, "host", "boot_id", "candidate", "candidate_initialization", "candidate_scoped_token",
                "candidate_about", "candidate_support_bundle", "current_inventory", "ovs_version", "ovs_config_sha256", "forwarding_samples"}
    require(set(report) == required and all(report[key] == value for key, value in fixed.items()) and
            report["boot_id"] == before["boot_id"] and all(report["host"][key] == before[key] for key in ("arch", "distribution", "release")) and
            package["sha256"] == args.candidate_sha256 and report["forwarding_samples"] > 0 and
            HASH.fullmatch(report["ovs_config_sha256"]) and re.fullmatch(r"ovs-vswitchd \(Open vSwitch\) [0-9A-Za-z.+-]{1,48}", report["ovs_version"]),
            "fresh candidate evidence does not match the reviewed disposable guest and package")
    require(report["candidate_about"] == {
        "version": package["version"], "source_revision": package["commit"], "authority": "matched-ipc-build",
        "authenticated_status": 200, "anonymous_status": 401, "public_runtime_omits_build": True,
    } and report["candidate_about"]["public_runtime_omits_build"] is True,
            "fresh candidate About evidence differs from the installed package and authorization")
    topology = report["current_inventory"]
    expected_topology = {"source": "ovsdb", "freshness": "fresh", "bridges": 1, "ports": 3, "interfaces": 3}
    require(set(topology) == {*expected_topology, "instance_generation", "ovsdb_root"} and
            all(topology[key] == value for key, value in expected_topology.items()) and
            re.fullmatch(UUID4, topology["instance_generation"]) and re.fullmatch(UUID4, topology["ovsdb_root"]),
            "fresh candidate inventory evidence differs")
    accept_evidence(FRESH_INITIALIZATION_PHASE, checksum, package, report["candidate_initialization"])
    accept_fresh_token_evidence(checksum, package, report["candidate_scoped_token"])
    accept_fresh_support_evidence(checksum, package, report["candidate_support_bundle"])
    return report


def start_package_fixture(work, port, interpreter, nonce):
    guest(work, port, ["env", "OVS_WEBUI_PACKAGE_VM=1", interpreter, "-I", "-B", GUEST_OVS, "install", "--nonce", nonce],
          action="start-ovs-fixture", timeout=110)


def exercise_installed_packages(work, port, args, nonce, before, *, schema_checker_sha256=None, inputs_staged=False,
                                guide_digests=None):
    interpreter = args.guest_python
    prior = GUEST_ROOT + "/artifacts/prior." + args.format
    candidate = GUEST_ROOT + "/artifacts/candidate." + args.format
    if not inputs_staged:
        upload(work, port, interpreter, work / "prior", prior, MAX_PACKAGE, args.prior_sha256)
        upload(work, port, interpreter, work / "candidate", candidate, MAX_PACKAGE, args.candidate_sha256)
    prefix = ["env", "OVS_WEBUI_PACKAGE_VM=1", interpreter, "-I", "-B", GUEST_HARNESS]
    operation = prefix + ["exercise", "--nonce", nonce, "--format", args.format, "--prior", prior,
                          "--prior-sha256", args.prior_sha256, "--candidate", candidate, "--candidate-sha256", args.candidate_sha256]
    if args.verify_post_upgrade_recovery:
        operation.append("--verify-post-upgrade-recovery")
    if getattr(args, "verify_restore_install", False):
        operation.append("--verify-restore-install")
    if guide_digests:
        from guide_rehearsal import OPERATOR_GUIDE

        operation.extend(("--operator-guide-sha256", guide_digests[OPERATOR_GUIDE]))
    if schema_checker_sha256 is not None:
        require(args.distribution == "almalinux" and HASH.fullmatch(schema_checker_sha256), "unreviewed guest SQLite checker")
        operation.extend(("--sqlite-checker-sha256", schema_checker_sha256))
    report = json.loads(guest(work, port, operation, action="exercise", timeout=900).stdout)
    require(report.get("boot_id_before") == before["boot_id"], "exercise boot evidence differs")
    verify_upgrade_recovery_report(args, report)
    reboot_guest(work, port)
    return prefix


def reboot_guest(work, port):
    timeout = 30 if isinstance(port, SerialEndpoint) else 15
    reboot = guest(work, port, ["systemctl", "--no-block", "reboot"], action="reboot", timeout=timeout, check=False)
    if reboot.returncode not in (0, 255):
        raise RuntimeError(guest_failure("reboot", reboot.stderr))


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


def accept_restore_isolation(report, first, second, third):
    require(len({first["boot_id"], second["boot_id"], third["boot_id"]}) == 3 and report == {
        "before_boot_id": second["boot_id"], "after_boot_id": third["boot_id"], "persistent_masks": True,
        "pending_marker_preserved": True, "closed_database_pair_preserved": True, "ovs_forwarding": True,
    } and all(report[key] is True for key in ("persistent_masks", "pending_marker_preserved",
                                            "closed_database_pair_preserved", "ovs_forwarding")),
        "restore service isolation or independent boot evidence differs")
    return report


def accept_restore_custody(report):
    required = {"ownership_survived_reboot", "web_access_denied_while_held", "original_metadata_restored",
                "lease_conflict_refused_before_pending", "release_retry_verified"}
    require(report.keys() == required and all(value is True for value in report.values()), "restore custody reboot proof differs")
    return report


def accept_restore_install(report, before, after, isolated, resumed):
    flags = {
        "mixed_pair_survived_reboot", "mixed_pair_abort_restored_original", "installed_pair_matches_review",
        "lost_advance_report_recovered", "install_retry_verified", "original_directory_metadata_restored", "old_browser_session_revoked",
        "old_api_token_revoked", "operator_authenticated_with_restored_pair", "fresh_confdb_same_names_new_identities",
    }
    require(report.keys() == flags | {"before_boot_id", "after_boot_id", "retained", "fresh"} and
            all(report[key] is True for key in flags), "incomplete installed pair evidence")
    boots = [entry["boot_id"] for entry in (before, after, isolated, resumed)]
    require(all(BOOT.fullmatch(boot) for boot in boots) and len(set(boots)) == 4 and
            [report["before_boot_id"], report["after_boot_id"]] == boots[2:], "missing independent mixed-pair reboot")
    for scope in ("retained", "fresh"):
        evidence = report[scope]
        require(evidence.keys() == {"previous_generation", "generation", "ovsdb_root", "review_sha256", "forwarding_verified",
                                   "wrong_review_refused"} and
                all(BOOT.fullmatch(evidence[key]) for key in ("previous_generation", "generation", "ovsdb_root")) and
                HASH.fullmatch(evidence["review_sha256"]) and evidence["forwarding_verified"] is True and
                evidence["wrong_review_refused"] is True, f"missing reconciliation evidence for {scope} conf.db")
    retained, fresh = report["retained"], report["fresh"]
    require(retained["previous_generation"] == fresh["previous_generation"] and
            len({retained["previous_generation"], retained["generation"], fresh["generation"]}) == 3 and
            retained["ovsdb_root"] != fresh["ovsdb_root"] and retained["review_sha256"] != fresh["review_sha256"],
            "the two reconciliations must prove distinct OVS identities and fresh generations")
    return report


def qualification(args):
    guide_digests = reviewed_guide_digests(args)
    managed_tls = getattr(args, "operator_guide_managed_tls", False)
    with tempfile.TemporaryDirectory(prefix="ovs-package-qemu-") as tmp:
        work = Path(tmp).resolve()
        require(work.stat().st_mode & 0o077 == 0, "work directory is not private")
        nonce = secrets.token_hex(16)
        serial_ssh = getattr(args, "virtio_serial_ssh", False)
        require(not serial_ssh or trace_ssh_readiness(args), "serial SSH requires Ubuntu 24.04 arm64")
        readonly_inputs = getattr(args, "readonly_inputs", False)
        require(not readonly_inputs or (serial_ssh and args.offline_ovs_debs is not None),
                "read-only package inputs require reviewed Ubuntu arm64 serial SSH")
        if serial_ssh:
            from qemu_serial_ssh import HOST_KEY_PORT, SOCKET_NAME

            port = HOST_KEY_PORT
            require(not os.path.lexists(work / SOCKET_NAME), "private serial socket already exists")
            proxy = Path(__file__).with_name("qemu_serial_ssh.py").read_bytes()
            with (work / "serial-ssh-proxy.py").open("xb") as output:
                output.write(proxy)
        else:
            with socket.socket() as listener:
                listener.bind(("127.0.0.1", 0))
                port = listener.getsockname()[1]
        # If another process claims the port before QEMU binds it, the fresh
        # pinned host key prevents the driver from sending files to that process.
        offline_ovs = prepare_offline_inputs(work, args)
        copy_verified(args.image, work / "base.raw", args.image_sha256, MAX_DISK, sparse=True)
        (work / "base.raw").chmod(0o400)
        packages = [("prior", args.prior, args.prior_sha256), ("candidate", args.candidate, args.candidate_sha256)]
        if getattr(args, "operator_guide_fresh_install", False):
            packages = packages[1:]
        for name, path, checksum in packages:
            copy_verified(path, work / name, checksum, MAX_PACKAGE)
        if args.firmware_code:
            copy_verified(args.firmware_code, work / "firmware-code.fd", args.firmware_code_sha256, MAX_FIRMWARE)
            copy_verified(args.firmware_vars, work / "firmware-vars.fd", args.firmware_vars_sha256, MAX_FIRMWARE)
        command(["qemu-img", "create", "-f", "qcow2", "-F", "raw", "-b", "base.raw", "overlay.qcow2"], work)
        make_seed(work, nonce, port, package_network=True, loopback_banner=trace_ssh_readiness(args),
                  serial_ssh=serial_ssh)
        qemu = qemu_arguments(args.arch, port, bool(args.firmware_code), distribution=args.distribution, serial_ssh=serial_ssh)
        readonly_rows = None
        if readonly_inputs:
            import qemu_readonly_inputs as media

            readonly_rows = media.build(work, REPO, args.format, args.prior_sha256, args.candidate_sha256,
                                        args.offline_ovs_debs_sha256, offline_ovs)
            qemu.extend(media.qemu_args())
        with launched(qemu, work) as vm:
            if serial_ssh:
                port = SerialEndpoint(port, vm.pid)
            with boot_endpoint(work, port) as first:
                before = wait_guest(vm, work, first, args, nonce)
                if getattr(args, "operator_guide_fresh_install", False):
                    return {"image_sha256": args.image_sha256,
                            "offline_ovs_debs_sha256": args.offline_ovs_debs_sha256,
                            "operator_guide_fresh_install": fresh_candidate_trial(work, first, args, nonce, before, offline_ovs, guide_digests)}
                prefix = exercise(work, first, args, nonce, before, offline_ovs, readonly_rows=readonly_rows,
                                  guide_digests=guide_digests)
            with boot_endpoint(work, port, control_path=SERIAL_AFTER_BOOT) as second:
                after = wait_guest(vm, work, second, args, nonce, before)
                result = guest(work, second, prefix + ["verify-reboot", "--nonce", nonce], action="verify-reboot", timeout=300)
                reboot_report = json.loads(result.stdout)
                report = accept_report(args, before, after, reboot_report)
                if guide_digests:
                    from guide_rehearsal import INITIALIZATION_PHASE, OPERATOR_GUIDE, accept_evidence

                    report["operator_guide_preparation"] = {
                        "initialization": accept_evidence(INITIALIZATION_PHASE, guide_digests[OPERATOR_GUIDE],
                                                          reboot_report["prior"], reboot_report["operator_guide_initialization"]),
                    }
                if args.verify_restore_isolation:
                    isolation = prefix + ["prepare-restore-isolation", "--nonce", nonce]
                    if managed_tls:
                        from guide_restore import TLS_GUIDE

                        isolation.extend(("--operator-guide-tls-sha256", guide_digests[TLS_GUIDE]))
                    guest(work, second, isolation, action="prepare-restore-isolation", timeout=270 if managed_tls else 210)
                    reboot_guest(work, second)
            if args.verify_restore_isolation:
                with boot_endpoint(work, port, control_path=SERIAL_ISOLATION_BOOT) as third:
                    isolated = wait_guest(vm, work, third, args, nonce, after)
                    result = guest(work, third, prefix + ["verify-restore-isolation", "--nonce", nonce],
                                   action="verify-restore-isolation", timeout=210)
                    witness = json.loads(result.stdout)
                    require(witness.keys() == {"isolation", "custody"}, "incomplete restore reboot trial")
                    report["restore_isolation"] = accept_restore_isolation(witness["isolation"], before, after, isolated)
                    report["restore_custody"] = accept_restore_custody(witness["custody"])
                    if getattr(args, "verify_restore_install", False):
                        preparation = prefix + ["prepare-restore-install", "--nonce", nonce]
                        if guide_digests:
                            from guide_rehearsal import BACKUP_GUIDE, PREPARATION_PHASE

                            preparation.extend(("--operator-guide-sha256", guide_digests[BACKUP_GUIDE]))
                        result = guest(work, third, preparation, action="prepare-restore-install", timeout=420)
                        if guide_digests:
                            report["operator_guide_preparation"]["sealed_restore"] = accept_evidence(
                                PREPARATION_PHASE, guide_digests[BACKUP_GUIDE], reboot_report["candidate"], json.loads(result.stdout),
                            )
                        reboot_guest(work, third)
                if getattr(args, "verify_restore_install", False):
                    with boot_endpoint(work, port, control_path=SERIAL_INSTALL_BOOT) as fourth:
                        resumed = wait_guest(vm, work, fourth, args, nonce, isolated)
                        verification = prefix + ["verify-restore-install", "--nonce", nonce]
                        if guide_digests:
                            verification.extend(("--operator-guide-sha256", guide_digests[BACKUP_GUIDE]))
                        result = guest(work, fourth, verification, action="verify-restore-install", timeout=560)
                    restoration = json.loads(result.stdout)
                    if guide_digests:
                        from guide_restore import accept_restoration

                        report["operator_guide_restoration"] = accept_restoration(
                            guide_digests[BACKUP_GUIDE], reboot_report["candidate"], restoration.pop("operator_guide_restoration"),
                            managed_tls=managed_tls,
                        )
                    if managed_tls:
                        from guide_restore import accept_managed_tls

                        report["operator_guide_managed_tls"] = accept_managed_tls(
                            guide_digests[TLS_GUIDE], reboot_report["candidate"], restoration.pop("operator_guide_managed_tls"),
                        )
                    report["restore_install"] = accept_restore_install(restoration, before, after, isolated, resumed)
            if offline_ovs:
                report[f"{args.distribution}_ovs_debs_sha256"] = args.offline_ovs_debs_sha256
            if serial_ssh:
                report["ssh_transport"] = "qemu-virtio-serial"
                report["ssh_session"] = "per-boot-control"
            if readonly_rows is not None:
                report["input_transport"] = "qemu-readonly-block"
                report["readonly_inputs_verified"] = len(readonly_rows)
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
    parser.add_argument("--boot-timeout", type=int, default=300, help="limit in seconds for each boot (60-900)")
    parser.add_argument("--virtio-serial-ssh", action="store_true", help="opt in to private Ubuntu 24.04 arm64 serial SSH")
    parser.add_argument("--readonly-inputs", action="store_true", help="use a read-only block for reviewed serial SSH pilot inputs")
    parser.add_argument("--verify-post-upgrade-recovery", action="store_true", help="exercise worker loss after a native Deb upgrade commits")
    parser.add_argument("--verify-restore-isolation", action="store_true", help="check persistent restore isolation after an additional Ubuntu DEB boot")
    parser.add_argument("--verify-restore-install", action="store_true", help="resume an actual in-place restore across a fourth Ubuntu DEB boot")
    guide = parser.add_mutually_exclusive_group()
    guide.add_argument("--operator-guide-rehearsal", action="store_true", help="execute reviewed guide commands in the Noble amd64 DEB restore trial")
    guide.add_argument("--operator-guide-fresh-install", action="store_true", help="rehearse guide initialization in an independent clean Noble amd64 DEB guest")
    parser.add_argument("--operator-guide-managed-tls", action="store_true", help="use managed TLS in the guided retained-OVS restore trial")
    parser.add_argument("--offline-ovs-debs", "--ubuntu-ovs-debs", type=Path,
                        help="reviewed Ubuntu 24.04 or Debian 13 OVS DEB manifest next to its exact packages")
    parser.add_argument("--offline-ovs-debs-sha256", "--ubuntu-ovs-debs-sha256",
                        help="independently reviewed SHA-256 of the offline OVS manifest")
    args = parser.parse_args()
    require(sys.platform == "linux" and os.geteuid() != 0, "run the launcher as an unprivileged Linux host user")
    require(release_supported(args.distribution, args.release, args.format), "unsupported distribution/release/format cell")
    require(not args.verify_post_upgrade_recovery or args.format == "deb", "post-upgrade recovery currently requires a native Deb cell")
    require(not args.verify_restore_isolation or (args.distribution, args.format) == ("ubuntu", "deb"),
            "restore isolation currently requires the Ubuntu DEB cell")
    require(not args.verify_restore_install or args.verify_restore_isolation, "restore installation requires the Ubuntu DEB isolation trial")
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
