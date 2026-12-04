"""Acquire and inspect the exact Noble OVS rehearsal packages without installing them."""

import argparse
from contextlib import contextmanager
import hashlib
import json
import lzma
import os
from pathlib import Path
import platform
import re
import subprocess
import sys
import tarfile
import tempfile

from ubuntu_ovs_debs import MAX_DEB, MAX_TAR, SHA256, payload_files, unique_object
from ubuntu_qemu_pilot import ARCHIVE, SNAPSHOT, command, digest, fetch, package_metadata, require


NATIVE_MACHINE = {"amd64": "x86_64", "arm64": "aarch64"}
DEB_ARCHIVE = {"amd64": "https://archive.ubuntu.com/ubuntu", "arm64": "https://ports.ubuntu.com/ubuntu-ports"}
REVIEWED_SNAPSHOT = "20261126T000000Z"
SIGNER = "F6ECB3762474EDA9D21B7022871920D1991BC93C"
KEYRING = Path("/usr/share/keyrings/ubuntu-archive-keyring.gpg")
SLOTS = {
    "amd64": {"prior": ("noble-security", "3.3.0-1ubuntu3.2"), "candidate": ("noble-updates", "3.3.9-0ubuntu0.24.04.1")},
    "arm64": {"prior": ("noble", "3.3.0-1ubuntu1"), "candidate": ("noble-updates", "3.3.9-0ubuntu0.24.04.1")},
}
INRELEASE_SHA256 = {
    "noble": "cdb2f31d809f589719a53c6ad15f255b27569c4059542ada282aaa21b8e164b0",
    "noble-security": "30fbda69216415bb7bb81c47934183f33f0796ff10a83f76d901ed93e0d8b7b6",
    "noble-updates": "7853b02fa797680214b771bcbadc170513350705f6dd8b4ac783dcbbc4dead05",
}
PACKAGES = ("openvswitch-common", "openvswitch-switch")
STOCK_APT_PACKAGES = (*PACKAGES, "python3-openvswitch")
STOCK_IMAGE_FIELDS = ("Package", "Architecture", "Version", "Source", "Pre-Depends", "Depends",
                      "Conflicts", "Breaks", "Replaces", "Provides", "Recommends", "Suggests", "Multi-Arch")
STOCK_PYTHON_PINS = {
    "amd64": {
        "3.3.0-1ubuntu3.2": (1031194, "5c1a0cb7286c3d40878f985a4215e9e5bf7b89a97df64771e2e7573f14458378"),
        "3.3.9-0ubuntu0.24.04.1": (1033930, "7b19b7fd243c13ddf97adc57caf59510da549778072ea1b90e65109df71ceb91"),
    },
    "arm64": {
        "3.3.0-1ubuntu1": (1026458, "16905933421ecf32ad0b45babc2d8c3fb819da0f5165d2b126e113b675479078"),
        "3.3.9-0ubuntu0.24.04.1": (1030954, "ed1aa87526344a2eebea3bb7a7f5b4bb705c3f606e833d815b1d98c219fb29dd"),
    },
}
MAX_RELEASE = 512 << 10
MAX_INDEX = 12 << 20
MAX_OPEN_INDEX = 32 << 20
INDEX_FALLBACK_TIMEOUT = 60
# curl connection, partial, HTTP, timeout, empty reply and stream errors.
CURL_TRANSFER_ERRORS = frozenset((7, 18, 22, 28, 52, 55, 56, 92))


def require_native_host(arch):
    require(sys.platform == "linux" and os.geteuid() != 0 and os.uname().machine == NATIVE_MACHINE[arch],
            "rehearsal requires the matching unprivileged Linux architecture")
    distro = platform.freedesktop_os_release()
    require((distro.get("ID"), distro.get("VERSION_ID")) == ("ubuntu", "24.04"), "rehearsal requires Ubuntu 24.04")


def release_index(release, pocket, arch):
    def one(field):
        values = re.findall(rf"(?m)^{re.escape(field)}: ([^\r\n]+)$", release)
        require(len(values) == 1, f"missing or duplicate signed Release field {field}")
        return values[0]

    require((one("Origin"), one("Suite"), one("Codename")) == ("Ubuntu", pocket, "noble") and
            arch in one("Architectures").split() and "main" in one("Components").split(), "signed Ubuntu pocket differs")
    sections = re.findall(r"(?m)^SHA256:\n((?:[ \t].+\n)+)", release)
    require(len(sections) == 1, "missing or duplicate signed SHA-256 section")
    result = {}
    package_path = f"main/binary-{arch}/Packages"
    for path, maximum in ((package_path, MAX_OPEN_INDEX), (package_path + ".xz", MAX_INDEX)):
        lines = [line.split() for line in sections[0].splitlines() if line.split()[-1:] == [path]]
        require(len(lines) == 1 and len(lines[0]) == 3, "missing or duplicate signed Packages identity")
        sha, count, _ = lines[0]
        require(SHA256.fullmatch(sha) and re.fullmatch(r"[1-9][0-9]{0,8}", count) and int(count) <= maximum,
                "signed Packages identity exceeds its bound")
        result[path] = {"sha256": sha, "size": int(count)}
    return result


def stock_control_fields(document):
    fields = {}
    current = ""
    for line in document.rstrip("\r\n").splitlines():
        if line.startswith((" ", "\t")):
            require(current not in STOCK_IMAGE_FIELDS, "unexpected folded stock package control field")
            continue
        field, separator, value = line.partition(":")
        require(separator and re.fullmatch(r"[A-Za-z0-9-]+", field) and field not in fields,
                "invalid or duplicate stock package control field")
        current = field
        fields[field] = value.strip()
    return {name: fields[name] for name in STOCK_IMAGE_FIELDS if name in fields}


def selected_packages(document, version, arch, *, stock_apt=False):
    found = {name: [] for name in STOCK_APT_PACKAGES if stock_apt or name in PACKAGES}
    for stanza in document.split("\n\n"):
        names = re.findall(r"(?m)^Package: (\S+)$", stanza)
        if not any(name in found for name in names):
            continue
        require(len(names) == 1, "duplicate Package identity in signed OVS stanza")
        fields = [line.partition(": ")[0] for line in stanza.splitlines() if line and not line.startswith((" ", "\t"))]
        require(len(fields) == len(set(fields)), "duplicate fields in signed OVS package stanza")
        name = names[0]
        metadata = package_metadata(stanza, name, version, arch)
        if stock_apt:
            metadata["control"] = stock_control_fields(stanza)
        found[name].append(metadata)
    for name, candidates in found.items():
        expected = f"pool/main/o/openvswitch/{name}_{version}_{arch}.deb"
        require(len(candidates) == 1 and candidates[0]["archive_filename"] == expected and
                candidates[0]["source"].partition(" ")[0] == "openvswitch", "signed OVS package, version or source pathname differs")
    return {name: candidates[0] for name, candidates in found.items()}


def verify_stock_python_pin(arch, package):
    require((package["size"], package["sha256"]) == STOCK_PYTHON_PINS[arch].get(package["version"]),
            "stock Python package differs from the reviewed native digest")


def stock_package_record(package, control_output):
    require(stock_control_fields(control_output) == package["control"],
            "stock DEB control fields differ from the authenticated index")
    return {**package["control"], "Filename": package["archive_filename"], "Size": package["size"],
            "SHA256": package["sha256"], "control_and_payload_sha256_verified": True}


@contextmanager
def open_deb_payload(path, name, version, directory, arch):
    import resource

    fields = command(["/usr/bin/dpkg-deb", "--show", "--showformat=${Package}\t${Architecture}\t${Version}\n", str(path)], directory)
    require(fields == f"{name}\t{arch}\t{version}\n", "acquired DEB control identity differs from its index")

    def restrict_output():
        resource.setrlimit(resource.RLIMIT_FSIZE, (MAX_TAR, MAX_TAR))

    with tempfile.TemporaryFile(dir=directory) as expanded:
        subprocess.run(["/usr/bin/dpkg-deb", "--fsys-tarfile", str(path)], cwd=directory, stdin=subprocess.DEVNULL,
                       stdout=expanded, stderr=subprocess.DEVNULL, check=True, timeout=30, preexec_fn=restrict_output)
        expanded.seek(0)
        with tarfile.open(fileobj=expanded, mode="r:") as archive:
            yield archive


def inspect_deb(path, name, version, directory, arch):
    with open_deb_payload(path, name, version, directory, arch) as archive:
        return inspect_payload(archive, name, arch)


def inspect_payload(archive, package, arch):
    files = {}
    for path, blob in payload_files(archive, package, arch):
        item = {"sha256": hashlib.sha256(blob).hexdigest(), "size": len(blob)}
        if path == "vswitch.ovsschema":
            schema = json.loads(blob, object_pairs_hook=unique_object)
            version = schema.get("version")
            require(isinstance(version, str) and re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", version) and
                    {"Open_vSwitch", "Bridge", "Port", "Interface"} <= set(schema["tables"]), "unexpected packaged OVS schema")
            item["version"] = version
        files[path] = item
    return files


class SnapshotTransportError(RuntimeError):
    """The fixed Ubuntu Snapshot object could not be transferred."""


def snapshot_fetch(resource, destination, maximum, coordinate, *, timeout=510):
    try:
        fetch(f"{ARCHIVE}/{resource}", destination, maximum, timeout=timeout)
    except subprocess.TimeoutExpired as error:
        raise SnapshotTransportError(f"{coordinate}: {resource} download timed out") from error
    except RuntimeError as error:
        if not isinstance(error.__cause__, subprocess.CalledProcessError):
            raise
        code = error.__cause__.returncode
        message = f"{coordinate}: {resource} transfer failed (curl {code})"
        if code not in CURL_TRANSFER_ERRORS:
            raise RuntimeError(message) from error
        raise SnapshotTransportError(message) from error


def acquire_signed_index(directory, release, pocket, arch, coordinate):
    index = release_index(release, pocket, arch)
    package_path = f"main/binary-{arch}/Packages"
    compressed, uncompressed = index[package_path + ".xz"], index[package_path]
    packed = directory / "Packages.xz"
    source = f"dists/{pocket}"
    try:
        snapshot_fetch(f"{source}/{package_path}.xz", packed, compressed["size"], coordinate)
    except SnapshotTransportError as error:
        if re.findall(r"(?m)^Acquire-By-Hash: ([^\r\n]+)$", release) != ["yes"]:
            raise
        packed.unlink(missing_ok=True)
        alternative = f"{source}/main/binary-{arch}/by-hash/SHA256/{compressed['sha256']}"
        print(f"Noble snapshot {error}. Trying the signed by-hash index.", file=sys.stderr, flush=True)
        snapshot_fetch(alternative, packed, compressed["size"], coordinate, timeout=INDEX_FALLBACK_TIMEOUT)
    require(packed.stat().st_size == compressed["size"] and digest(packed) == compressed["sha256"],
            "signed compressed Packages differs")
    with lzma.open(packed, "rb") as stream:
        raw = stream.read(uncompressed["size"] + 1)
    require(len(raw) == uncompressed["size"] and hashlib.sha256(raw).hexdigest() == uncompressed["sha256"],
            "signed clear Packages differs")
    return index, raw


def acquire_signed_deb(path, package, arch, coordinate):
    resource = package["archive_filename"]
    maximum = min(MAX_DEB, package["size"])
    try:
        snapshot_fetch(resource, path, maximum, coordinate)
    except SnapshotTransportError as error:
        path.unlink(missing_ok=True)
        print(f"Noble snapshot {error}. Trying the same DEB in the Ubuntu archive pool.", file=sys.stderr, flush=True)
        fetch(f"{DEB_ARCHIVE[arch]}/{resource}", path, maximum, timeout=60)
    require(path.stat().st_size == package["size"] and digest(path) == package["sha256"],
            "downloaded OVS DEB differs from signed index")


def acquire_slot(directory, pocket, version, arch, *, stock_apt=False):
    coordinate = f"{arch}/{directory.name}/{pocket}"
    signed, body = directory / "InRelease", directory / "Release"
    snapshot_fetch(f"dists/{pocket}/InRelease", signed, MAX_RELEASE, coordinate)
    signed_digest = digest(signed)
    require(signed_digest == INRELEASE_SHA256[pocket], "reviewed exact InRelease bytes differ")
    status = command(["/usr/bin/gpgv", "--homedir", str(directory), "--status-fd", "1", "--keyring", str(KEYRING), "--output",
                      str(body), str(signed)], directory, timeout=20)
    signers = [line.split()[2] for line in status.splitlines() if line.startswith("[GNUPG:] VALIDSIG ")]
    require(signers == [SIGNER] and 0 < body.stat().st_size <= MAX_RELEASE, "reviewed Ubuntu archive signer differs")
    index, raw = acquire_signed_index(directory, body.read_text(encoding="utf-8"), pocket, arch, coordinate)
    packages = selected_packages(raw.decode("utf-8"), version, arch, stock_apt=stock_apt)
    if stock_apt:
        verify_stock_python_pin(arch, packages["python3-openvswitch"])
    stock = {}
    for name, package in packages.items():
        path = directory / (name + ".deb")
        acquire_signed_deb(path, package, arch, coordinate)
        if stock_apt:
            control = command(["/usr/bin/dpkg-deb", "--field", str(path)], directory, timeout=10)
            stock[name] = stock_package_record(package, control)
            del package["control"]
        if name in PACKAGES:
            package["payload"] = inspect_deb(path, name, version, directory, arch)
    body.unlink()
    return ({"pocket": pocket, "version": version, "inrelease_sha256": signed_digest, "signer": SIGNER,
             "package_indexes": index, "packages": {name: packages[name] for name in PACKAGES}}, stock)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=NATIVE_MACHINE, required=True)
    parser.add_argument("--output", type=Path, required=True, help="new acquisition directory under a private owner directory")
    parser.add_argument("--retain-stock-apt-inputs", action="store_true",
                        help="verify and retain all native stock APT rehearsal inputs")
    args = parser.parse_args()
    require_native_host(args.arch)
    require(KEYRING.is_file(), "Ubuntu archive keyring unavailable")
    require(SNAPSHOT == REVIEWED_SNAPSHOT and ARCHIVE == f"https://snapshot.ubuntu.com/ubuntu/{REVIEWED_SNAPSHOT}",
            "OVS rehearsal uses the exact reviewed Noble snapshot")
    output = args.output.absolute()
    parent = output.parent
    require(parent.resolve(strict=True) == parent and parent.stat().st_uid == os.geteuid() and
            parent.stat().st_mode & 0o077 == 0 and not os.path.lexists(output), "use a new destination under a private owner directory")
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="noble-ovs-transition-", dir=parent) as temp:
        prepared = Path(temp) / "prepared"
        prepared.mkdir(mode=0o700)
        evidence = {}
        stock_slots = {}
        for slot, identity in SLOTS[args.arch].items():
            directory = prepared / slot
            directory.mkdir(mode=0o700)
            evidence[slot], stock = acquire_slot(directory, *identity, args.arch, stock_apt=args.retain_stock_apt_inputs)
            if args.retain_stock_apt_inputs:
                stock_slots[slot] = {**evidence[slot], "packages": stock}
        schema_key = ("openvswitch-switch", "vswitch.ovsschema")
        schema_a, schema_b = (evidence[slot]["packages"][schema_key[0]]["payload"][schema_key[1]] for slot in SLOTS[args.arch])
        manifest = {"scope": "signed-ovs-rehearsal-inputs-only", "snapshot": SNAPSHOT, "architecture": args.arch, "slots": evidence,
                    "schema_bytes_equal": schema_a["sha256"] == schema_b["sha256"]}
        data = (json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode("ascii")
        (prepared / "manifest.json").write_bytes(data)
        if args.retain_stock_apt_inputs:
            stock_manifest = {
                "scope": "signed-noble-stock-apt-inputs-only", "format": 1, "snapshot": SNAPSHOT,
                "architecture": args.arch, "slots": stock_slots, "daemon_input_manifest_sha256": hashlib.sha256(data).hexdigest(),
                "installed_dpkg_status_observed": False, "dependency_closure_observed": False,
            }
            (prepared / "stock-apt-inputs.json").write_text(
                json.dumps(stock_manifest, indent=2, sort_keys=True) + "\n", encoding="ascii")
        require(not os.path.lexists(output), "destination appeared during acquisition")
        prepared.rename(output)
        sys.stdout.buffer.write(data)


if __name__ == "__main__":
    try:
        main()
    except (KeyError, OSError, RuntimeError, ValueError, subprocess.SubprocessError, tarfile.TarError, lzma.LZMAError) as error:
        sys.exit(f"Noble OVS rehearsal input unavailable: {error}")
