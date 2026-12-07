"""Qualify one Ubuntu 24.04 or Debian 13 package cell on a disposable native GitHub runner."""

import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import platform
import re
import shutil
import subprocess
import sys
import tempfile

from ubuntu_ovs_debs import MAX_DEB, RELEASES, SHA256


REPO = Path(__file__).resolve().parents[2]
IMAGE_DATE = {"amd64": "20261017", "arm64": "20260926"}
SIGNATURE_DATE = {"amd64": "2026-10-17", "arm64": "2026-09-26"}
IMAGE_BASE = "https://cloud-images.ubuntu.com/releases/noble"
IMAGE_SHA256 = {
    "amd64": "04e8f2461a16a44e78a370284471f29616cdd9baf1893df25807b71f985b6c94",
    "arm64": "1d6bffe64b848468ac97f821d369a4846d983de1800ccf6b5ec8853e85cefc55",
}
NATIVE_MACHINE = {"amd64": "x86_64", "arm64": "aarch64"}
CLOUD_KEY = "D2EB44626FDDC30B513D5BB71A5D6C4C7DB87C81"  # gitleaks:allow Public distribution OpenPGP fingerprint.
SNAPSHOT = "20261126T000000Z"
ARCHIVE = f"https://snapshot.ubuntu.com/ubuntu/{SNAPSHOT}"
UBUNTU_PACKAGE_POOL = {"amd64": "https://archive.ubuntu.com/ubuntu", "arm64": "https://ports.ubuntu.com/ubuntu-ports"}
UBUNTU_PRIMARY_ARCHIVE_FILES = "https://launchpad.net/ubuntu/+archive/primary/+files"
# curl connection, partial, HTTP, timeout, empty reply and stream errors.
CURL_TRANSFER_ERRORS = frozenset((7, 18, 22, 28, 52, 55, 56, 92))
PACKAGE_VERSIONS = {
    "openvswitch-switch": "3.3.9-0ubuntu0.24.04.1",
    "openvswitch-common": "3.3.9-0ubuntu0.24.04.1",
    "libunbound8": "1.19.2-1ubuntu3.12",
    "libxdp1": "1.4.2-1ubuntu4",
    "libevent-2.1-7t64": "2.1.12-stable-9ubuntu2.2",
}
DEBIAN_IMAGE_BUILD = "20261123-2671"
DEBIAN_IMAGE_BASE = f"https://cloud.debian.org/images/cloud/trixie/{DEBIAN_IMAGE_BUILD}"
DEBIAN_IMAGE_SHA512 = {
    "amd64": "562a4614952657a6ab8a89cda56eaf1bc85c8dfea51155184267bb6b6361eff215baf6afa2f8c2c8c2bad328ac6c30eead80664286ef4c8538368aeb7f87104f",
    "arm64": "bf83391b5a7b0c6bb33312befe7b092286b719544dd25d62f4acda627841ad192ab252c32d4e756419c276f8ec6e72dae53c917234475bcc687fc7d6fa919e99",
}
DEBIAN_SNAPSHOT = "20261126T000000Z"
DEBIAN_ARCHIVE = f"https://snapshot.debian.org/archive/debian/{DEBIAN_SNAPSHOT}"
DEBIAN_SECURITY = f"https://snapshot.debian.org/archive/debian-security/{DEBIAN_SNAPSHOT}"
DEBIAN_RELEASE_SHA256 = {
    "trixie": "bfacad4ca61899ce20d4a0d439f29339f66541561b67506364efb88e27dee870",
    "trixie-updates": "6b516abb3e822f7fc2ee9a9f5cb9cd816b3f11b48ce5e930318db93d7da30542",
    "trixie-security": "092d249a34e1f705cc3038efbe16f9ae27dd6b9efc84618d2b6ffb0f1c604575",
}
DEBIAN_KEYS = {
    "archive-key-13.asc": "04B54C3CDCA79751B16BC6B5225629DF75B188BD",  # gitleaks:allow Public distribution OpenPGP fingerprint.
    "release-13.asc": "41587F7DB8C774BCCF131416762F67A0B2C39DE4",
    "archive-key-13-security.asc": "5E04A1E3223A19A20706E20F9904613D4CCE68C6",  # gitleaks:allow Public distribution OpenPGP fingerprint.
}
DEBIAN_PACKAGE_VERSIONS = {
    "openvswitch-switch": "3.5.0-1+b1",
    "openvswitch-common": "3.5.0-1+b1",
    "libunbound8": "1.26.2-0+deb13u1",
    "libxdp1": "1.5.4-1",
    "libevent-2.1-7t64": "2.1.13-stable-1~deb13u1",
}
# The frozen trixie and trixie-security indexes contain both exact versions.
# APT reports one archive path for the selected version using source order.
DEBIAN_DUAL_POOL_FAMILIES = {"libunbound8": "u/unbound", "libevent-2.1-7t64": "libe/libevent"}
PRIOR_COMMIT = "33e31ba1d9c8d31e9546e7a9495efa44871b514b"
FIRMWARE_PACKAGE = "qemu-efi-aarch64"
FIRMWARE_VERSION = "2024.02-2ubuntu0.10"
FIRMWARE_FILES = {"code": "AAVMF_CODE.fd", "vars": "AAVMF_VARS.fd"}
FLASH_SIZE = 64 << 20


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def command(args, cwd, *, timeout=30, capture=True, env=None):
    try:
        return subprocess.run(args, cwd=cwd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE if capture else sys.stderr,
                              text=True, encoding="utf-8", check=True, timeout=timeout, env=env).stdout
    except subprocess.CalledProcessError as error:
        raise RuntimeError(f"{Path(args[0]).name} exited with status {error.returncode}") from error


def digest(path, algorithm="sha256"):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, algorithm).hexdigest()


def image_name(arch):
    return f"ubuntu-24.04-server-cloudimg-{arch}.img"


def fetch(url, destination, maximum, *, timeout=510):
    command(["curl", "-q", "--fail", "--silent", "--show-error", "--location", "--proto", "=https",
             "--proto-redir", "=https", "--connect-timeout", "15",
             "--max-time", "240", "--retry", "2", "--max-filesize", str(maximum), "--output", destination.name, url],
            destination.parent, timeout=timeout)
    require(0 < destination.stat().st_size <= maximum, "download outside the pilot size limit")


class SnapshotTransportError(RuntimeError):
    """An exact Ubuntu archive object could not be transferred."""


def fetch_ubuntu_object(origin, resource, destination, maximum, coordinate, *, timeout):
    try:
        fetch(f"{origin}/{resource}", destination, maximum, timeout=timeout)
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


def snapshot_fetch(resource, destination, maximum, coordinate, *, timeout=510):
    fetch_ubuntu_object(ARCHIVE, resource, destination, maximum, coordinate, timeout=timeout)


def acquire_ubuntu_deb(path, package, arch, coordinate, *, timeout=90):
    resource = package["archive_filename"]
    size = package["size"]
    sources = ((ARCHIVE, resource, timeout),
               (UBUNTU_PACKAGE_POOL[arch], resource, 60),
               (UBUNTU_PRIMARY_ARCHIVE_FILES, PurePosixPath(resource).name, 60))
    for origin, filename, deadline in sources:
        try:
            fetch_ubuntu_object(origin, filename, path, size, coordinate, timeout=deadline)
        except SnapshotTransportError as error:
            if origin == UBUNTU_PRIMARY_ARCHIVE_FILES:
                raise
            path.unlink(missing_ok=True)
            print(f"{origin}: {error}. Retrying the same authenticated DEB.", file=sys.stderr, flush=True)
        else:
            break
    require(path.stat().st_size == size and digest(path) == package["sha256"],
            f"{coordinate}: downloaded DEB differs from authenticated index")


def verify_cloud_metadata(manifest, gpg_status, arch):
    signatures = [line.split()[2:4] for line in gpg_status.splitlines() if line.startswith("[GNUPG:] VALIDSIG ")]
    require(signatures == [[CLOUD_KEY, SIGNATURE_DATE[arch]]],
            "Ubuntu image signer or signature date differs")
    filename = image_name(arch)
    entries = [line for line in manifest.splitlines() if line.endswith(f" *{filename}") or line.endswith(f"  {filename}")]
    require(len(entries) == 1 and entries[0].split()[0] == IMAGE_SHA256[arch], "Ubuntu dated image digest differs")


def debian_image_name(arch):
    return f"debian-13-generic-{arch}-{DEBIAN_IMAGE_BUILD}.qcow2"


def verify_debian_cloud_metadata(manifest, arch):
    filename = debian_image_name(arch)
    entries = [line for line in manifest.splitlines() if line.endswith(f" *{filename}") or line.endswith(f"  {filename}")]
    require(len(entries) == 1 and entries[0].split()[0] == DEBIAN_IMAGE_SHA512[arch],
            "Debian dated image digest differs")


def prepare_ubuntu_image_manifest(work, arch):
    print("Verifying the pinned Canonical Ubuntu image", file=sys.stderr, flush=True)
    keyring = work / "gnupg"
    keyring.mkdir(mode=0o700)
    lookup = f"https://keyserver.ubuntu.com/pks/lookup?op=get&search=0x{CLOUD_KEY}"
    fetch(lookup, work / "cloud-key.asc", 128 << 10)
    base = f"{IMAGE_BASE}/release-{IMAGE_DATE[arch]}"
    fetch(base + "/SHA256SUMS", work / "SHA256SUMS", 64 << 10)
    fetch(base + "/SHA256SUMS.gpg", work / "SHA256SUMS.gpg", 16 << 10)
    gpg = ["gpg", "--no-options", "--batch", "--homedir", str(keyring)]
    command(gpg + ["--import", "cloud-key.asc"], work)
    status = command(gpg + ["--no-auto-key-retrieve", "--status-fd=1", "--verify", "SHA256SUMS.gpg", "SHA256SUMS"], work)
    verify_cloud_metadata((work / "SHA256SUMS").read_text(encoding="ascii"), status, arch)
    return base


def prepare_image(work, arch, distribution="ubuntu"):
    if distribution == "debian":
        print("Verifying the pinned Debian generic cloud image", file=sys.stderr, flush=True)
        manifest = work / "SHA512SUMS"
        fetch(DEBIAN_IMAGE_BASE + "/SHA512SUMS", manifest, 64 << 10)
        verify_debian_cloud_metadata(manifest.read_text(encoding="ascii"), arch)
        filename, base, algorithm, checksum = debian_image_name(arch), DEBIAN_IMAGE_BASE, "sha512", DEBIAN_IMAGE_SHA512[arch]
    else:
        base = prepare_ubuntu_image_manifest(work, arch)
        filename, algorithm, checksum = image_name(arch), "sha256", IMAGE_SHA256[arch]
    qcow = work / filename
    fetch(f"{base}/{filename}", qcow, 768 << 20)
    require(digest(qcow, algorithm) == checksum, f"{distribution} cloud image bytes differ")
    image = json.loads(command(["qemu-img", "info", "--output=json", "-f", "qcow2", filename], work))
    data = image.get("format-specific", {}).get("data", {})
    require(image.get("format") == "qcow2" and not image.get("backing-filename") and not data.get("data-file") and
            not image.get("encrypted") and 0 < image.get("virtual-size", 0) <= 8 << 30,
            "cloud image is outside the standalone QCOW2 scope")
    raw = work / f"{distribution}.raw"
    command(["qemu-img", "convert", "-f", "qcow2", "-O", "raw", "-S", "4k", filename, raw.name], work, timeout=180)
    qcow.unlink()
    return raw


def package_metadata(output, name, expected_version, arch, distribution="ubuntu"):
    stanzas = []
    for stanza in output.strip().split("\n\n"):
        fields = dict(line.split(": ", 1) for line in stanza.splitlines() if re.match(r"^[A-Za-z0-9-]+: ", line))
        if fields.get("Package") == name and fields.get("Architecture") == arch:
            stanzas.append(fields)
    require(len(stanzas) == 1, f"{name} does not select one native archive package")
    fields = stanzas[0]
    version, checksum, size = fields["Version"], fields["SHA256"], int(fields["Size"])
    archive_filename = fields["Filename"]
    filename = PurePosixPath(archive_filename)
    path_matches = (filename.parts[:2] == ("pool", "main") and ".." not in filename.parts and
                    filename.name.endswith(f"_{arch}.deb"))
    if distribution == "ubuntu":
        path_matches = (path_matches and archive_filename == filename.as_posix() and
                        re.fullmatch(r"pool/main/(?:[a-zA-Z0-9][a-zA-Z0-9.+_~-]*/)+[a-zA-Z0-9][a-zA-Z0-9.+_~-]*\.deb",
                                     archive_filename))
    if distribution == "debian" and name in DEBIAN_DUAL_POOL_FAMILIES:
        family = DEBIAN_DUAL_POOL_FAMILIES[name]
        suffix = f"{family}/{name}_{expected_version}_{arch}.deb"
        path_matches = (archive_filename in {f"pool/main/{suffix}", f"pool/updates/main/{suffix}"} and
                        fields.get("Source", "").partition(" ")[0] == family.rsplit("/", 1)[1])
    require(version == expected_version and SHA256.fullmatch(checksum) and 0 < size <= MAX_DEB and
            path_matches, f"{name} archive identity differs")
    return {"version": version, "sha256": checksum, "size": size, "archive_filename": str(filename),
            "source": fields.get("Source", name)}


def ubuntu_sources(arch, *, firmware_only=False):
    suites = "noble-updates" if firmware_only else "noble noble-updates"
    return f"""Types: deb
URIs: {ARCHIVE}/
Suites: {suites}
Components: main
Architectures: {arch}
Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg
Check-Valid-Until: no
"""


def verify_debian_key(listing, fingerprint):
    records = [line.split(":") for line in listing.splitlines()]
    certificates = [row for row in records if row[0] == "pub"]
    fingerprints = [row[9] for row in records if row[0] == "fpr" and len(row) > 9]
    require(len(certificates) == 1 and fingerprints and fingerprints[0] == fingerprint,
            "Debian archive key fingerprint differs")


def debian_sources(work, arch):
    gnupg = work / "debian-keys"
    gnupg.mkdir(mode=0o700)
    for filename, fingerprint in DEBIAN_KEYS.items():
        key = gnupg / filename
        fetch(f"https://ftp-master.debian.org/keys/{filename}", key, 64 << 10)
        listing = command(["gpg", "--no-options", "--batch", "--homedir", str(gnupg), "--with-colons",
                           "--show-keys", "--fingerprint", str(key)], work)
        verify_debian_key(listing, fingerprint)
    main_keys = " ".join(str(gnupg / filename) for filename in ("archive-key-13.asc", "release-13.asc"))
    security_key = gnupg / "archive-key-13-security.asc"
    return f"""Types: deb
URIs: {DEBIAN_ARCHIVE}/
Suites: trixie trixie-updates
Components: main
Architectures: {arch}
Signed-By: {main_keys}
Check-Valid-Until: no

Types: deb
URIs: {DEBIAN_SECURITY}/
Suites: trixie-security
Components: main
Architectures: {arch}
Signed-By: {security_key}
Check-Valid-Until: no
"""


def verify_debian_release_files(lists):
    for suite, checksum in DEBIAN_RELEASE_SHA256.items():
        files = list(lists.glob(f"*_dists_{suite}_InRelease"))
        require(len(files) == 1 and digest(files[0]) == checksum, f"Debian {suite} snapshot metadata differs")


def download_archive_packages(work, arch, distribution, sources_text, versions):
    print(f"Authenticating the {distribution} archive snapshot for {arch}", file=sys.stderr, flush=True)
    apt = work / f"apt-{distribution}"
    for path in ("lists/partial", "cache/archives/partial"):
        (apt / path).mkdir(parents=True)
    sources = apt / "packages.sources"
    sources.write_text(sources_text, encoding="ascii")
    # The fixed historical snapshot can be older than Valid-Until. APT still
    # verifies InRelease and all package-index signatures and checksums.
    apt_config = apt / "apt.conf"
    apt_config.write_text('Dir::Etc::parts "-";\nDir::Etc::main "/dev/null";\n', encoding="ascii")
    status = apt / "status"
    status.touch()
    env = {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C", "HOME": str(apt), "APT_CONFIG": str(apt_config)}
    retries = 5 if distribution == "ubuntu" else 2
    opts = ["-o", "Dir::Etc::sourceparts=-", "-o", f"Dir::Etc::sourcelist={sources}",
            "-o", f"Dir::State::lists={apt / 'lists'}", "-o", f"Dir::State::status={status}", "-o", f"Dir::Cache={apt / 'cache'}",
            "-o", "APT::Get::AllowUnauthenticated=false", "-o", "Acquire::AllowInsecureRepositories=false",
            "-o", "Acquire::AllowDowngradeToInsecureRepositories=false", "-o", "Acquire::Languages=none",
            "-o", f"Acquire::Retries={retries}", "-o", "Acquire::https::Timeout=25"]
    command(["apt-get", *opts, "-o", "APT::Update::Error-Mode=any", "update"], apt, timeout=240, capture=False, env=env)
    if distribution == "debian":
        verify_debian_release_files(apt / "lists")
    packages = {}
    for name, version in versions.items():
        package_arch = "all" if name == FIRMWARE_PACKAGE else arch
        spec = f"{name}={version}" if package_arch == "all" else f"{name}:{arch}={version}"
        metadata = command(["apt-cache", *opts, "--no-all-versions", "show", spec], apt, env=env)
        fields = package_metadata(metadata, name, version, package_arch, distribution)
        download = apt / name
        download.mkdir()
        if distribution == "ubuntu":
            payload = download / PurePosixPath(fields["archive_filename"]).name
            acquire_ubuntu_deb(payload, fields, arch, f"{arch}/{name}")
        else:
            command(["apt-get", *opts, "download", spec], download, timeout=90, capture=False, env=env)
            [payload] = download.glob("*.deb")
            require(payload.stat().st_size == fields["size"] and digest(payload) == fields["sha256"],
                    f"{name} downloaded bytes differ from the authenticated index")
        payload.rename(work / f"{name}.deb")
        packages[name] = fields
    return packages


def prepare_dependencies(work, arch, distribution="ubuntu"):
    if distribution == "debian":
        packages = download_archive_packages(work, arch, distribution, debian_sources(work, arch), DEBIAN_PACKAGE_VERSIONS)
        firmware = None
        if arch == "arm64":
            assets = download_archive_packages(work, arch, "ubuntu", ubuntu_sources(arch, firmware_only=True),
                                               {FIRMWARE_PACKAGE: FIRMWARE_VERSION})
            firmware = assets[FIRMWARE_PACKAGE]
    else:
        versions = PACKAGE_VERSIONS if arch == "amd64" else {**PACKAGE_VERSIONS, FIRMWARE_PACKAGE: FIRMWARE_VERSION}
        packages = download_archive_packages(work, arch, distribution, ubuntu_sources(arch), versions)
        firmware = packages.pop(FIRMWARE_PACKAGE, None)
    manifest = work / f"{distribution}-ovs.json"
    manifest.write_text(json.dumps({"distribution": distribution, "release": RELEASES[distribution], "architecture": arch,
                                    "packages": {name: {key: fields[key] for key in ("version", "sha256")}
                                                 for name, fields in packages.items()}}, indent=2) + "\n", encoding="ascii")
    return manifest, packages, firmware


def stage_firmware(work, metadata):
    package = work / f"{FIRMWARE_PACKAGE}.deb"
    require(digest(package) == metadata["sha256"], "Ubuntu UEFI package bytes differ")
    args = []
    evidence = {"package": {"name": FIRMWARE_PACKAGE, **metadata}}
    with tempfile.TemporaryDirectory(prefix="aavmf-", dir=work) as folder:
        firmware_root = Path(folder)
        # Extract only to this private host directory. No package installation
        # or invocation of package scripts is needed to read the two files.
        command(["dpkg-deb", "--extract", str(package), str(firmware_root)], work, timeout=60)
        aavmf = firmware_root / "usr/share/AAVMF"
        require(aavmf.resolve(strict=True) == aavmf, "untrusted Ubuntu UEFI directory")
        for kind, filename in FIRMWARE_FILES.items():
            source = (aavmf / filename).resolve(strict=True)
            require(source.parent == aavmf and source.is_file() and source.stat().st_size == FLASH_SIZE,
                    "Ubuntu UEFI firmware asset differs from the matched 64 MiB flash pair")
            payload = work / filename
            shutil.copyfile(source, payload)
            checksum = digest(payload)
            args.extend((f"--firmware-{kind}", str(payload), f"--firmware-{kind}-sha256", checksum))
            evidence[kind] = {"filename": filename, "sha256": checksum}
    require(evidence["code"]["sha256"] != evidence["vars"]["sha256"], "Ubuntu UEFI code and variable store must differ")
    return args, evidence


def package_filename(version, arch, kind):
    return {
        "deb": f"ovs-webui_{version}-1_{arch}.deb",
        "rpm": f"ovs-webui-{version}-1.{NATIVE_MACHINE[arch]}.rpm",
        "tar": f"ovs-webui-{version}-1-linux-{arch}.tar.gz",
    }[kind]


def package_pair(root, commit, arch, kind):
    require(kind in ("deb", "rpm", "tar"), "unsupported Linux pilot package format")
    pair_path = root / "pair.json"
    require(re.fullmatch("[a-f0-9]{40}", commit) and commit != PRIOR_COMMIT and
            pair_path.resolve() == pair_path and pair_path.is_file() and pair_path.stat().st_size <= 32 << 10,
            "invalid package pair path or candidate commit")
    doc = json.loads(pair_path.read_bytes())
    require(doc["architecture"] == arch and doc["release"] == 1, "package pair architecture or release differs")
    pair = {}
    for slot, sha, version in (("prior", PRIOR_COMMIT, "0.1.0"), ("candidate", commit, "0.1.1")):
        metadata = doc["packages"][slot]
        artifact = metadata["formats"][kind]
        filename = package_filename(version, arch, kind)
        relative = f"{slot}/{filename}"
        require(metadata["commit"] == sha and metadata["version"] == version and artifact["file"] == relative and
                SHA256.fullmatch(artifact["sha256"]), f"{slot} {kind} artifact identity differs")
        file = root / relative
        require(file.resolve() == file and file.is_file() and 0 < file.stat().st_size <= 256 << 20 and
                digest(file) == artifact["sha256"], f"{slot} {kind} artifact bytes differ")
        pair[slot] = {"version": version, "commit": sha, "sha256": artifact["sha256"], "file": file}
    require(pair["prior"]["sha256"] != pair["candidate"]["sha256"], "package pair bytes must differ")
    return pair


def pilot(pair_root, commit, temp, arch, kind, distribution="ubuntu", *, virtio_serial_ssh=False,
          readonly_inputs=False, operator_guide_rehearsal=False, operator_guide_fresh_install=False,
          operator_guide_managed_tls=False):
    require(distribution in RELEASES and kind in {"deb", "tar"},
            "unsupported package pilot distribution or format")
    require(not virtio_serial_ssh or (distribution, arch) == ("ubuntu", "arm64"), "serial SSH requires Ubuntu arm64")
    require(not readonly_inputs or virtio_serial_ssh, "read-only inputs require Ubuntu arm64 serial SSH")
    require(not operator_guide_rehearsal or (distribution, arch, kind) == ("ubuntu", "amd64", "deb"),
            "operator guide rehearsal requires the Noble amd64 DEB pilot")
    require(not operator_guide_managed_tls or operator_guide_rehearsal, "managed TLS requires the guided restore trial")
    require(not operator_guide_fresh_install or (distribution, arch, kind) == ("ubuntu", "amd64", "deb"),
            "fresh candidate guide rehearsal requires the Noble amd64 DEB pilot")
    pair = package_pair(pair_root.resolve(strict=True), commit, arch, kind)
    require(shutil.disk_usage(temp).free >= 6 << 30, "QEMU pilot requires 6 GiB of free runner storage")
    with tempfile.TemporaryDirectory(prefix=f"ovs-{distribution}-pilot-", dir=temp) as folder:
        work = Path(folder)
        manifest, packages, firmware = prepare_dependencies(work, arch, distribution)
        require((firmware is not None) == (arch == "arm64"), "pilot firmware inputs differ")
        image = prepare_image(work, arch, distribution)
        manifest_sha = digest(manifest)
        args = [sys.executable, "-B", str(REPO / "tests/packaging/qemu_lifecycle.py"), "--distribution", distribution,
                "--release", RELEASES[distribution], "--arch", arch, "--format", kind, "--boot-timeout", "450",
                "--image", str(image), "--image-sha256", digest(image), "--offline-ovs-debs", str(manifest),
                "--offline-ovs-debs-sha256", manifest_sha]
        if virtio_serial_ssh:
            args.append("--virtio-serial-ssh")
        if readonly_inputs:
            args.append("--readonly-inputs")
        for slot, metadata in pair.items():
            args += [f"--{slot}", str(metadata["file"]), f"--{slot}-sha256", metadata["sha256"]]
        if firmware is not None:
            firmware_args, firmware_evidence = stage_firmware(work, firmware)
            args.extend(firmware_args)
        print(f"Running the {distribution} {arch} {kind} installation, upgrade, removal and reboot cell", file=sys.stderr, flush=True)
        env = {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "HOME": str(work), "TMPDIR": str(work), "LC_ALL": "C"}
        lifecycle = []
        if kind == "deb":
            lifecycle.append("--verify-post-upgrade-recovery")
        if (distribution, kind) == ("ubuntu", "deb"):
            lifecycle.extend(("--verify-restore-isolation", "--verify-restore-install"))
        if operator_guide_rehearsal:
            lifecycle.append("--operator-guide-rehearsal")
        if operator_guide_managed_tls:
            lifecycle.append("--operator-guide-managed-tls")
        report = json.loads(command([*args, *lifecycle], work, timeout=2280 if (distribution, kind) == ("ubuntu", "deb") else 1800, env=env))
        require(report[f"{distribution}_ovs_debs_sha256"] == manifest_sha, "QEMU OVS provenance differs")
        require(report.get("ssh_transport") == ("qemu-virtio-serial" if virtio_serial_ssh else None),
                "QEMU management transport differs")
        require(report.get("ssh_session") == ("per-boot-control" if virtio_serial_ssh else None),
                "QEMU SSH boot session differs from the reviewed pilot")
        require(report.get("input_transport") == ("qemu-readonly-block" if readonly_inputs else None),
                "QEMU package input transport differs")
        if readonly_inputs:
            from qemu_readonly_inputs import layout

            require(report.get("readonly_inputs_verified") == len(layout(kind)), "QEMU read-only input count differs")
        require(report["lifecycle"]["format"] == kind, "QEMU package format differs")
        require(("operator_guide_preparation" in report) == operator_guide_rehearsal, "QEMU guide evidence differs")
        require(("operator_guide_restoration" in report) == operator_guide_rehearsal, "QEMU guided restoration evidence differs")
        require(("operator_guide_managed_tls" in report) == operator_guide_managed_tls, "QEMU managed TLS evidence differs")
        for slot, metadata in pair.items():
            observed = report["lifecycle"][slot]
            require(all(observed[key] == metadata[key] for key in ("version", "commit", "sha256")),
                    f"QEMU {slot} package provenance differs")
        if operator_guide_fresh_install:
            print("Running the independent clean Noble amd64 DEB candidate guide rehearsal", file=sys.stderr, flush=True)
            fresh = json.loads(command([*args, "--operator-guide-fresh-install"], work, timeout=720, env=env))
            fresh_witness = fresh["operator_guide_fresh_install"]
            require(fresh["image_sha256"] == report["image_sha256"] and fresh["offline_ovs_debs_sha256"] == manifest_sha and
                    fresh_witness["candidate"] == report["lifecycle"]["candidate"] and
                    fresh_witness["boot_id"] not in {report["lifecycle"][key] for key in ("boot_id_before", "boot_id_after")},
                    "independent fresh candidate VM or artifact identity differs")
            report["operator_guide_fresh_install"] = fresh_witness
        report["package_pair_artifact"] = f"internal-linux-package-pair-{arch}"
        if distribution == "debian":
            report["cloud_image"] = {"build": DEBIAN_IMAGE_BUILD, "filename": debian_image_name(arch),
                                     "sha512": DEBIAN_IMAGE_SHA512[arch], "provenance": "official-https-sha512"}
            report["debian_ovs_archive"] = {"snapshot": DEBIAN_SNAPSHOT, "packages": packages,
                                            "approved_key_fingerprints": list(DEBIAN_KEYS.values()),
                                            "inrelease_sha256": DEBIAN_RELEASE_SHA256}
        else:
            report["cloud_image"] = {"build": IMAGE_DATE[arch], "filename": image_name(arch), "sha256": IMAGE_SHA256[arch], "signer": CLOUD_KEY}
            report["ubuntu_ovs_archive"] = {"snapshot": SNAPSHOT, "packages": packages}
        if firmware is not None:
            report["uefi"] = firmware_evidence
        return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--distribution", choices=RELEASES, default="ubuntu")
    parser.add_argument("--arch", choices=NATIVE_MACHINE, required=True)
    parser.add_argument("--format", choices=("deb", "tar"), required=True)
    parser.add_argument("--pair", type=Path, required=True)
    parser.add_argument("--candidate", required=True)
    parser.add_argument("--virtio-serial-ssh", action="store_true")
    parser.add_argument("--readonly-inputs", action="store_true")
    parser.add_argument("--operator-guide-rehearsal", action="store_true")
    parser.add_argument("--operator-guide-managed-tls", action="store_true")
    parser.add_argument("--operator-guide-fresh-install", action="store_true")
    args = parser.parse_args()
    host = platform.freedesktop_os_release() if sys.platform == "linux" else {}
    require(os.environ.get("RUNNER_ENVIRONMENT") == "github-hosted" and sys.platform == "linux" and os.geteuid() != 0 and
            platform.machine() == NATIVE_MACHINE[args.arch] and (host.get("ID"), host.get("VERSION_ID")) == ("ubuntu", "24.04"),
            "Package lifecycle pilot requires the unprivileged native GitHub-hosted Ubuntu 24.04 runner")
    os.umask(0o077)
    temp = Path(os.environ["RUNNER_TEMP"]).resolve(strict=True)
    print(json.dumps(pilot(args.pair, args.candidate, temp, args.arch, args.format, args.distribution,
                           virtio_serial_ssh=args.virtio_serial_ssh, readonly_inputs=args.readonly_inputs,
                           operator_guide_rehearsal=args.operator_guide_rehearsal,
                           operator_guide_fresh_install=args.operator_guide_fresh_install,
                           operator_guide_managed_tls=args.operator_guide_managed_tls), indent=2))


if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, OSError, ValueError, KeyError, TypeError, subprocess.TimeoutExpired) as error:
        raise SystemExit(f"Package pilot failed: {error}") from None
