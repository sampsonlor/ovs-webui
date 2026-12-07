#!/usr/bin/env python3
"""Check or apply the experimental Port witness to the pinned base witness tree."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess


ARCHIVE_SHA256 = "64e2d425eb34cafc405b641ca6ecacf2453ee37b9aa50b4b17dfb88aa9e7a52e"
INPUT_FILES = {
    "configure.ac",
    "lib/dpif-netlink.c",
    "lib/dpif-netlink.h",
    "lib/netdev-linux-private.h",
    "lib/netdev-linux.c",
    "lib/netdev-linux.h",
    "lib/ovs-webui-witness.h",
    "lib/rtnetlink.c",
    "lib/rtnetlink.h",
    "lib/rstp.c",
    "ofproto/ofproto-provider.h",
    "ofproto/ofproto.c",
    "ofproto/ofproto-dpif.c",
    "vswitchd/bridge.c",
}
OUTPUT_FILE = "vswitchd/ovs-webui-stp-port-witness.inc"


def sha256(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source_tree", type=Path)
    parser.add_argument("upstream_archive", type=Path)
    parser.add_argument("--apply", action="store_true", help="apply after verifying inputs")
    args = parser.parse_args()
    try:
        sibling = Path(__file__).resolve().parent
        tree = args.source_tree.resolve(strict=True)
        archive = args.upstream_archive.resolve(strict=True)
        with (sibling / "rstp-port-witness-3.3.9-inputs.json").open(encoding="ascii") as manifest:
            expected = json.load(manifest)
        if set(expected) != INPUT_FILES:
            raise ValueError("unexpected source file list")
        if sha256(archive) != ARCHIVE_SHA256:
            raise ValueError("upstream OVS 3.3.9 archive SHA-256 differs")
        for filename in sorted(INPUT_FILES):
            path = tree / filename
            if path.resolve(strict=True) != path:
                raise ValueError(f"source path traverses a symlink: {filename}")
            if sha256(path) != expected[filename]:
                raise ValueError(f"base v1 witness file SHA-256 differs: {filename}")
        destination = tree / OUTPUT_FILE
        if destination.resolve() != destination or destination.exists() or destination.is_symlink():
            raise ValueError(f"Port witness source path already exists or traverses a symlink: {OUTPUT_FILE}")
        patch_file = sibling / "rstp-port-witness-3.3.9.patch"
        command = ["git", "-c", "core.autocrlf=false", "apply", "--whitespace=error"]
        git_env = dict(os.environ, GIT_CEILING_DIRECTORIES=str(tree.parent))
        subprocess.run([*command, "--check", str(patch_file)], cwd=tree, env=git_env, check=True)
        if args.apply:
            subprocess.run([*command, str(patch_file)], cwd=tree, env=git_env, check=True)
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        parser.exit(1, f"{error}\n")
    print("Applied Port witness delta." if args.apply else "Port witness delta applies cleanly.")


if __name__ == "__main__":
    main()
