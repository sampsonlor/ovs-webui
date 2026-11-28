"""Package the exact Linux daemon binaries from a clean source revision."""

import argparse
from dataclasses import dataclass
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile


NAME = "ovs-webui"
MODULE = "github.com/sampsonlor/ovs-webui"
DAEMONS = ("ovs-mgrd", "ovs-webd")
TARGETS = {"amd64": ("x86_64", 62), "arm64": ("aarch64", 183)}
FORMATS = ("deb", "rpm", "tar")
DOC = f"usr/share/doc/{NAME}"
EXAMPLES = (
    "systemd/runtime.env.example",
    "examples/ovs-mgrd-witness.conf.example",
    "examples/ovs-mgrd-mirror.conf.example",
)
VERSION = re.compile(r"[0-9]+\.[0-9]+\.[0-9]+(?:~[a-z0-9]+(?:\.[a-z0-9]+)*)?")
REVISION = re.compile(r"[0-9a-f]{40}")
LICENSE = re.compile(r"[A-Za-z0-9][A-Za-z0-9_. +()\-]{0,127}")
MAINTAINER = re.compile(r"[^<>\r\n]+ <[^<>\s@]+@[^<>\s@]+>")


@dataclass(frozen=True)
class Payload:
    path: str
    content: bytes
    mode: int


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def binary_info(path):
    return json.loads(
        subprocess.run(
            ["go", "version", "-m", "-json", str(path)],
            check=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        ).stdout
    )


def source_file(source, commit, path):
    return subprocess.run(
        ["git", "-C", str(source), "show", f"{commit}:packaging/{path}"],
        check=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    ).stdout


def validate_daemon(name, arch, commit, content, info):
    machine = TARGETS[arch][1]
    if (
        len(content) < 20
        or content[:6] != b"\x7fELF\x02\x01"
        or int.from_bytes(content[18:20], "little") != machine
    ):
        raise ValueError(f"{name}: expected a Linux ELF for {arch}")
    settings = {entry["Key"]: entry["Value"] for entry in info.get("Settings", [])}
    expected = {
        "GOOS": "linux",
        "GOARCH": arch,
        "CGO_ENABLED": "0",
        "vcs.revision": commit,
        "vcs.modified": "false",
    }
    if info.get("Path") != f"{MODULE}/cmd/{name}" or any(
        settings.get(key) != value for key, value in expected.items()
    ):
        raise ValueError(f"{name}: Go build does not match the clean release revision")


def load_payload(source, binaries, arch, commit, version, release, epoch):
    files = []
    toolchains = set()
    with tempfile.TemporaryDirectory(prefix="ovs-webui-build-info-") as directory:
        for name in DAEMONS:
            content = (binaries / name).read_bytes()
            candidate = Path(directory) / name
            candidate.write_bytes(content)
            info = binary_info(candidate)
            validate_daemon(name, arch, commit, content, info)
            toolchains.add(info.get("GoVersion"))
            files.append(Payload(f"usr/libexec/{name}", content, 0o755))
            files.append(
                Payload(
                    f"usr/lib/systemd/system/{name}.service",
                    source_file(source, commit, f"systemd/{name}.service"),
                    0o644,
                )
            )
    if len(toolchains) != 1 or None in toolchains:
        raise ValueError("the two daemons must be built with the same Go toolchain")
    for example in EXAMPLES:
        files.append(
            Payload(
                f"{DOC}/{Path(example).name}",
                source_file(source, commit, example),
                0o644,
            )
        )
    manifest = {
        "architecture": arch,
        "commit": commit,
        "go_version": next(iter(toolchains)),
        "source_date_epoch": epoch,
        "version": version,
        "release": release,
        "files": {
            item.path: {"mode": f"{item.mode:04o}", "sha256": sha256(item.content)}
            for item in files
        },
    }
    files.append(
        Payload(
            f"{DOC}/BUILD-MANIFEST.json",
            (json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode("utf-8"),
            0o644,
        )
    )
    return sorted(files, key=lambda item: item.path)


def stage(root, files, epoch):
    root.mkdir()
    directories = {root}
    for item in files:
        path = root / item.path
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(item.content)
        path.chmod(item.mode)
        os.utime(path, (epoch, epoch))
        directories.update(parent for parent in path.parents if parent.is_relative_to(root))
    for path in directories:
        path.chmod(0o755)
        os.utime(path, (epoch, epoch))


def build_tar(path, files, epoch):
    with path.open("wb") as file:
        with gzip.GzipFile(filename="", mode="wb", fileobj=file, mtime=epoch) as compressed:
            with tarfile.open(fileobj=compressed, mode="w", format=tarfile.USTAR_FORMAT) as archive:
                for item in sorted(files, key=lambda item: item.path):
                    entry = tarfile.TarInfo(item.path)
                    entry.mode = item.mode
                    entry.mtime = epoch
                    entry.uid = entry.gid = 0
                    entry.uname = entry.gname = "root"
                    entry.size = len(item.content)
                    archive.addfile(entry, io.BytesIO(item.content))


def deb_control(version, release, arch, maintainer, payload_size):
    return (
        f"Package: {NAME}\n"
        f"Version: {version}-{release}\n"
        "Section: admin\n"
        "Priority: optional\n"
        f"Architecture: {arch}\n"
        f"Maintainer: {maintainer}\n"
        f"Installed-Size: {(payload_size + 1023) // 1024}\n"
        "Description: OVS WebUI single-node management plane\n"
        " HTTPS interface and privileged management daemon for an existing OVS installation.\n"
    ).encode("utf-8")


def build_deb(path, files, args, env, work):
    control = deb_control(
        args.version, args.release, args.arch, args.maintainer,
        sum(len(item.content) for item in files),
    )
    stage(work, [*files, Payload("DEBIAN/control", control, 0o644)], args.source_date_epoch)
    subprocess.run(
        [
            "dpkg-deb", "--root-owner-group", "--threads-max=1",
            "-Zxz", "-z6", "--build", str(work), str(path),
        ],
        env=env,
        check=True,
    )


def rpm_spec(files, version, release, license_expression):
    entries = "\n".join(
        f"%attr({item.mode:04o},root,root) /{item.path}" for item in files
    )
    return f"""%global debug_package %{{nil}}
%global _build_id_links none
%global __os_install_post %{{nil}}

Name: {NAME}
Version: {version}
Release: {release}
Summary: OVS WebUI single-node management plane
License: {license_expression}
AutoReqProv: no

%description
HTTPS interface and privileged management daemon for an existing OVS installation.

%install
mkdir -p "%{{buildroot}}"
cp -a -- "$OVS_WEBUI_PACKAGE_PAYLOAD/." "%{{buildroot}}/"

%files
{entries}
"""


def build_rpm(path, files, args, env, work):
    arch = TARGETS[args.arch][0]
    stage(work / "payload", files, args.source_date_epoch)
    build = work / "rpm-build"
    build.mkdir()
    spec = build / f"{NAME}.spec"
    spec.write_text(
        rpm_spec(files, args.version, args.release, args.rpm_license),
        encoding="utf-8",
    )
    subprocess.run(
        [
            "rpmbuild", "-bb", "--target", f"{arch}-linux",
            "--define", f"_topdir {build}",
            "--define", "_buildhost reproducible",
            "--define", "source_date_epoch_from_changelog 0",
            "--define", "use_source_date_epoch_as_buildtime 1",
            "--define", "_binary_payload w6.xzdio",
            str(spec),
        ],
        env=env | {"OVS_WEBUI_PACKAGE_PAYLOAD": str(work / "payload")},
        check=True,
    )
    packages = sorted((build / "RPMS").glob(f"{arch}/*.{arch}.rpm"))
    if len(packages) != 1:
        raise ValueError(f"expected a single RPM for {arch}")
    shutil.copyfile(packages[0], path)


def build(args):
    formats = set(args.format or FORMATS)
    files = load_payload(
        args.source_root.resolve(), args.binary_dir.resolve(), args.arch,
        args.commit, args.version, args.release, args.source_date_epoch,
    )
    output = args.output.absolute()
    if output.exists() or output.is_symlink():
        raise FileExistsError(f"output directory already exists: {output}")
    env = os.environ | {
        "SOURCE_DATE_EPOCH": str(args.source_date_epoch),
        "LC_ALL": "C",
        "TZ": "UTC",
    }
    stem = f"{NAME}-{args.version}-{args.release}"
    with tempfile.TemporaryDirectory(prefix="ovs-webui-pkg-") as directory:
        work = Path(directory)
        artifacts = work / "artifacts"
        artifacts.mkdir()
        if "tar" in formats:
            build_tar(artifacts / f"{stem}-linux-{args.arch}.tar.gz", files, args.source_date_epoch)
        if "deb" in formats:
            build_deb(
                artifacts / f"{NAME}_{args.version}-{args.release}_{args.arch}.deb",
                files, args, env, work / "deb-root",
            )
        if "rpm" in formats:
            build_rpm(
                artifacts / f"{stem}.{TARGETS[args.arch][0]}.rpm",
                files, args, env, work,
            )
        checksums = "".join(
            f"{sha256(path.read_bytes())}  {path.name}\n"
            for path in sorted(artifacts.iterdir())
        )
        (artifacts / "SHA256SUMS").write_bytes(checksums.encode("utf-8"))
        # Stage on the destination filesystem so callers see a complete bundle.
        output.parent.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(prefix=".ovs-webui-pkg-", dir=output.parent) as destination:
            prepared = Path(destination) / "artifacts"
            shutil.copytree(artifacts, prepared)
            if output.exists() or output.is_symlink():
                raise FileExistsError(f"output directory already exists: {output}")
            prepared.rename(output)
    print(output)


def parse_args(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source-root", type=Path, default=Path(__file__).resolve().parents[1])
    parser.add_argument("--binary-dir", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--arch", choices=TARGETS, required=True)
    parser.add_argument("--commit", required=True)
    parser.add_argument("--version", required=True)
    parser.add_argument("--release", type=int, default=1)
    parser.add_argument("--source-date-epoch", type=int, required=True)
    parser.add_argument("--format", choices=FORMATS, action="append")
    parser.add_argument("--maintainer")
    parser.add_argument("--rpm-license")
    args = parser.parse_args(argv)
    if not VERSION.fullmatch(args.version) or args.release < 1:
        parser.error("provide a version MAJOR.MINOR.PATCH (optional ~rc suffix) and a positive release")
    if not REVISION.fullmatch(args.commit):
        parser.error("provide the complete lower-case Git commit")
    if not 0 <= args.source_date_epoch <= 0xFFFFFFFF:
        parser.error("source-date-epoch is outside the package timestamp range")
    selected = args.format or FORMATS
    if "deb" in selected and not MAINTAINER.fullmatch(args.maintainer or ""):
        parser.error("deb requires --maintainer 'Name <address>'")
    if "rpm" in selected and not LICENSE.fullmatch(args.rpm_license or ""):
        parser.error("rpm requires the approved release --rpm-license expression")
    return args


def main():
    try:
        build(parse_args())
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        print(f"package build failed: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
