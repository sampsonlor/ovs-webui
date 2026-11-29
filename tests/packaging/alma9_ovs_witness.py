"""Validate two observed boots of the isolated AlmaLinux native OVS fixture."""

from dataclasses import dataclass
import re

import alma9_asset_verify as assets


SCOPE = "alma9-native-ovs-enforcing"
RELEASE = "9.9"
PACKAGE = "3.3.4-107.el9"
STATE = "/var/lib/ovs-webui-package-ci/ovs"
RUN = "/run/ovs-webui-package-ci/ovs"
DATABASE = STATE + "/conf.db"
SOCKETS = tuple(RUN + "/" + name for name in ("db.sock", "db.ctl", "switch.ctl", "ci-pkg.mgmt"))
DAEMONS = {"ovsdb-server": DATABASE, "ovs-vswitchd": "unix:" + SOCKETS[0]}
ID = re.compile(r"[a-f0-9]{32}")
BOOT_ID = re.compile(r"[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}")

Identity = tuple[int, int]


@dataclass(frozen=True)
class FileWitness:
    path: str
    kind: str
    identity: Identity
    uid: int
    gid: int
    mode: int
    selinux_type: str


@dataclass(frozen=True)
class ProcessIdentity:
    pid: int
    start_ticks: int
    executable_id: Identity
    netns: Identity
    selinux_type: str
    binding: str


@dataclass(frozen=True)
class ProcessWitness:
    before: ProcessIdentity
    after: ProcessIdentity
    executable: FileWitness
    sha256: str


@dataclass(frozen=True)
class BootWitness:
    architecture: str
    native_machine: str
    distribution: str
    release: str
    image_sha256: str
    fixture_nonce: str
    machine_id: str
    boot_id: str
    hostname: str
    userspace_enforcement: str
    kernel_enforcement: int
    ovs_package: str
    ovs_rpm_sha256: str
    policy_rpm_sha256: str
    guest_netns: Identity
    fixture_netns: Identity
    runtime_fstype: str
    state_directory: FileWitness
    runtime_directory: FileWitness
    database: FileWitness
    sockets: tuple[FileWitness, ...]
    processes: dict[str, ProcessWitness]
    configuration_sha256: str
    forwarding_boot_id: str


def valid_identity(identity):
    if not isinstance(identity, tuple) or len(identity) != 2:
        return False
    device, inode = identity
    return type(device) is int and device >= 0 and type(inode) is int and inode > 0


def require_file(file, path, kind, label, mode=None):
    assets.require(file.path == path and file.kind == kind and valid_identity(file.identity) and
                   type(file.uid) is int and type(file.gid) is int and file.uid == file.gid == 0 and
                   type(file.mode) is int and 0 <= file.mode <= 0o777 and not file.mode & 0o022 and
                   (mode is None or file.mode == mode) and file.selinux_type == label,
                   f"unverified fixture {kind} or label at {path}")


def verify_boot(witness, executable_hashes):
    arch = witness.architecture
    assets.require(arch in assets.NATIVE_ARCH and witness.native_machine == assets.NATIVE_ARCH[arch] and
                   (witness.distribution, witness.release, witness.image_sha256) == ("almalinux", RELEASE, assets.IMAGE_SHA256[arch]) and
                   (witness.ovs_package, witness.ovs_rpm_sha256, witness.policy_rpm_sha256) ==
                   (PACKAGE, assets.OVS_SHA256[arch], assets.POLICY_SHA256), "wrong reviewed AlmaLinux image or OVS packages")
    assets.require(set(executable_hashes) == set(DAEMONS) and all(assets.SHA256.fullmatch(value) for value in executable_hashes.values()),
                   "reviewed native daemon digests unavailable")
    assets.require(ID.fullmatch(witness.fixture_nonce) and ID.fullmatch(witness.machine_id) and witness.machine_id != "0" * 32 and
                   witness.hostname == "ovs-webui-package-ci-" + witness.fixture_nonce[:8] and BOOT_ID.fullmatch(witness.boot_id) and
                   witness.boot_id != "00000000-0000-0000-0000-000000000000", "unverified disposable guest boot")
    assets.require(witness.userspace_enforcement == "Enforcing" and type(witness.kernel_enforcement) is int and
                   witness.kernel_enforcement == 1, "SELinux Enforcing is unverified")
    assets.require(valid_identity(witness.guest_netns) and valid_identity(witness.fixture_netns) and
                   witness.fixture_netns != witness.guest_netns, "OVS fixture network namespace is not private")
    require_file(witness.state_directory, STATE, "directory", "openvswitch_rw_t", 0o700)
    require_file(witness.runtime_directory, RUN, "directory", "openvswitch_var_run_t", 0o700)
    require_file(witness.database, DATABASE, "file", "openvswitch_rw_t", 0o600)
    assets.require(witness.runtime_fstype == "tmpfs" and witness.forwarding_boot_id == witness.boot_id and
                   assets.SHA256.fullmatch(witness.configuration_sha256), "missing boot-bound runtime and forwarding evidence")
    sockets = {socket.path: socket for socket in witness.sockets}
    assets.require(len(sockets) == len(witness.sockets) and set(sockets) == set(SOCKETS) and
                   len({socket.identity for socket in sockets.values()}) == len(SOCKETS), "incomplete distinct private socket set")
    for path, socket in sockets.items():
        require_file(socket, path, "socket", "openvswitch_var_run_t")
    assets.require(set(witness.processes) == set(DAEMONS) and len({process.before.pid for process in witness.processes.values()}) == 2,
                   "both native OVS processes must be identified")
    for name, process in witness.processes.items():
        require_file(process.executable, "/usr/sbin/" + name, "file", "openvswitch_exec_t")
        pid = process.before
        assets.require(process.before == process.after and type(pid.pid) is int and pid.pid > 1 and
                       type(pid.start_ticks) is int and pid.start_ticks > 0 and pid.netns == witness.fixture_netns and
                       pid.executable_id == process.executable.identity and process.executable.mode & 0o100 and
                       process.sha256 == executable_hashes[name] and
                       pid.selinux_type == "openvswitch_t" and pid.binding == DAEMONS[name],
                       f"unverified confined fixture process {name}")


def verify_reboot(before, after, executable_hashes):
    """Return compact fixture evidence after two independently qualified boots."""
    verify_boot(before, executable_hashes)
    verify_boot(after, executable_hashes)
    assets.require((before.machine_id, before.fixture_nonce, before.architecture, before.configuration_sha256) ==
                   (after.machine_id, after.fixture_nonce, after.architecture, after.configuration_sha256) and
                   before.boot_id != after.boot_id, "OVS fixture identity or configuration differs across reboot")
    # Runtime files reside on a fresh tmpfs and each forwarding witness binds
    # the sockets to its current boot. Device/inode numbers can be reused.
    return {"scope": SCOPE, "architecture": after.architecture, "image_sha256": after.image_sha256,
            "ovs_package": PACKAGE, "ovs_rpm_sha256": after.ovs_rpm_sha256, "policy_rpm_sha256": after.policy_rpm_sha256,
            "boot_id_before": before.boot_id, "boot_id_after": after.boot_id, "selinux": "Enforcing",
            "private_namespace_verified": True, "recreated_runtime_verified": True,
            "ovs_configuration_sha256": after.configuration_sha256}
