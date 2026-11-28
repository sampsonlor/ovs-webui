"""Stage reviewed Ubuntu or Debian OVS runtime files inside the marked guest."""

from pathlib import Path, PurePosixPath
import hashlib
import json
import os
import platform
import re
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile


BINARIES = {
    "openvswitch-switch": {"usr/bin/ovs-vsctl": "bin/ovs-vsctl",
                          "usr/lib/openvswitch-switch/ovs-vswitchd": "bin/ovs-vswitchd"},
    "openvswitch-common": {**{f"usr/bin/{name}": f"bin/{name}" for name in
                              ("ovs-appctl", "ovs-ofctl", "ovsdb-tool")},
                           "usr/sbin/ovsdb-server": "bin/ovsdb-server"},
}
SCHEMA = "usr/share/openvswitch/vswitch.ovsschema"
LIBRARIES = {
    "libunbound8": "libunbound.so.8",
    "libxdp1": "libxdp.so.1",
    "libevent-2.1-7t64": "libevent-2.1.so.7",
}
ARCH = {"amd64": ("x86_64", "x86_64-linux-gnu", 62), "arm64": ("aarch64", "aarch64-linux-gnu", 183)}
RELEASES = {"ubuntu": "24.04", "debian": "13"}
RUNTIME = "offline-ovs"
TOOLS = frozenset(PurePosixPath(destination).name for files in BINARIES.values() for destination in files.values())
MAX_MANIFEST = 16 << 10
MAX_DEB = 16 << 20
MAX_TAR = 32 << 20
MAX_MEMBER = 8 << 20
SHA256 = re.compile(r"[a-f0-9]{64}")
VERSION = re.compile(r"[0-9][a-zA-Z0-9.+:~\-]{0,95}")


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def unique_object(pairs):
    table = dict(pairs)
    require(len(table) == len(pairs), "duplicate keys in offline OVS manifest")
    return table


def reviewed_manifest(blob, digest, arch, distribution="ubuntu"):
    require(distribution in RELEASES and arch in ARCH and SHA256.fullmatch(digest) and 0 < len(blob) <= MAX_MANIFEST and
            hashlib.sha256(blob).hexdigest() == digest, "offline OVS manifest size or SHA-256 differs")
    doc = json.loads(blob, object_pairs_hook=unique_object)
    require(isinstance(doc, dict) and set(doc) == {"distribution", "release", "architecture", "packages"} and
            (doc["distribution"], doc["release"], doc["architecture"]) == (distribution, RELEASES[distribution], arch),
            "offline OVS manifest platform differs")
    packages = doc["packages"]
    expected = set(BINARIES) | LIBRARIES.keys()
    require(isinstance(packages, dict) and packages.keys() == expected,
            "offline OVS manifest package set differs")
    for details in packages.values():
        require(isinstance(details, dict) and set(details) == {"version", "sha256"} and
                isinstance(details["version"], str) and VERSION.fullmatch(details["version"]) and
                isinstance(details["sha256"], str) and SHA256.fullmatch(details["sha256"]),
                "invalid offline OVS package identity")
    require(packages["openvswitch-common"]["version"] == packages["openvswitch-switch"]["version"],
            "offline OVS package versions differ")
    return packages


def payload_files(archive, package, arch):
    members = {}
    for entry in archive:
        key = entry.name.removeprefix("./")
        require(len(members) < 4096 and key not in members, "too many or repeated offline OVS archive members")
        members[key] = entry
    triplet, machine = ARCH[arch][1:]
    if package in LIBRARIES:
        soname = LIBRARIES[package]
        candidates = [f"{prefix}/{triplet}/{soname}" for prefix in ("usr/lib", "lib")]
        matches = [name for name in candidates if name in members]
        require(len(matches) == 1, "offline OVS archive requires one library SONAME")
        source = matches[0]
        if members[source].issym():
            link = members[source].linkname
            require(re.fullmatch(re.escape(soname) + r"(?:\.[0-9]+)+", link), "unsafe offline OVS library symlink")
            source = str(PurePosixPath(source).with_name(link))
        selected = {source: f"lib/{soname}"}
    else:
        selected = BINARIES[package].copy()
        if package == "openvswitch-switch":
            selected[SCHEMA] = "vswitch.ovsschema"
    for source, destination in selected.items():
        entry = members.get(source)
        require(entry is not None and entry.type in (tarfile.REGTYPE, tarfile.AREGTYPE) and entry.uid == entry.gid == 0 and
                entry.mode & 0o7022 == 0 and 0 < entry.size <= MAX_MEMBER,
                "offline OVS archive is missing an exact regular payload file")
        with archive.extractfile(entry) as stream:
            blob = stream.read()
        require(len(blob) == entry.size, "offline OVS payload is truncated")
        if destination == "vswitch.ovsschema":
            require(json.loads(blob).get("name") == "Open_vSwitch", "offline OVS schema identity differs")
        else:
            require(len(blob) >= 64 and blob.startswith(b"\x7fELF\x02\x01\x01") and
                    int.from_bytes(blob[18:20], "little") == machine,
                    "offline OVS binary architecture differs")
        yield destination, blob


def stage_package(path, package, details, arch, destination):
    import resource

    env = {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C", "TMPDIR": str(destination)}
    expected = "\t".join((package, arch, details["version"]))
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode) and info.st_mode & 0o777 == 0o600 and info.st_uid == info.st_gid == 0 and
            info.st_nlink == 1 and 0 < info.st_size <= MAX_DEB and
            hashlib.sha256(path.read_bytes()).hexdigest() == details["sha256"], "guest offline OVS package differs")
    fields = subprocess.run(["/usr/bin/dpkg-deb", "--show", "--showformat=${Package}\t${Architecture}\t${Version}", str(path)],
                            cwd=destination, env=env, stdin=subprocess.DEVNULL, check=True, timeout=15, capture_output=True)
    require(fields.stdout == expected.encode(), "offline OVS package metadata differs")

    def limit_output():
        resource.setrlimit(resource.RLIMIT_FSIZE, (MAX_TAR, MAX_TAR))

    with tempfile.TemporaryFile(dir=destination) as tar:
        subprocess.run(["/usr/bin/dpkg-deb", "--fsys-tarfile", str(path)], cwd=destination, env=env,
                       stdin=subprocess.DEVNULL, stdout=tar, stderr=subprocess.DEVNULL, timeout=30, check=True,
                       preexec_fn=limit_output)
        tar.seek(0)
        with tarfile.open(fileobj=tar, mode="r:") as archive:
            for file, blob in payload_files(archive, package, arch):
                with (destination / file).open("xb") as output:
                    output.write(blob)
                    if file.startswith("bin/"):
                        os.fchmod(output.fileno(), 0o700)


def selected_command(root, args, env):
    runtime = root / RUNTIME
    if args[0] in TOOLS and os.path.lexists(runtime):
        executable = runtime / "bin" / args[0]
        for path in (runtime, executable.parent, runtime / "lib"):
            info = path.lstat()
            require(stat.S_ISDIR(info.st_mode) and info.st_uid == info.st_gid == 0 and
                    stat.S_IMODE(info.st_mode) == 0o700, "untrusted staged offline OVS runtime")
        info = executable.lstat()
        require(stat.S_ISREG(info.st_mode) and info.st_uid == info.st_gid == 0 and info.st_nlink == 1 and
                stat.S_IMODE(info.st_mode) == 0o700, "untrusted staged offline OVS executable")
        return [str(executable), *args[1:]], {**env, "LD_LIBRARY_PATH": str(runtime / "lib")}
    return args, env


def main(nonce, boot, arch, checksum, distribution="ubuntu"):
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    from provision_dummy_ovs import BOOT_ID, PATH, STATE, guard, private_dir, regular

    guard(nonce)
    script = STATE / "launcher/tests/packaging/ubuntu_ovs_debs.py"
    require(Path(__file__).resolve() == script and regular(script, 0o600), "untrusted offline OVS preparation script")
    require(distribution in RELEASES, "unsupported offline OVS distribution")
    distro = platform.freedesktop_os_release()
    require((distro.get("ID"), distro.get("VERSION_ID"), platform.machine(), BOOT_ID.read_text().strip()) ==
            (distribution, RELEASES[distribution], ARCH[arch][0], boot), "offline OVS preparation requires the same marked native guest boot")
    require(not shutil.which("ovs-vsctl", path=PATH) and
            not any(os.path.lexists(path) for path in ("/etc/openvswitch/conf.db", "/run/openvswitch/db.sock", STATE / RUNTIME)),
            "offline OVS preparation requires a guest without distribution OVS or prior fixture staging")
    inputs = STATE / "artifacts"
    manifest = inputs / f"{distribution}-ovs.json"
    require(private_dir(inputs) and regular(manifest, 0o600) and manifest.stat().st_size <= MAX_MANIFEST,
            "untrusted guest offline OVS manifest")
    packages = reviewed_manifest(manifest.read_bytes(), checksum, arch, distribution)
    os.umask(0o077)
    with tempfile.TemporaryDirectory(dir=STATE, prefix="offline-ovs-staging-") as work:
        runtime = Path(work) / RUNTIME
        runtime.mkdir(mode=0o700)
        (runtime / "bin").mkdir(mode=0o700)
        (runtime / "lib").mkdir(mode=0o700)
        for name, details in packages.items():
            stage_package(inputs / f"{name}.deb", name, details, arch, runtime)
        for name in sorted(TOOLS):
            args, env = selected_command(Path(work), [name, "--version"], {"PATH": PATH, "LC_ALL": "C"})
            subprocess.run(args, cwd=runtime, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                           stderr=subprocess.DEVNULL, check=True, timeout=10)
        runtime.rename(STATE / RUNTIME)
    print(json.dumps({f"{distribution}_ovs_debs_sha256": checksum}))


if __name__ == "__main__":
    try:
        main(*sys.argv[1:])
    except (OSError, ValueError, RuntimeError, KeyError, TypeError, subprocess.SubprocessError, tarfile.TarError) as error:
        raise SystemExit(f"offline OVS preparation failed: {error}") from None
