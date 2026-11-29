"""Read one boot of the confined native OVS fixture in the disposable Alma guest."""

from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import stat

import alma9_ovs_witness as witness
import lifecycle_vm as lifecycle
import provision_dummy_ovs as fixture
from guest_os_release import read_guest_os_release


MAX_EXECUTABLE = 32 << 20
MAX_MOUNTINFO = 256 << 10
UNIT_PROPERTIES = {"ActiveState": "active", "SubState": "running", "PrivateNetwork": "yes",
                   "PrivateTmp": "yes", "ProtectSystem": "strict", "ProtectHome": "yes", "DropInPaths": ""}
KIND_MATCHES = {"directory": stat.S_ISDIR, "file": stat.S_ISREG, "socket": stat.S_ISSOCK}
require = witness.assets.require


def identity(info):
    return info.st_dev, info.st_ino


def stable_file_stat(info):
    return (*identity(info), info.st_mode, info.st_uid, info.st_gid, info.st_nlink, info.st_size, info.st_mtime_ns, info.st_ctime_ns)


def read_bytes(path, limit, *, dir_fd=None):
    descriptor = os.open(path, os.O_RDONLY | os.O_CLOEXEC | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=dir_fd)
    with os.fdopen(descriptor, "rb") as stream:
        data = stream.read(limit + 1)
    require(0 < len(data) <= limit, "unexpected bounded fixture input size")
    return data


def selinux_type(blob):
    fields = blob.rstrip(b"\0\n").split(b":", 3)
    require(len(fields) == 4 and re.fullmatch(rb"[a-z0-9_]{1,64}_t", fields[2]), "unproved SELinux type")
    return fields[2].decode("ascii")


def file_witness(path, kind):
    path = Path(path)
    before = path.lstat()
    require(path.resolve(strict=True) == path and KIND_MATCHES[kind](before.st_mode), "wrong private fixture file type")
    label = selinux_type(os.getxattr(path, "security.selinux", follow_symlinks=False))
    require(stable_file_stat(before) == stable_file_stat(path.lstat()), "private fixture file changed during observation")
    return witness.FileWitness(str(path), kind, identity(before), before.st_uid, before.st_gid, stat.S_IMODE(before.st_mode), label)


@contextmanager
def proc_dir(pid):
    require(type(pid) is int and 1 < pid <= 4194304, "invalid fixture process ID")
    descriptor = os.open(f"/proc/{pid}", os.O_RDONLY | os.O_CLOEXEC | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        yield descriptor
    finally:
        os.close(descriptor)


def proc_stat(data, pid):
    prefix, separator, fields = data.rpartition(b")")
    fields = fields.split()
    require(separator and prefix.startswith(f"{pid} (".encode("ascii")) and len(fields) > 19 and
            fields[0] not in (b"Z", b"X", b"x") and fields[1].isdigit() and fields[19].isdigit() and int(fields[19]) > 0,
            "invalid or dead fixture process")
    return int(fields[1]), int(fields[19])


def proc_cgroup(descriptor, unit):
    expected = ("0::/system.slice/" + unit).encode("ascii")
    require(read_bytes("cgroup", 4096, dir_fd=descriptor).splitlines() == [expected], "process is outside the exact fixture unit")


def proc_argv(descriptor):
    raw = read_bytes("cmdline", 8192, dir_fd=descriptor)
    require(raw.endswith(b"\0"), "incomplete fixture process arguments")
    return tuple(raw[:-1].split(b"\0"))


def unit_identity(unit, *, anchor=False):
    path = fixture.UNIT_PATH.parent / unit
    expected = {**UNIT_PROPERTIES, "NoNewPrivileges": "yes" if anchor else "no", "FragmentPath": str(path),
                "ControlGroup": "/system.slice/" + unit}
    keys = (*expected, "MainPID", "InvocationID")
    raw = lifecycle.run("/usr/bin/systemctl", "show", "--all", "--no-pager", "--property=" + ",".join(keys), unit, timeout=8).stdout
    require(0 < len(raw) <= 8192, "invalid private unit status size")
    rows = [line.split("=", 1) for line in raw.decode("ascii").splitlines()]
    values = dict(rows)
    require(len(rows) == len(keys) and set(values) == set(keys) and all(values[k] == v for k, v in expected.items()) and
            re.fullmatch(r"[1-9][0-9]{0,6}", values["MainPID"]) and witness.ID.fullmatch(values["InvocationID"]) and
            values["InvocationID"] != "0" * 32 and fixture.regular(path, 0o644), "unverified active private OVS unit")
    return int(values["MainPID"]), values["InvocationID"]


def service_identity(nonce):
    unit = fixture.ALMA_ANCHOR_UNIT
    pid, invocation = unit_identity(unit, anchor=True)
    with proc_dir(pid) as descriptor:
        proc_cgroup(descriptor, unit)
        parent, ticks = proc_stat(read_bytes("stat", 4096, dir_fd=descriptor), pid)
        args = proc_argv(descriptor)
        interpreter = args[0].decode("ascii")
        expected = (interpreter, "-I", "-B", str(fixture.SCRIPT), "alma-anchor", "--nonce", nonce)
        require(parent == 1 and args == tuple(part.encode("ascii") for part in expected) and
                read_bytes(fixture.UNIT_PATH.parent / unit, 8192) == fixture.unit_text(interpreter, nonce, confined_alma=True).encode("ascii"),
                "active unit command or root-owned service file differs")
        namespace = identity(os.stat("ns/net", dir_fd=descriptor))
    return pid, ticks, invocation, namespace, interpreter


def native_service_identity(name, interpreter, nonce):
    unit = fixture.ALMA_UNITS[name]
    value = unit_identity(unit)
    require(read_bytes(fixture.UNIT_PATH.parent / unit, 8192) == fixture.alma_daemon_unit(name, interpreter, nonce).encode("ascii"),
            "native OVS unit file does not match its reviewed executable and namespace")
    return value


def runtime_mount(data, path, device):
    name = path.encode("ascii")
    candidates = []
    for line in data.splitlines():
        left, divider, right = line.partition(b" - ")
        fields = left.split()
        types = right.split()
        require(divider and len(fields) >= 6 and types, "invalid fixture mountinfo")
        mount = fields[4]
        if name == mount or name.startswith(mount.rstrip(b"/") + b"/"):
            candidates.append((len(mount), fields[2], types[0]))
    require(candidates, "fixture runtime mount is unavailable")
    depth = max(item[0] for item in candidates)
    effective = [item[1:] for item in candidates if item[0] == depth]
    expected = f"{os.major(device)}:{os.minor(device)}".encode("ascii")
    require(effective == [(expected, b"tmpfs")], "fixture runtime mount is not the exact tmpfs")
    return "tmpfs"


def daemon_identity(descriptor, pid, namespace, name, expected_argv):
    proc_cgroup(descriptor, fixture.ALMA_UNITS[name])
    parent, ticks = proc_stat(read_bytes("stat", 4096, dir_fd=descriptor), pid)
    observed_namespace = identity(os.stat("ns/net", dir_fd=descriptor))
    require(parent == 1 and observed_namespace == namespace and
            proc_argv(descriptor) == tuple(part.encode("ascii") for part in expected_argv) and
            os.readlink("exe", dir_fd=descriptor) == "/usr/sbin/" + name, "unverified private daemon ancestry, arguments or executable")
    return witness.ProcessIdentity(pid, ticks, identity(os.stat("exe", dir_fd=descriptor)),
                                   observed_namespace,
                                   selinux_type(read_bytes("attr/current", 1024, dir_fd=descriptor)), witness.DAEMONS[name])


def daemon_witness(name, expected_argv, namespace, main_pid):
    pid_file = Path(witness.RUN) / fixture.ALMA_PID_FILES[name]
    require(fixture.regular(pid_file, 0o600), "invalid private OVS PID file")
    raw = read_bytes(pid_file, 16).strip()
    require(re.fullmatch(rb"[1-9][0-9]{0,6}", raw) and int(raw) == main_pid, "private OVS PID differs from its own unit")
    pid = int(raw)
    path = "/usr/sbin/" + name
    deployed = file_witness(path, "file")
    with proc_dir(pid) as descriptor:
        before = daemon_identity(descriptor, pid, namespace, name, expected_argv)
        fd = os.open("exe", os.O_RDONLY | os.O_CLOEXEC | os.O_NONBLOCK, dir_fd=descriptor)
        with os.fdopen(fd, "rb") as stream:
            info = os.fstat(stream.fileno())
            require(stat.S_ISREG(info.st_mode) and identity(info) == before.executable_id == deployed.identity and
                    0 < info.st_size <= MAX_EXECUTABLE, "unexpected opened native daemon executable")
            checksum = hashlib.sha256()
            total = 0
            while block := stream.read(min(1 << 20, MAX_EXECUTABLE + 1 - total)):
                total += len(block)
                require(total <= MAX_EXECUTABLE, "native daemon executable exceeds read budget")
                checksum.update(block)
            final = os.fstat(stream.fileno())
            require(total == info.st_size and stable_file_stat(info) == stable_file_stat(final),
                    "opened daemon executable changed while hashing")
        after = daemon_identity(descriptor, pid, namespace, name, expected_argv)
    require(deployed == file_witness(path, "file"), "installed daemon executable changed during observation")
    return witness.ProcessWitness(before, after, deployed, checksum.hexdigest())


def require_installed_roots(arch):
    query = "%{NAME}\t%{EPOCHNUM}\t%{VERSION}\t%{RELEASE}\t%{ARCH}\n"
    ovs, policy = witness.assets.rpm_pins(arch)[:2]
    checks = [(ovs, ("-f", "/usr/sbin/" + name)) for name in witness.DAEMONS] + [(policy, (policy.name,))]
    for pin, target in checks:
        result = lifecycle.run("/usr/bin/rpm", "--noplugins", "-q", "--qf", query, *target, timeout=8)
        expected = f"{pin.name}\t0\t{pin.version}\t{pin.release}\t{pin.arch}\n".encode("ascii")
        require(result.stdout == expected, "native daemon owner or installed SELinux policy RPM differs")


def enforcement():
    user = lifecycle.run("/usr/sbin/getenforce", timeout=5).stdout.strip()
    kernel = read_bytes("/sys/fs/selinux/enforce", 4).strip()
    require(user == b"Enforcing" and kernel == b"1", "native SELinux Enforcing could not be proven")
    return "Enforcing", 1


def collect_boot(nonce, *, image_sha256, ovs_rpm_sha256, policy_rpm_sha256, executable_hashes):
    """Collect native evidence after the host verifies the image and signed RPMs."""
    fixture.guard(nonce)
    distro = read_guest_os_release()
    native = platform.machine()
    arch = next((key for key, machine in witness.assets.NATIVE_ARCH.items() if machine == native), None)
    require(arch and distro == {"ID": "almalinux", "VERSION_ID": witness.RELEASE} and not os.path.lexists(fixture.OFFLINE_OVS),
            "the collector requires the pinned native AlmaLinux fixture")
    require((image_sha256, ovs_rpm_sha256, policy_rpm_sha256) ==
            (witness.assets.IMAGE_SHA256[arch], witness.assets.OVS_SHA256[arch], witness.assets.POLICY_SHA256),
            "host-verified artifact identities differ from reviewed pins")
    mode = enforcement()
    boot = read_bytes(fixture.BOOT_ID, 64).strip().decode("ascii")
    machine = read_bytes(fixture.MACHINE_ID, 64).strip().decode("ascii")
    guest_netns = identity(os.stat("/proc/1/ns/net"))
    service = service_identity(nonce)
    pid, _, _, private_namespace, interpreter = service
    ready = Path(witness.RUN) / "ready.json"
    require(fixture.regular(ready, 0o600), "untrusted current-boot forwarding witness")
    ready_stat = stable_file_stat(ready.lstat())
    marker = {"nonce": nonce, "boot_id": boot}
    require(json.loads(read_bytes(ready, 256)) == marker, "forwarding was not established in this boot")
    paths = [(witness.STATE, "directory"), (witness.RUN, "directory"), (witness.DATABASE, "file"),
             *((path, "socket") for path in witness.SOCKETS)]
    files = [file_witness(path, kind) for path, kind in paths]
    with proc_dir(pid) as descriptor:
        fs = runtime_mount(read_bytes("mountinfo", MAX_MOUNTINFO, dir_fd=descriptor), witness.RUN, files[1].identity[0])
        require(all(identity(os.stat("root" + file.path, dir_fd=descriptor, follow_symlinks=False)) == file.identity for file in files),
                "private runtime objects differ in the unit mount namespace")
    require_installed_roots(arch)
    commands = {args[0]: ("/usr/sbin/" + args[0], *args[1:]) for args in fixture.daemon_commands()}
    services = {name: native_service_identity(name, interpreter, nonce) for name in witness.DAEMONS}
    daemons = {name: daemon_witness(name, commands[name], private_namespace, services[name][0]) for name in witness.DAEMONS}
    configuration = lifecycle.ovs_config()
    for name, daemon in daemons.items():
        with proc_dir(daemon.after.pid) as descriptor:
            require(daemon_identity(descriptor, daemon.after.pid, private_namespace, name, commands[name]) == daemon.after and
                    all(identity(os.stat("root" + file.path, dir_fd=descriptor, follow_symlinks=False)) == file.identity for file in files),
                    "a native daemon changed during the boot observation")
    require(service_identity(nonce) == service and all(native_service_identity(name, interpreter, nonce) == value for name, value in services.items()) and
            stable_file_stat(ready.lstat()) == ready_stat and json.loads(read_bytes(ready, 256)) == marker and
            enforcement() == mode and read_bytes(fixture.BOOT_ID, 64).strip().decode("ascii") == boot and
            read_bytes(fixture.MACHINE_ID, 64).strip().decode("ascii") == machine and identity(os.stat("/proc/1/ns/net")) == guest_netns and
            files == [file_witness(path, kind) for path, kind in paths],
            "private unit, boot identity, enforcement or fixture objects changed during observation")
    state, runtime, database, *sockets = files
    value = witness.BootWitness(architecture=arch, native_machine=native, distribution=distro["ID"], release=distro["VERSION_ID"],
                                image_sha256=image_sha256, fixture_nonce=nonce, machine_id=machine, boot_id=boot, hostname=platform.node(),
                                userspace_enforcement=mode[0], kernel_enforcement=mode[1], ovs_package=witness.PACKAGE,
                                ovs_rpm_sha256=ovs_rpm_sha256, policy_rpm_sha256=policy_rpm_sha256, guest_netns=guest_netns,
                                fixture_netns=private_namespace, runtime_fstype=fs, state_directory=state, runtime_directory=runtime,
                                database=database, sockets=tuple(sockets), processes=daemons, configuration_sha256=configuration,
                                forwarding_boot_id=boot)
    witness.verify_boot(value, executable_hashes)
    return value
