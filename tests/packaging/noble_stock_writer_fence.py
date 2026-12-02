"""Qualify scoped inode and pathname writer fencing on a disposable ext4 volume."""

from contextlib import contextmanager
import ctypes
import errno
import os
from pathlib import Path
import re
import stat
import subprocess
import sys

import noble_apt_candidate as apt
import noble_ovs_boot_rehearsal as boot
import noble_stock_candidate_install as install
import noble_stock_transition as transition
from noble_ovs_conversion_rehearsal import read_regular, write_new


SCOPE = "isolated-noble-private-ext4-writer-fence"
SERIAL = "ovsw-db-fence"
DEVICE_BYTES = 32 << 20
ASSET_LIMIT = 1 << 20
DISK = "ovs-fence-ext4.raw"
MOUNT = Path("/mnt/ovs-db-writer-fence")
EXPECTED_UID = 65534
FS_UUID = "0e920f59-0aa5-4908-a7be-60d9464a6a1f"
TRUSTED_PRIVILEGED_ACTORS = ["isolated QEMU host coordinator", "authenticated guest fixture guardian",
                            "supervised rename control child on independent test names"]
UNPRIVILEGED = ("/usr/bin/setpriv", "--reuid=65534", "--regid=65534", "--clear-groups", "--bounding-set=-all",
                "--inh-caps=-all", "--ambient-caps=-all", "--no-new-privs")
OFD_FLAGS = getattr(os, "O_CLOEXEC", 0) | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
OPENAT2 = 437
RESOLVE_BENEATH = 0x08
RESOLVE_NO_MAGICLINKS = 0x02
RESOLVE_NO_SYMLINKS = 0x04
RESOLVE_NO_XDEV = 0x01
RENAME_NOREPLACE = 1
NO_PERMISSION = {errno.EACCES, errno.EPERM}


def require(ok, message):
    if not ok:
        raise ValueError(message)


def host_volume(work):
    image = work / DISK
    with image.open("xb") as handle:
        handle.truncate(DEVICE_BYTES)
        handle.flush()
        os.fsync(handle.fileno())
    require(image.stat().st_size == DEVICE_BYTES, "private disk backing capacity differs")
    return ["-drive", f"if=none,id=ovswfence,file={DISK},format=raw,cache=none",
            "-device", f"virtio-blk-pci,drive=ovswfence,serial={SERIAL}"]


def mount_rows(raw, device):
    require(0 < len(raw) <= 256 << 10 and b"\x00" not in raw, "unexpected guest mountinfo")
    entries = []
    key = device.encode("ascii")
    for line in raw.splitlines():
        fields = line.split()
        require(len(fields) >= 10 and b"-" in fields[6:], "malformed mountinfo")
        if fields[2] == key:
            dash = fields.index(b"-", 6)
            require(len(fields) == dash + 4, "unexpected mountinfo tail")
            entries.append((fields[3], fields[4], set(fields[5].split(b",")), fields[dash+1], fields[dash+2]))
    return entries


def mounts(path, device):
    with path.open("rb") as handle:
        return mount_rows(handle.read((256 << 10) + 1), device)


def volume_attributes(node, attr):
    require(stat.S_ISBLK(attr.st_mode) and attr.st_uid == 0 and not attr.st_mode & 0o002, "unexpected fixture device attributes")
    device = f"{os.major(attr.st_rdev)}:{os.minor(attr.st_rdev)}"
    sysfs = Path("/sys/dev/block") / device
    concrete = sysfs.resolve(strict=True)
    require(concrete == (Path("/sys/class/block") / node.name).resolve(strict=True) and
            not (concrete / "partition").exists(), "fixture device is not the dedicated whole virtio volume")
    def text(field):
        return (concrete / field).read_text(encoding="ascii").strip()
    require(text("serial") == SERIAL and text("ro") == "0" and text("size") == str(DEVICE_BYTES // 512) and
            not any((concrete / "holders").iterdir()) and
            not any((entry / "partition").exists() for entry in concrete.iterdir() if entry.name.startswith(node.name)),
            "unexpected fixture block volume serial, capacity, partition or holder")
    return device


def confirm_blank_fd(fd):
    zero = bytes(1 << 20)
    for _ in range(DEVICE_BYTES // len(zero)):
        require(os.read(fd, len(zero)) == zero, "fixture block volume is not blank")
    require(not os.read(fd, 1), "fixture block volume has a larger capacity")


def blank_device():
    alias = Path("/dev/disk/by-id") / ("virtio-" + SERIAL)
    node = alias.resolve(strict=True)
    require(node.parent == Path("/dev") and re.fullmatch(r"vd[a-z]{1,3}", node.name), "invalid dedicated block-device name")
    attr = node.lstat()
    device = volume_attributes(node, attr)
    for table in (Path("/proc/self/mountinfo"), Path("/proc/1/mountinfo")):
        require(not mounts(table, device), "fixture block volume is already mounted")
    fd = os.open(node, os.O_RDONLY | OFD_FLAGS | os.O_EXCL)
    try:
        current = os.fstat(fd)
        require(os.path.samestat(attr, current) and current.st_rdev == attr.st_rdev, "fixture device changed before inspection")
        confirm_blank_fd(fd)
    finally:
        os.close(fd)
    require(alias.resolve(strict=True) == node and volume_attributes(node, node.lstat()) == device,
            "fixture block device changed after inspection")
    return node, device


@contextmanager
def ext4_volume(work):
    node, device = blank_device()
    apt.trusted_path(MOUNT.parent, stat.S_ISDIR)
    MOUNT.mkdir(mode=0o755)
    try:
        install.command(["/usr/sbin/mkfs.ext4", "-q", "-F", "-U", FS_UUID, "-L", "ovs-fence",
                         "-E", "lazy_itable_init=0,lazy_journal_init=0", str(node)], work, timeout=25)
        metadata = install.command(["/usr/sbin/blkid", "-p", "-s", "TYPE", "-s", "UUID", "-o", "export", str(node)], work)
        observed = dict(line.split("=", 1) for line in metadata.decode("ascii").splitlines())
        require(observed["TYPE"] == "ext4" and observed["UUID"] == FS_UUID, "new fixture ext4 identity differs")
        install.command(["/usr/bin/mount", "-t", "ext4", "-o", "rw,nosuid,nodev,noexec", str(node), str(MOUNT)], work)
        try:
            records = mounts(Path("/proc/self/mountinfo"), device)
            require(len(records) == 1 and not mounts(Path("/proc/1/mountinfo"), device), "fixture volume has an outer mount alias")
            (rel, path, flags, fs, source), = records
            require(rel == b"/" and path == os.fsencode(MOUNT) and fs == b"ext4" and source == os.fsencode(node) and
                    {b"rw", b"nosuid", b"nodev", b"noexec"} <= flags and b"ro" not in flags and
                    MOUNT.stat().st_dev == node.lstat().st_rdev, "fixture ext4 mount boundary differs")
            root = apt.trusted_path(MOUNT, stat.S_ISDIR)
            require(root.st_uid == root.st_gid == 0 and root.st_mode & 0o777 == 0o755,
                    "private ext4 volume root has unexpected ownership or mode")
            yield {"filesystem": "ext4", "uuid": FS_UUID, "linux_device": device, "bytes": DEVICE_BYTES,
                   "outer_pid1_mount_visible": False}
        finally:
            install.command(["/usr/bin/umount", str(MOUNT)], work)
    finally:
        MOUNT.rmdir()


class OpenHow(ctypes.Structure):
    _fields_ = [("flags", ctypes.c_uint64), ("mode", ctypes.c_uint64), ("resolve", ctypes.c_uint64)]


def safe_leaf(name):
    require(bool(re.fullmatch(r"[a-z][a-z0-9-]*\.db", name)), "invalid bounded fixture name")
    return name.encode("ascii")


def leaf_fd(directory, name, flags):
    leaf = safe_leaf(name)
    resolver = RESOLVE_BENEATH | RESOLVE_NO_MAGICLINKS | RESOLVE_NO_SYMLINKS | RESOLVE_NO_XDEV
    data = OpenHow(flags | OFD_FLAGS, 0, resolver)
    syscall = ctypes.CDLL(None, use_errno=True).syscall
    syscall.restype = ctypes.c_long
    fd = syscall(ctypes.c_long(OPENAT2), ctypes.c_int(directory), ctypes.c_char_p(leaf),
                 ctypes.byref(data), ctypes.c_size_t(ctypes.sizeof(data)))
    if fd < 0:
        number = ctypes.get_errno()
        raise OSError(number, os.strerror(number))
    return fd


def rename_noreplace(directory, source, target):
    old, new = safe_leaf(source), safe_leaf(target)
    rename = ctypes.CDLL(None, use_errno=True).renameat2
    rename.argtypes = [ctypes.c_int, ctypes.c_char_p, ctypes.c_int, ctypes.c_char_p, ctypes.c_uint]
    rename.restype = ctypes.c_int
    if rename(directory, old, directory, new, RENAME_NOREPLACE) == -1:
        number = ctypes.get_errno()
        raise OSError(number, os.strerror(number))


def error_number(action, expected, reason):
    try:
        action()
    except OSError as error:
        require(error.errno in expected, reason + ": unexpected error")
        return errno.errorcode[error.errno]
    raise ValueError(reason + ": unexpectedly allowed")


@contextmanager
def write_lease(fd):
    import fcntl
    import signal

    oldmask = signal.pthread_sigmask(signal.SIG_BLOCK, {signal.SIGIO})
    held = False
    try:
        fcntl.fcntl(fd, fcntl.F_SETOWN, os.getpid())
        fcntl.fcntl(fd, fcntl.F_SETLEASE, fcntl.F_WRLCK)
        held = True
        yield
    finally:
        if held:
            fcntl.fcntl(fd, fcntl.F_SETLEASE, fcntl.F_UNLCK)
        signal.sigtimedwait({signal.SIGIO}, 0)
        signal.pthread_sigmask(signal.SIG_SETMASK, oldmask)


PEER = r"""
import errno, hashlib, json, mmap, os, sys
from pathlib import Path

case = sys.argv[1]
mount = Path("/mnt/ovs-db-writer-fence")
uid = 0 if case == "supervised-rename" else 65534
status = dict(line.split(":", 1) for line in Path("/proc/self/status").read_text().splitlines())
assert tuple(map(int, status["Uid"].split())) == (uid,) * 4
assert tuple(map(int, status["Gid"].split())) == (uid,) * 4
assert not status["Groups"].strip()
for field in ("CapEff", "CapPrm", "CapInh", "CapBnd", "CapAmb"):
    assert int(status[field], 16) == 0
assert status["NoNewPrivs"].strip() == "1"

def open_rw(path, nonblocking=False):
    fd = os.open(path, os.O_RDWR | (os.O_NONBLOCK if nonblocking else 0))
    os.close(fd)

def err(function):
    try:
        function()
    except OSError as error:
        return errno.errorcode[error.errno]
    return "allowed"

if case in ("fd", "mapping"):
    fd = os.open(mount / "hold" / "target.db", os.O_RDWR | os.O_CLOEXEC)
    if case == "mapping":
        mapped = mmap.mmap(fd, 0, flags=mmap.MAP_SHARED, prot=mmap.PROT_READ | mmap.PROT_WRITE)
        os.close(fd)
    print("ready", flush=True)
    assert sys.stdin.buffer.readline() == b"release\n"
    if case == "mapping":
        mapped.close()
    else:
        os.close(fd)
elif case == "unprivileged":
    where = mount / "protected"
    live = where / "live.db"
    read_sha = hashlib.sha256(live.read_bytes()).hexdigest()
    print(json.dumps({"uid": uid, "caps": 0, "read_sha256": read_sha,
                      "write": err(lambda: open_rw(live)),
                      "rename": err(lambda: os.replace(where / "spare.db", live))}))
elif case == "lease-break":
    print(json.dumps({"uid": uid, "caps": 0,
                      "open": err(lambda: open_rw(mount / "hold" / "target.db", nonblocking=True))}))
elif case == "supervised-rename":
    where = mount / "foreign"
    os.replace(where / "neighbour.db", where / "live.db")
    print(json.dumps({"uid": uid, "caps": 0, "renamed": True}))
else:
    raise ValueError("unknown fixed writer-fence peer mode")
"""


def peer_args(case):
    restrictions = UNPRIVILEGED
    if case == "supervised-rename":
        restrictions = ("/usr/bin/setpriv", "--regid=0", "--clear-groups", "--bounding-set=-all",
                        "--inh-caps=-all", "--ambient-caps=-all", "--no-new-privs")
    return [*restrictions, "/usr/bin/python3", "-I", "-B", "-u", "-c", PEER, case]


def peer_result(case):
    result = subprocess.run(peer_args(case), cwd="/", env=apt.ENV, timeout=6, check=True, close_fds=True,
                            stdin=subprocess.DEVNULL, capture_output=True)
    require(0 < len(result.stdout) <= 4096 and not result.stderr, "fixture peer output differs")
    info = boot.load_json(result.stdout)
    require(info["uid"] == (0 if case == "supervised-rename" else EXPECTED_UID) and info["caps"] == 0,
            "fixture peer privilege observation differs")
    return info


@contextmanager
def holding_actor(case):
    import selectors

    require(case in ("fd", "mapping"), "unsupported fixed actor")
    process = subprocess.Popen(peer_args(case), cwd="/", env=apt.ENV, close_fds=True,
                               stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    try:
        with selectors.DefaultSelector() as wait:
            wait.register(process.stdout, selectors.EVENT_READ)
            require(wait.select(timeout=5), "fixture writer peer did not become ready")
            require(os.read(process.stdout.fileno(), 32) == b"ready\n" and process.poll() is None,
                    "fixture writer peer did not retain its file access")
        yield
        out, errors = process.communicate(b"release\n", timeout=5)
        require(process.returncode == 0 and not out and not errors, "fixture writer peer failed to stop cleanly")
    finally:
        if process.poll() is None:
            process.kill()
            process.communicate(timeout=5)
        for handle in (process.stdin, process.stdout, process.stderr):
            handle.close()


@contextmanager
def case_directory(name):
    path = MOUNT / name
    path.mkdir(mode=0o755)
    path.chmod(0o755)
    original = apt.trusted_path(path, stat.S_ISDIR)
    require(original.st_uid == original.st_gid == 0 and original.st_mode & 0o777 == 0o755,
            "fixture leaf parent gives unexpected writer authority")
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | OFD_FLAGS)
    try:
        require(os.path.samestat(original, os.fstat(fd)) and original.st_dev == MOUNT.stat().st_dev,
                "private ext4 leaf parent identity differs")
        yield path, fd
    finally:
        os.close(fd)


def stamp_leaf(attr):
    return (attr.st_dev, attr.st_ino, attr.st_uid, attr.st_gid, attr.st_mode, attr.st_nlink,
            attr.st_size, attr.st_mtime_ns, attr.st_ctime_ns)


def secure_file(attr):
    return (stat.S_ISREG(attr.st_mode) and attr.st_uid == attr.st_gid == 0 and attr.st_nlink == 1 and
            not attr.st_mode & 0o022 and 0 < attr.st_size <= ASSET_LIMIT)


def parent_still_named(directory, path):
    held, current = os.fstat(directory), path.lstat()
    return os.path.samestat(held, current) and held.st_dev == MOUNT.stat().st_dev and current.st_uid == current.st_gid == 0 and (
        stat.S_ISDIR(current.st_mode) and current.st_mode & 0o777 == 0o755
    )


def leaf_still_named(directory, name, fd, planned):
    attr = os.stat(name, dir_fd=directory, follow_symlinks=False)
    actual = os.fstat(fd)
    return secure_file(attr) and stamp_leaf(attr) == stamp_leaf(actual) == planned


def snapshot(fd):
    size = os.fstat(fd).st_size
    require(0 < size <= ASSET_LIMIT, "fixture asset size exceeds its bound")
    raw = os.pread(fd, size + 1, 0)
    require(len(raw) == size, "fixture asset read changed")
    return raw


def noncooperative_denials(candidate):
    with case_directory("protected") as (path, directory):
        write_new(path / "live.db", candidate, 0o444)
        write_new(path / "spare.db", b"separate fixture peer input", 0o444)
        (path / "symlink.db").symlink_to("live.db")
        soft = error_number(lambda: os.close(leaf_fd(directory, "symlink.db", os.O_RDONLY)), {errno.ELOOP, errno.EXDEV},
                            "constrained lookup of symlink leaf")
        result = peer_result("unprivileged")
        allowed = {errno.errorcode[value] for value in NO_PERMISSION}
        require(result["read_sha256"] == apt.digest(candidate) and result["write"] in allowed and result["rename"] in allowed,
                "unprivileged independent writer escaped file or parent permission checks")
        require(apt.read_bounded(path / "live.db", ASSET_LIMIT) == candidate, "protected file unexpectedly changed")
        return {**result, "name_resolution_refused": soft}


def conflicting_access():
    import fcntl
    import signal

    with case_directory("hold") as (path, directory):
        write_new(path / "target.db", b"disposable writable lease-control data", 0o666)
        fd = leaf_fd(directory, "target.db", os.O_RDONLY)
        try:
            def acquire():
                with write_lease(fd):
                    pass

            cases = {}
            for case in ("fd", "mapping"):
                with holding_actor(case):
                    cases["existing_" + case] = error_number(acquire, {errno.EAGAIN, errno.EWOULDBLOCK},
                                                              "conflicting file holder did not prevent write lease")
            with write_lease(fd):
                require(fcntl.fcntl(fd, fcntl.F_GETLEASE) == fcntl.F_WRLCK, "write lease was not held")
                result = peer_result("lease-break")
                notice = signal.sigtimedwait({signal.SIGIO}, 2)
                require(result["open"] in {"EAGAIN", "EWOULDBLOCK"} and notice and notice.si_signo == signal.SIGIO and
                        fcntl.fcntl(fd, fcntl.F_GETLEASE) != fcntl.F_WRLCK, "competing open did not break the lease as expected")
            return {**cases, "competing_nonblocking_open": result["open"], "lease_break_observed": True,
                    "publication_refused_after_conflict": True}
        finally:
            os.close(fd)


def privileged_path_swap(candidate):
    import fcntl

    with case_directory("foreign") as (path, directory):
        live, neighbour = path / "live.db", path / "neighbour.db"
        write_new(live, candidate, 0o444)
        write_new(neighbour, candidate, 0o444)  # Deliberately identical bytes and a different inode.
        fd = leaf_fd(directory, "live.db", os.O_RDONLY)
        try:
            planned = stamp_leaf(os.fstat(fd))
            require(leaf_still_named(directory, "live.db", fd, planned), "unreviewed guarded initial target")
            with write_lease(fd):
                report = peer_result("supervised-rename")
                require(report["renamed"] is True and fcntl.fcntl(fd, fcntl.F_GETLEASE) == fcntl.F_WRLCK and
                        not leaf_still_named(directory, "live.db", fd, planned) and snapshot(fd) == candidate,
                        "privileged pathname swap did not exercise the expected local lease limit")
            require(apt.digest(apt.read_bounded(live, ASSET_LIMIT)) == apt.digest(candidate),
                    "privileged fixture did not preserve same-content swap conditions")
            return {"same_content_replacement": True, "write_lease_remained": True,
                    "name_identity_refused": True, "supervised_peer_uid": report["uid"]}
        finally:
            os.close(fd)


def publish_inside_guarded_directory(candidate, seal):
    import fcntl

    with case_directory("replace") as (path, directory):
        write_new(path / "live.db", candidate, 0o444)
        write_new(path / "recovered.db", seal, 0o444)
        write_new(path / "seal.db", seal, 0o400)
        os.fsync(directory)
        fd = leaf_fd(directory, "live.db", os.O_RDONLY)
        staged_fd = None
        try:
            staged_fd = leaf_fd(directory, "recovered.db", os.O_RDONLY)
            initial = stamp_leaf(os.fstat(fd))
            staged = stamp_leaf(os.fstat(staged_fd))
            require(initial[1] != staged[1] and secure_file(os.fstat(staged_fd)) and snapshot(staged_fd) == seal,
                    "recovery staging file is not a distinct reviewed inode")
            denied = error_number(lambda: rename_noreplace(directory, "recovered.db", "live.db"), {errno.EEXIST},
                                  "no-replace publication with occupied destination")
            with write_lease(fd):
                require(fcntl.fcntl(fd, fcntl.F_GETLEASE) == fcntl.F_WRLCK and parent_still_named(directory, path) and
                        leaf_still_named(directory, "live.db", fd, initial) and
                        leaf_still_named(directory, "recovered.db", staged_fd, staged) and snapshot(fd) == candidate,
                        "private ownership, pathname, lease or candidate bytes changed before publication")
                os.replace("recovered.db", "live.db", src_dir_fd=directory, dst_dir_fd=directory)
                os.fsync(staged_fd)
                os.fsync(directory)
                require(snapshot(fd) == candidate, "previous candidate inode bytes changed during private rename")
            published = leaf_fd(directory, "live.db", os.O_RDONLY)
            try:
                final = os.fstat(published)
                require(secure_file(final) and os.path.samestat(final, os.fstat(staged_fd)) and
                        final.st_ino != initial[1] and snapshot(published) == seal and parent_still_named(directory, path) and
                        apt.read_bounded(path / "seal.db", ASSET_LIMIT) == seal, "private durable publication identity differs")
            finally:
                os.close(published)
            return {"no_replace_with_occupied_destination": denied, "old_candidate_inode": initial[1],
                    "new_recovered_inode": staged[1], "candidate_old_fd_sha256": apt.digest(candidate),
                    "published_fixture_sha256": apt.digest(seal), "file_and_parent_fsynced": True}
        finally:
            if staged_fd is not None:
                os.close(staged_fd)
            os.close(fd)


def drift_refusals(candidate):
    with case_directory("changed") as (path, directory):
        write_new(path / "live.db", candidate, 0o444)
        fd = leaf_fd(directory, "live.db", os.O_RDONLY)
        try:
            expected = stamp_leaf(os.fstat(fd))
            # A controlled supervisor changes the existing fixture inode before admission.
            changed = bytes([candidate[0] ^ 1]) + candidate[1:]
            with (path / "live.db").open("r+b") as output:
                output.write(changed)
                output.flush()
                os.fsync(output.fileno())
            require(snapshot(fd) == changed and not (leaf_still_named(directory, "live.db", fd, expected) and
                    snapshot(fd) == candidate), "modified target unexpectedly passed admission")
        finally:
            os.close(fd)
    with case_directory("renamed-parent") as (path, directory):
        write_new(path / "live.db", candidate, 0o444)
        displaced = path.with_name("displaced-parent")
        path.rename(displaced)
        path.mkdir(mode=0o755)
        path.chmod(0o755)
        require(not parent_still_named(directory, path), "replacement parent unexpectedly passed admission")
    return {"same_inode_content_drift_refused": True, "replacement_parent_refused": True}


def recovery_sources(identity, pins):
    from noble_stock_reverse import SCOPE as reverse_scope, state_paths

    require(set(pins) == {"recovery_sha256", "prior_sha256", "candidate_sha256", "status_sha256"} and
            all(apt.SHA.fullmatch(value) for value in pins.values()), "unexpected private writer-fence pins")
    paths = state_paths()
    transition.media.private_directory(transition.STATE)
    transition.media.private_directory(paths["outputs"])
    transition.fence_status(transition.STATE)
    transition.confirm_closed_native_db()
    raw = read_regular(paths["recovery"], apt.MAX_OUTPUT)
    require(apt.digest(raw) == pins["recovery_sha256"], "host accepted recovery evidence differs")
    proof = boot.load_json(raw)
    require((proof["scope"], proof["status"], proof["boot_id"], proof["canonical_published"]) ==
            (reverse_scope, "verified", identity["boot_id"], False) and
            proof["transaction"]["after_status_sha256"] == pins["status_sha256"] == apt.digest(apt.read_status()[1]) and
            proof["restored"]["fresh_file_sha256"] == proof["prior_database_sha256"] == pins["prior_sha256"] and
            proof["candidate_database_sha256"] == pins["candidate_sha256"] and
            pins["candidate_sha256"] != pins["prior_sha256"], "private writer-fence source lineage differs")
    initial = (paths["candidate"], paths["outputs"] / "prior.db")
    intent_raw = read_regular(paths["intent"], apt.MAX_OUTPUT)
    require(apt.digest(intent_raw) == proof["forward_intent_sha256"], "forward candidate inode intent differs")
    intent = boot.load_json(intent_raw)
    require(transition.observed_db(initial[0]) == intent["candidate_stamp"] and
            transition.observed_db(initial[1])["inode"] == proof["restored"]["fresh_file_inode"],
            "original private recovery source inode changed")
    contents = tuple(apt.read_bounded(path, ASSET_LIMIT) for path in initial)
    require(tuple(map(apt.digest, contents)) == (pins["candidate_sha256"], pins["prior_sha256"]),
            "verified recovery source files changed")
    return contents


def guest_fence(identity, pins):
    require(sys.platform == "linux" and os.geteuid() == 0 and apt.current_boot() == identity["boot_id"] and
            not os.path.samefile("/proc/self/ns/mnt", "/proc/1/ns/mnt") and
            not os.path.samefile("/proc/self/ns/net", "/proc/1/ns/net"), "private authenticated guest namespace required")
    candidate, seal = recovery_sources(identity, pins)
    transition.progress("stock-writer-fence-sources-verified")
    with ext4_volume(transition.STATE) as filesystem:
        transition.progress("stock-writer-fence-ext4-verified")
        unpriv = noncooperative_denials(candidate)
        transition.progress("stock-writer-fence-permissions-verified")
        conflict = conflicting_access()
        transition.progress("stock-writer-fence-lease-conflicts-verified")
        privileged = privileged_path_swap(candidate)
        transition.progress("stock-writer-fence-privileged-swap-verified")
        drift = drift_refusals(candidate)
        transition.progress("stock-writer-fence-drift-refused")
        published = publish_inside_guarded_directory(candidate, seal)
    require(recovery_sources(identity, pins) == (candidate, seal) and apt.current_boot() == identity["boot_id"],
            "original stock recovery sources or guest identity changed")
    transition.progress("stock-writer-fence-completed")
    return {"scope": SCOPE, "status": "verified-private-fixture", "boot_id": identity["boot_id"],
            "overlay_sha256": identity["overlay_sha256"], "verified_reverse_recovery_sha256": pins["recovery_sha256"],
            "trusted_privileged_actors": TRUSTED_PRIVILEGED_ACTORS, "filesystem": filesystem,
            "unprivileged_denials": unpriv, "lease_conflicts": conflict, "privileged_rename": privileged,
            "drift_refusals": drift, "fixture_publication": published,
            "canonical_published": False, "production_writer_fence_proven": False}


def check_report(result, identity, pins):
    require((result["scope"], result["status"], result["boot_id"], result["overlay_sha256"],
             result["verified_reverse_recovery_sha256"], result["canonical_published"], result["production_writer_fence_proven"]) ==
            (SCOPE, "verified-private-fixture", identity["boot_id"], identity["overlay_sha256"],
             pins["recovery_sha256"], False, False), "unexpected private test witness scope")
    require(result["canonical_published"] is False and result["production_writer_fence_proven"] is False,
            "writer-fence report must retain private fixture scope")
    disk = result["filesystem"]
    require((disk["filesystem"], disk["uuid"], disk["bytes"], disk["outer_pid1_mount_visible"]) ==
            ("ext4", FS_UUID, DEVICE_BYTES, False) and re.fullmatch(r"[0-9]+:[0-9]+", disk["linux_device"]),
            "private ext4 fixture identity differs")
    allowed = {errno.errorcode[number] for number in NO_PERMISSION}
    unpriv = result["unprivileged_denials"]
    require(unpriv["uid"] == EXPECTED_UID and unpriv["caps"] == 0 and
            unpriv["read_sha256"] == pins["candidate_sha256"] and
            unpriv["write"] in allowed and unpriv["rename"] in allowed and unpriv["name_resolution_refused"] in {"ELOOP", "EXDEV"},
            "filesystem denial evidence differs")
    conflicts = result["lease_conflicts"]
    nonblocked = {"EAGAIN", "EWOULDBLOCK"}
    require(all(conflicts[key] in nonblocked for key in ("existing_fd", "existing_mapping", "competing_nonblocking_open")) and
            conflicts["lease_break_observed"] is True and conflicts["publication_refused_after_conflict"] is True,
            "lease conflict evidence differs")
    privileged = result["privileged_rename"]
    require(privileged["same_content_replacement"] is True and privileged["write_lease_remained"] is True and
            privileged["name_identity_refused"] is True and privileged["supervised_peer_uid"] == 0 and
            result["drift_refusals"] == {"same_inode_content_drift_refused": True, "replacement_parent_refused": True},
            "trusted peer or target/parent drift evidence differs")
    published = result["fixture_publication"]
    require(published["no_replace_with_occupied_destination"] == "EEXIST" and
            published["candidate_old_fd_sha256"] == pins["candidate_sha256"] and
            published["published_fixture_sha256"] == pins["prior_sha256"] and published["file_and_parent_fsynced"] is True and
            all(type(published[key]) is int and published[key] > 0 for key in ("old_candidate_inode", "new_recovered_inode")) and
            published["old_candidate_inode"] != published["new_recovered_inode"] and
            result["trusted_privileged_actors"] == TRUSTED_PRIVILEGED_ACTORS,
            "private publication evidence differs")
    return result


def from_verified_reverse(work, endpoint, nonce, identity, reverse):
    if reverse["status"] != "verified":
        return {"scope": SCOPE, "status": "reverse-prerequisite-not-verified"}
    pins = {"recovery_sha256": reverse["recovery_sha256"], "prior_sha256": reverse["prior_database_sha256"],
            "candidate_sha256": reverse["candidate_database_sha256"], "status_sha256": reverse["transaction"]["after_status_sha256"]}
    try:
        report = transition.call_guest(work, endpoint, nonce, identity, "verify-writer-fence", pins)
        return check_report(report, identity, pins)
    except (KeyError, OSError, RuntimeError, TypeError, ValueError, subprocess.SubprocessError) as error:
        match = re.search(r"last stage: (stock-writer-fence-[a-z-]+)", str(error))
        stage = match[1] if match else "unreported"
        return {"scope": SCOPE, "status": "private-fixture-refused", "last_stage": stage}
