"""Build and verify the fixed read-only inputs for the isolated Noble arm64 pilot."""

import hashlib
import json
import os
from pathlib import Path
import re
import stat
import sys
import tempfile

MEDIA_FILE = "package-inputs.raw"
DEVICE_SERIAL = "ovsw-pkg-input"
SECTOR = 512
HEADER = b"ovs-webui-package-inputs-v1\0".ljust(SECTOR, b"\0")
GUEST_ROOT = Path("/var/lib/ovs-webui-package-ci")
SCRIPT_ROOT = "launcher/tests/packaging/"
SCRIPTS = (
    "tests/packaging/lifecycle_vm.py",
    "tests/packaging/guest_os_release.py",
    "packaging/build_artifacts.py",
    "tests/packaging/provision_dummy_ovs.py",
    "tests/packaging/ubuntu_ovs_debs.py",
)
DEBS = ("libevent-2.1-7t64", "libunbound8", "libxdp1", "openvswitch-common", "openvswitch-switch")
MANIFEST = "ubuntu-ovs.json"
SHA = re.compile(r"[a-f0-9]{64}")


def require(condition, code):
    if not condition:
        raise ValueError(code)


def layout(kind):
    require(kind in ("deb", "tar"), "media-package-format")
    return {
        **{Path(path).name: (SCRIPT_ROOT + Path(path).name, 1 << 20) for path in SCRIPTS if path != "packaging/build_artifacts.py"},
        "build_artifacts.py": ("launcher/packaging/build_artifacts.py", 1 << 20),
        MANIFEST: ("artifacts/" + MANIFEST, 16 << 10),
        **{name + ".deb": ("artifacts/" + name + ".deb", 16 << 20) for name in DEBS},
        "prior": ("artifacts/prior." + kind, 256 << 20),
        "candidate": ("artifacts/candidate." + kind, 256 << 20),
    }


def write_bytes(source, target, size):
    digest = hashlib.sha256()
    remaining = size
    while remaining:
        block = source.read(min(remaining, 1 << 20))
        require(bool(block), "media-short-input")
        target.write(block)
        digest.update(block)
        remaining -= len(block)
    return digest.hexdigest()


def padding(size):
    return b"\0" * (-size % SECTOR)


def build(work, repo, kind, prior_sha, candidate_sha, manifest_sha, apt_packages):
    require(set(apt_packages) == set(DEBS), "media-package-set")
    digests = [prior_sha, candidate_sha, manifest_sha, *(apt_packages[name]["sha256"] for name in DEBS)]
    require(prior_sha != candidate_sha and all(isinstance(digest, str) and SHA.fullmatch(digest) for digest in digests),
            "media-source-digest")
    inputs = {Path(item).name: (repo / item, None) for item in SCRIPTS}
    inputs.update({name + ".deb": (work / (name + ".deb"), apt_packages[name]["sha256"]) for name in DEBS})
    inputs.update({MANIFEST: (work / MANIFEST, manifest_sha), "prior": (work / "prior", prior_sha),
                   "candidate": (work / "candidate", candidate_sha)})
    return build_validated(work, layout(kind), inputs)


def build_validated(work, allowed, inputs):
    require(set(allowed) == set(inputs), "media-source-list")
    rows = []
    with (work / MEDIA_FILE).open("xb") as target:
        target.write(HEADER)
        for key, (_, maximum) in allowed.items():
            path, expected = inputs[key]
            flags = os.O_RDONLY | getattr(os, "O_BINARY", 0) | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
            with os.fdopen(os.open(path, flags), "rb") as source:
                attr = os.fstat(source.fileno())
                require(stat.S_ISREG(attr.st_mode) and 0 < attr.st_size <= maximum, "media-source-type-or-size")
                digest = write_bytes(source, target, attr.st_size)
                require(not source.read(1) and (expected is None or digest == expected), "media-source-digest")
                rows.append([key, attr.st_size, digest])
        target.write(padding(target.tell()))
        target.flush()
        os.fsync(target.fileno())
    return rows


def qemu_args():
    return ["-drive", f"if=none,id=pkginputs,file={MEDIA_FILE},format=raw,readonly=on",
            "-device", f"virtio-blk-pci,drive=pkginputs,serial={DEVICE_SERIAL}"]


def validate_rows(kind, rows):
    allowed = layout(kind)
    validate_layout(allowed, rows)
    return allowed


def validate_layout(allowed, rows):
    require(type(rows) is list and len(rows) == len(allowed), "media-input-list")
    for row, (key, (_, maximum)) in zip(rows, allowed.items()):
        require(type(row) is list and len(row) == 3 and row[0] == key and type(row[1]) is int and
                0 < row[1] <= maximum and isinstance(row[2], str) and SHA.fullmatch(row[2]), "media-input-list")


def private_directory(path):
    attr = path.lstat()
    require(path.resolve() == path and stat.S_ISDIR(attr.st_mode) and attr.st_uid == 0 and not (attr.st_mode & 0o077),
            "media-output-directory")


def extract(source, capacity, root, kind, rows):
    allowed = validate_rows(kind, rows)
    extract_validated(source, capacity, root, allowed, rows)


def extract_validated(source, capacity, root, allowed, rows):
    private_directory(root)
    targets = []
    for key, _, _ in rows:
        target = root / allowed[key][0]
        for parent in target.parents:
            if parent == root:
                break
            private_directory(parent)
        require(not os.path.lexists(target), "media-output-exists")
        targets.append(target)
    payload_end = SECTOR + sum(row[1] for row in rows)
    tail = padding(payload_end)
    require(capacity == payload_end + len(tail) and source.read(SECTOR) == HEADER, "media-disk-layout")
    with tempfile.TemporaryDirectory(dir=root, prefix=".readonly-verify-") as folder:
        staged = []
        for index, (_, count, digest) in enumerate(rows):
            path = Path(folder) / str(index)
            with path.open("xb") as output:
                require(write_bytes(source, output, count) == digest, "media-input-digest")
            staged.append(path)
        require(source.read(len(tail)) == tail and not source.read(1), "media-disk-layout")
        published = []
        try:
            for entry, target in zip(staged, targets):
                os.link(entry, target)
                published.append((entry, target))
        except OSError:
            for entry, target in published:
                if os.path.samestat(entry.stat(), target.lstat()):
                    target.unlink()
            raise


def read_small(path, maximum):
    with Path(path).open("rb") as stream:
        raw = stream.read(maximum + 1)
    require(len(raw) <= maximum, "media-proof-size")
    return raw.decode("ascii").strip()


def open_device():
    node = Path("/dev/disk/by-id/virtio-" + DEVICE_SERIAL).resolve(strict=True)
    require(node.parent == Path("/dev") and re.fullmatch(r"vd[a-z]{1,3}", node.name), "media-device-name")
    fd = os.open(node, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC)
    try:
        attr = os.fstat(fd)
        require(stat.S_ISBLK(attr.st_mode) and attr.st_uid == 0, "media-device-type")
        sysfs = Path("/sys/dev/block") / f"{os.major(attr.st_rdev)}:{os.minor(attr.st_rdev)}"
        require(sysfs.resolve(strict=True) == (Path("/sys/class/block") / node.name).resolve(strict=True) and
                read_small(sysfs / "serial", 32) == DEVICE_SERIAL and read_small(sysfs / "ro", 4) == "1",
                "media-device-readonly")
        sectors = read_small(sysfs / "size", 24)
        require(re.fullmatch(r"[1-9][0-9]{0,9}", sectors), "media-device-capacity")
        return os.fdopen(fd, "rb"), int(sectors) * SECTOR
    except BaseException:
        os.close(fd)
        raise


def guest_extract(nonce, machine, boot, kind, spec):
    marker = Path("/etc/ovs-webui-package-ci.json")
    attr = marker.lstat()
    require(os.geteuid() == 0 and os.uname().machine == "aarch64" and re.fullmatch(r"[a-f0-9]{32}", nonce) and
            os.uname().nodename == "ovs-webui-package-ci-" + nonce[:8] and re.fullmatch(r"[a-f0-9]{32}", machine) and
            stat.S_ISREG(attr.st_mode) and attr.st_uid == 0 and not (attr.st_mode & 0o077) and
            json.loads(read_small(marker, 512)) == {"nonce": nonce, "machine_id": machine, "purpose": "ovs-webui-package-lifecycle"} and
            read_small("/etc/machine-id", 40) == machine and read_small("/proc/sys/kernel/random/boot_id", 40) == boot,
            "media-guest-identity")
    require(len(spec) <= 4096, "media-input-list")
    rows = json.loads(spec)
    os.umask(0o077)
    print("package fixture stage: readonly-inputs-guest-verified", file=sys.stderr, flush=True)
    source, capacity = open_device()
    with source:
        print("package fixture stage: readonly-inputs-device-verified", file=sys.stderr, flush=True)
        extract(source, capacity, GUEST_ROOT, kind, rows)
    print(json.dumps({"readonly_inputs_verified": len(rows)}))


if __name__ == "__main__":
    try:
        guest_extract(*sys.argv[1:])
    except (OSError, TypeError, ValueError):
        raise SystemExit("fixed read-only package inputs rejected") from None
