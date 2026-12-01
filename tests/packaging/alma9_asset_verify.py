"""Verify local AlmaLinux 9.9 pilot inputs without installing or running them."""

import argparse
from contextlib import contextmanager
from dataclasses import dataclass
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import struct
import subprocess
import tempfile


NATIVE_ARCH = {"amd64": "x86_64", "arm64": "aarch64"}
IMAGE_BUILD = "20261116"
SIGNATURE_DATE = "2026-11-16"
IMAGE_SHA256 = {
    "amd64": "50e428e36083531995df84302268b95f0bf30db1d5e6b931f73dc40642dd77bb",
    "arm64": "9e492c3b6729991be4bd5500eabc742ae171dd015f1f1dfa1559871c2f6b9b37",
}
ALMA_KEY = "BF18AC2876178908D6E71267D36CB86CB86B3716"
NFV_KEY = "35154228174901BEFA8E69A621465E289D2A76A7"  # gitleaks:allow Public CentOS NFV OpenPGP fingerprint.
KEYS = {"RPM-GPG-KEY-AlmaLinux-9": ALMA_KEY, "RPM-GPG-KEY-CentOS-SIG-NFV": NFV_KEY}
OVS_SHA256 = {
    "amd64": "3a9d4452eb63847f4eeae9004095fb6e44e98c4a230e58deb2f4632b363f5dff",
    "arm64": "e256ffc83552bf8bcec1da67db29c9472d00dff7416973acf830f27643cdf5fd",
}
UNBOUND_SHA256 = {
    "amd64": "46dc2dcbc872b1199ce0674ff0f3863951871f3ee42d5792665576ab693d0b04",
    "arm64": "7df2ce02a13f9c041411dd1e298c756d4d11ff2f0c33249c216af018fe4fa908",
}
POLICY_SHA256 = "daa592148f96506c2009e207d385786c2fa14b92daeb5c46c6fb977304d47ea3"
MAX_METADATA = 64 << 10
MAX_RPM = 16 << 20
MAX_IMAGE = 768 << 20
HEADER_MAGIC = bytes.fromhex("8eade80100000000")
SHA256 = re.compile(r"[a-f0-9]{64}")


@dataclass(frozen=True)
class RPMPin:
    name: str
    version: str
    release: str
    arch: str
    sha256: str
    signer: str

    @property
    def filename(self):
        return f"{self.name}-{self.version}-{self.release}.{self.arch}.rpm"


def rpm_pins(arch):
    native = NATIVE_ARCH[arch]
    return (
        RPMPin("openvswitch3.3", "3.3.4", "107.el9", native, OVS_SHA256[arch], NFV_KEY),
        RPMPin("openvswitch-selinux-extra-policy", "1.0", "30.el9", "noarch", POLICY_SHA256, NFV_KEY),
        RPMPin("unbound-libs", "1.26.1", "1.el9_9", native, UNBOUND_SHA256[arch], ALMA_KEY),
    )


def require(condition, message):
    if not condition:
        raise ValueError(message)


def image_name(arch):
    return f"AlmaLinux-9-GenericCloud-9.9-{IMAGE_BUILD}.{NATIVE_ARCH[arch]}.qcow2"


@contextmanager
def open_asset(path, maximum):
    require(path.resolve(strict=True) == path, f"asset path must be canonical: {path.name}")
    flags = os.O_RDONLY | getattr(os, "O_BINARY", 0) | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
    with os.fdopen(os.open(path, flags), "rb") as stream:
        info = os.fstat(stream.fileno())
        require(stat.S_ISREG(info.st_mode) and 0 < info.st_size <= maximum, f"invalid asset size or type: {path.name}")
        yield stream


def read_asset(path, maximum):
    with open_asset(path, maximum) as stream:
        data = stream.read(maximum + 1)
    require(0 < len(data) <= maximum, f"invalid asset size: {path.name}")
    return data


def verify_image_bytes(path, checksum):
    digest = hashlib.sha256()
    total = 0
    with open_asset(path, MAX_IMAGE) as stream:
        for block in iter(lambda: stream.read(1 << 20), b""):
            total += len(block)
            require(total <= MAX_IMAGE, "AlmaLinux cloud image exceeds its size limit")
            digest.update(block)
    require(digest.hexdigest() == checksum, "AlmaLinux cloud image SHA-256 differs")


def gpg(home, *args):
    command = ["gpg", "--batch", "--no-options", "--no-autostart", "--no-auto-key-retrieve", "--homedir", str(home), *args]
    result = subprocess.run(command, stdin=subprocess.DEVNULL, capture_output=True, timeout=30, check=False)
    require(result.returncode == 0 and len(result.stdout) <= MAX_METADATA, "AlmaLinux input OpenPGP verification failed")
    return result.stdout.decode("utf-8")


def verify_key(listing, expected):
    records = [line.split(":") for line in listing.splitlines()]
    primary = [index for index, row in enumerate(records) if row[0] == "pub"]
    require(len(primary) == 1 and primary[0] + 1 < len(records), "unexpected OpenPGP primary key count")
    fingerprint = records[primary[0] + 1]
    require(fingerprint[0] == "fpr" and len(fingerprint) > 9 and fingerprint[9] == expected,
            "AlmaLinux input OpenPGP key fingerprint differs")


def verify_signature_status(status, expected, date=None):
    valid = [line.split() for line in status.splitlines() if line.startswith("[GNUPG:] VALIDSIG ")]
    require(len(valid) == 1 and len(valid[0]) == 12 and valid[0][2] == valid[0][-1] == expected,
            "AlmaLinux input OpenPGP signer differs")
    require(date is None or valid[0][3] == date, "AlmaLinux cloud signature date differs")


def verify_cloud_metadata(manifest, arch):
    filename = image_name(arch)
    matches = [line.split() for line in manifest.splitlines() if line.split()[-1:] == [filename]]
    require(matches == [[IMAGE_SHA256[arch], filename]], "signed AlmaLinux cloud image record differs")


def rpm_header(blob, start):
    require(blob[start:start + 8] == HEADER_MAGIC and start + 16 <= len(blob), "invalid RPM header prefix")
    count, length = struct.unpack_from(">II", blob, start + 8)
    store = start + 16 + 16 * count
    end = store + length
    require(0 < count <= 4096 and 0 < length <= 2 << 20 and end <= len(blob), "invalid RPM header bounds")
    records = {}
    for cursor in range(start + 16, store, 16):
        tag, kind, offset, size = struct.unpack_from(">IIII", blob, cursor)
        require(offset < length and tag not in records, "invalid or duplicate RPM header tag")
        records[tag] = (kind, store + offset, size)
    return records, end


def rpm_tag(blob, records, end, tag, kind, size=None):
    actual, offset, count = records.get(tag, (-1, end, 0))
    require(actual == kind and (size is None or count == size), "missing or invalid RPM metadata field")
    if kind in (6, 8):
        stop = blob.find(b"\0", offset, min(end, offset + 256))
        require(stop > offset, "invalid RPM string field")
        return blob[offset:stop].decode("ascii")
    width = count if kind == 7 else 4 * count
    require(0 < width <= 8192 and offset + width <= end, "invalid RPM binary field bounds")
    return blob[offset:offset + width]


def rpm_metadata(blob, pin):
    require(blob[:4] == bytes.fromhex("edabeedb"), "invalid RPM file prefix")
    signatures, signature_end = rpm_header(blob, 96)
    unsigned_header = (signature_end + 7) & ~7
    metadata, payload_offset = rpm_header(blob, unsigned_header)
    signature = rpm_tag(blob, signatures, signature_end, 268, 7)
    name, version, release, arch = (rpm_tag(blob, metadata, payload_offset, tag, 6, 1) for tag in (1000, 1001, 1002, 1022))
    require((name, version, release, arch) == (pin.name, pin.version, pin.release, pin.arch), "signed RPM identity differs")
    payload = rpm_tag(blob, metadata, payload_offset, 5092, 8, 1)
    algorithm = rpm_tag(blob, metadata, payload_offset, 5093, 4, 1)
    require(algorithm == struct.pack(">I", 8) and SHA256.fullmatch(payload) and payload_offset < len(blob) and
            hashlib.sha256(memoryview(blob)[payload_offset:]).hexdigest() == payload, "signed RPM payload SHA-256 differs")
    return signature, blob[unsigned_header:payload_offset], payload


def verify_assets(root, arch):
    root = root.resolve(strict=True)
    image_dir = root / "images" / NATIVE_ARCH[arch]
    with tempfile.TemporaryDirectory(prefix="ovs-alma-asset-verify-") as directory:
        home = Path(directory)
        for filename, fingerprint in KEYS.items():
            private_key = home / filename
            private_key.write_bytes(read_asset(root / "keys" / filename, MAX_METADATA))
            verify_key(gpg(home, "--with-colons", "--show-keys", str(private_key)), fingerprint)
            gpg(home, "--import", str(private_key))
        checksum = home / "CHECKSUM"
        signature = home / "CHECKSUM.asc"
        checksum.write_bytes(read_asset(image_dir / checksum.name, MAX_METADATA))
        signature.write_bytes(read_asset(image_dir / signature.name, MAX_METADATA))
        verify_signature_status(gpg(home, "--status-fd", "1", "--verify", str(signature), str(checksum)), ALMA_KEY, SIGNATURE_DATE)
        verify_cloud_metadata(checksum.read_text(encoding="ascii"), arch)
        verify_image_bytes(image_dir / image_name(arch), IMAGE_SHA256[arch])

        packages = []
        for pin in rpm_pins(arch):
            data = read_asset(root / "rpms" / pin.filename, MAX_RPM)
            require(hashlib.sha256(data).hexdigest() == pin.sha256, f"RPM bytes differ: {pin.filename}")
            rpm_signature, header, payload = rpm_metadata(data, pin)
            signed_data = home / "rpm-header"
            detached = home / "rpm-header.sig"
            signed_data.write_bytes(header)
            detached.write_bytes(rpm_signature)
            verify_signature_status(gpg(home, "--status-fd", "1", "--verify", str(detached), str(signed_data)), pin.signer)
            packages.append({"filename": pin.filename, "sha256": pin.sha256, "signer": pin.signer, "payload_sha256": payload})

    return {
        "distribution": "almalinux", "release": "9.9", "architecture": arch, "scope": "reviewed-assets-only",
        "image": {"filename": image_name(arch), "sha256": IMAGE_SHA256[arch], "signer": ALMA_KEY, "signature_date": SIGNATURE_DATE},
        "rpms": packages,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--assets", type=Path, required=True)
    parser.add_argument("--arch", choices=NATIVE_ARCH, required=True)
    args = parser.parse_args()
    print(json.dumps(verify_assets(args.assets, args.arch), indent=2))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.TimeoutExpired) as error:
        raise SystemExit(f"AlmaLinux input verification failed: {error}") from None
