"""Materialize the pinned signed AlmaLinux 9.9 and NFV solver metadata."""

import argparse
from dataclasses import asdict, dataclass
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import sys
import tempfile
import time
from urllib.request import HTTPRedirectHandler, Request, build_opener
from xml.etree import ElementTree

import alma9_asset_verify as assets


FORMAT = "ovs-webui.alma-solver-metadata.v1"
RECEIPT = "metadata.json"
MAX_FILE = 12 << 20
MAX_TREE = 32 << 20
MAX_OPEN = 170 << 20
CHUNK = 1 << 20
ALMA = "https://repo.almalinux.org/almalinux"
NFV = "https://mirror.stream.centos.org/SIGs/9/nfv"
KEYS = {
    assets.ALMA_KEY: (f"{ALMA}/RPM-GPG-KEY-AlmaLinux-9", "RPM-GPG-KEY-AlmaLinux-9"),
    assets.NFV_KEY: ("https://www.centos.org/keys/RPM-GPG-KEY-CentOS-SIG-NFV", "RPM-GPG-KEY-CentOS-SIG-NFV"),
}
PINS = {
    "amd64": {
        "BaseOS": "0a12369db7f2db7c1e889a4747be6ba10dcabfd32b8bac79753121c7773c5c85",
        "AppStream": "7ecab1f47aab83022c6e6562a83586fd7284e5a2126de51192ad010f9575a04f",
        "CRB": "ccf29be6809312a5130219323cb1bb1a2d96748d4540603d9617cf8e5a361cb0",
        "nfv": "56fd1bf203a6555fa4dc8b5f1a25799624e19f2c69194a0fb06e458b6acf2b74",
    },
    "arm64": {
        "BaseOS": "3f21de5e991d6157362f0e00165012fd41c0b841efff94d7fa28eec3d21ecf8a",
        "AppStream": "7f89495783d32f54e0ac909cf0521636302a7e2012d0bf594ace872df925fb2c",
        "CRB": "47ae9572d3f156600a27988972c934360b50e773af74b8977d503c94657ea0e3",
        "nfv": "4a8d2e44978b2f31d72b724a804940c32850f9e43949b7d60c44108faae56da0",
    },
}
FILES = {"primary": "primary.xml.gz", "filelists": "filelists.xml.gz", "modules": "modules.yaml.gz",
         "group": "comps.xml", "updateinfo": "updateinfo.xml.gz"}


@dataclass(frozen=True)
class SolverMetadataProfile:
    indexes: dict
    receipts: dict
    max_file: int
    max_open: int
    max_tree: int


HISTORICAL_PROFILE_NAME = "historical"
REFRESHED_PROFILE_NAME = "review-20261207"
REFRESHED_PROFILE = SolverMetadataProfile(
    indexes={
        "amd64": {
            "BaseOS": "cff19b6cf520580cc5ca09ef42e8ab2f9ac84075954a2841f6fee0d3576f4a53",
            "AppStream": "8be4c38d07cee16e35a6cb6bfc5aa58d938523936bd97c9d4700a581703953cd",
            "CRB": "f5124aa8cc71548c9335ee1ca4ed0fb67f0e8da9c2dd01bca50ab9d649eccc7a",
            "nfv": "56fd1bf203a6555fa4dc8b5f1a25799624e19f2c69194a0fb06e458b6acf2b74",
        },
        "arm64": {
            "BaseOS": "1fef18af7ee3e25cb093027956e589304016622b6e5337a67c58cf0917f3f577",
            "AppStream": "a0e9835f0a63b73bc37d90c6b3d8cb6f49a57d1d0c8efd83bbd90b2dee0449c1",
            "CRB": "97de67d4a8871c15a52ccc1360a245fdca473843646ea9fb0d8399ef89b6516b",
            "nfv": "4a8d2e44978b2f31d72b724a804940c32850f9e43949b7d60c44108faae56da0",
        },
    },
    receipts={
        "amd64": "eda60851f12b3b8b5ba52989d2f9cd9ed10e7ae115b735082082e36899baf67f",
        "arm64": "ec45d006accf68ea0832abb94ba72533a4b59055ad4c839a057cad7dd2172e06",
    },
    # Maximum signed sizes observed on Dec 7 were 12,773,509 bytes packed,
    # 190,656,374 bytes expanded, and 34,361,924 bytes per architecture.
    max_file=13 << 20,
    max_open=192 << 20,
    max_tree=33 << 20,
)


def metadata_profile(name):
    if name == HISTORICAL_PROFILE_NAME:
        return SolverMetadataProfile(PINS, {}, MAX_FILE, MAX_OPEN, MAX_TREE)
    assets.require(name == REFRESHED_PROFILE_NAME, "unknown solver metadata profile")
    return REFRESHED_PROFILE


@dataclass(frozen=True)
class Item:
    kind: str
    href: str
    size: int
    sha256: str
    open_size: int
    open_sha256: str


def digest(data):
    return hashlib.sha256(data).hexdigest()


def source(name, arch):
    native = assets.NATIVE_ARCH[arch]
    if name == "nfv":
        return f"{NFV}/{native}/openvswitch-common/", assets.NFV_KEY
    return f"{ALMA}/9.9/{name}/{native}/os/", assets.ALMA_KEY


def references(data, name, *, max_file=MAX_FILE, max_open=MAX_OPEN):
    assets.require(len(data) <= assets.MAX_METADATA and b"<!" not in data, "invalid repomd XML")
    node = ElementTree.fromstring(data)
    ns = "{http://linux.duke.edu/metadata/repo}"
    assets.require(node.tag == ns + "repomd", "invalid repomd namespace")
    required = {"primary", "filelists"}
    if name != "nfv":
        required.update(("group", "updateinfo"))  # EL9 libdnf requests these from the unchanged repomd.
    if name in ("AppStream", "CRB"):
        required.add("modules")
    items = {}
    for record in node.findall(ns + "data"):
        kind = record.get("type")
        if kind not in FILES:
            continue
        assets.require(kind in required and kind not in items, "unexpected or duplicate solver metadata entry")
        checksum = record.find(ns + "checksum")
        href = record.find(ns + "location").attrib["href"]
        size = int(record.findtext(ns + "size"))
        open_checksum = checksum if kind == "group" else record.find(ns + "open-checksum")
        open_size = size if kind == "group" else int(record.findtext(ns + "open-size"))
        assets.require(checksum.get("type") == open_checksum.get("type") == "sha256" and
                       assets.SHA256.fullmatch(checksum.text) and assets.SHA256.fullmatch(open_checksum.text) and
                       href == f"repodata/{checksum.text}-{FILES[kind]}" and
                       0 < size <= max_file and 0 < open_size <= max_open,
                       "invalid solver metadata identity or size")
        items[kind] = Item(kind, href, size, checksum.text, open_size, open_checksum.text)
    assets.require(set(items) == required, "required signed solver metadata missing")
    return [items[kind] for kind in sorted(items)]


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def download(url, path, limit):
    assets.require(url.startswith("https://"), "only approved HTTPS metadata sources are supported")
    deadline = time.monotonic() + 90
    with build_opener(NoRedirect()).open(Request(url, headers={"Accept-Encoding": "identity"}), timeout=22) as reply:
        with path.open("xb") as output:
            count = 0
            while chunk := reply.read1(min(CHUNK, limit + 1 - count)):
                count += len(chunk)
                assets.require(count <= limit and time.monotonic() <= deadline, "metadata transfer exceeds its allowed size or time")
                output.write(chunk)
            assets.require(reply.status == 200 and count and time.monotonic() <= deadline, "metadata object unavailable at pinned URL")


def verify_content(path, item, inspect_open):
    with assets.open_asset(path, item.size) as body:
        checksum = hashlib.sha256()
        number = 0
        while chunk := body.read(min(CHUNK, item.size + 1 - number)):
            number += len(chunk)
            assets.require(number <= item.size, "metadata exceeds signed size")
            checksum.update(chunk)
        assets.require(number == item.size and checksum.hexdigest() == item.sha256, "signed metadata digest differs")
        if inspect_open and item.kind != "group":
            body.seek(0)
            checksum = hashlib.sha256()
            number = 0
            with gzip.GzipFile(fileobj=body) as inflated:
                while chunk := inflated.read(min(CHUNK, item.open_size + 1 - number)):
                    number += len(chunk)
                    assets.require(number <= item.open_size, "metadata decompression exceeds signed size")
                    checksum.update(chunk)
            assets.require(number == item.open_size and checksum.hexdigest() == item.open_sha256,
                           "signed decompressed metadata differs")


def archive_index(directory, name, arch, suffix):
    native = assets.NATIVE_ARCH[arch]
    stem = f"nfv-{native}" if name == "nfv" else f"alma9-{name}-{native}"
    return directory / (stem + ".xml" + suffix)


def substrate(root, arch, verify_open, profile):
    document = {"format": FORMAT, "architecture": arch, "image_sha256": assets.IMAGE_SHA256[arch], "repositories": {}}
    total = 0
    for name, expected in profile.indexes[arch].items():
        prefix, signer = source(name, arch)
        local = root / name
        assets.require(local.resolve(strict=True) == local and {entry.name for entry in local.iterdir()} == {"repodata"},
                       "unexpected local repository directory")
        repository = local / "repodata"
        repomd = assets.read_asset(repository / "repomd.xml", assets.MAX_METADATA)
        assets.require(digest(repomd) == expected, "reviewed repomd digest differs")
        signature = assets.read_asset(repository / "repomd.xml.asc", assets.MAX_METADATA)
        items = references(repomd, name, max_file=profile.max_file, max_open=profile.max_open)
        total += sum(item.size for item in items)
        assets.require(total <= profile.max_tree, "solver metadata aggregate exceeds bound")
        assets.require({file.name for file in repository.iterdir()} ==
                       {"repomd.xml", "repomd.xml.asc", *(Path(item.href).name for item in items)},
                       "unexpected solver metadata file")
        for item in items:
            verify_content(root / name / item.href, item, verify_open)
        document["repositories"][name] = {"origin": prefix, "signer": signer, "repomd_sha256": expected,
                                         "signature_sha256": digest(signature), "files": [asdict(item) for item in items]}
    return document


def materialize(arch, output, indices=None, objects=None, fetch=download, *,
                profile_name=HISTORICAL_PROFILE_NAME, offline=False):
    profile = metadata_profile(profile_name)
    assets.require(not offline or (indices is not None and objects is not None),
                   "reviewed signed metadata archive is required")
    parent = output.parent
    assets.require(parent.resolve(strict=True) == parent and not os.path.lexists(output), "use a new canonical metadata directory")
    with tempfile.TemporaryDirectory(prefix="alma-metadata-", dir=parent) as temp:
        work = Path(temp).resolve()
        home, tree = work / "gnupg", work / "metadata"
        home.mkdir(mode=0o700)
        tree.mkdir(mode=0o700)
        keyrings = {}
        for signer, (url, filename) in KEYS.items():
            key = work / filename
            if indices is None:
                fetch(url, key, assets.MAX_METADATA)
            else:
                archived = indices / ("alma9.key" if signer == assets.ALMA_KEY else "nfv.key")
                key.write_bytes(assets.read_asset(archived, assets.MAX_METADATA))
            assets.verify_key(assets.gpg(home, "--with-colons", "--show-keys", str(key)), signer)
            keyring = work / (filename + ".gpg")
            assets.gpg(home, "--output", str(keyring), "--dearmor", str(key))
            keyrings[signer] = str(keyring)
        total = 0
        for name, expected in profile.indexes[arch].items():
            base, signer = source(name, arch)
            repository = tree / name / "repodata"
            repository.mkdir(mode=0o700, parents=True)
            repomd = repository / "repomd.xml"
            signature = repository / "repomd.xml.asc"
            for suffix, path in (("", repomd), (".asc", signature)):
                if indices is None:
                    fetch(base + "repodata/repomd.xml" + suffix, path, assets.MAX_METADATA)
                else:
                    path.write_bytes(assets.read_asset(archive_index(indices, name, arch, suffix), assets.MAX_METADATA))
            data = assets.read_asset(repomd, assets.MAX_METADATA)
            assets.require(digest(data) == expected, f"reviewed {name} repomd digest differs")
            status = assets.gpg(home, "--no-default-keyring", "--keyring", keyrings[signer], "--status-fd", "1",
                                "--verify", str(signature), str(repomd))
            assets.verify_signature_status(status, signer)
            for item in references(data, name, max_file=profile.max_file, max_open=profile.max_open):
                total += item.size
                assets.require(total <= profile.max_tree, "solver metadata aggregate exceeds bound")
                local = tree / name / item.href
                copied = objects / Path(item.href).name if objects is not None else None
                if copied is not None and os.path.lexists(copied):
                    local.write_bytes(assets.read_asset(copied, item.size))
                else:
                    assets.require(not offline, "reviewed signed metadata archive is incomplete")
                    fetch(base + item.href, local, item.size)
        data = (json.dumps(substrate(tree, arch, True, profile), sort_keys=True, indent=2) + "\n").encode("ascii")
        receipt = digest(data)
        if profile.receipts:
            assets.require(receipt == profile.receipts[arch], "reviewed solver metadata receipt differs")
        (tree / RECEIPT).write_bytes(data)
        tree.rename(output)
    return receipt


def verify_materialized(root, arch, expected, *, dry_solve=False, profile_name=HISTORICAL_PROFILE_NAME):
    profile = metadata_profile(profile_name)
    if dry_solve and expected == REFRESHED_PROFILE.receipts[arch]:
        profile = REFRESHED_PROFILE
    if profile.receipts:
        assets.require(expected == profile.receipts[arch], "reviewed solver metadata receipt differs")
    assets.require(root.resolve(strict=True) == root and assets.SHA256.fullmatch(expected) and
                   {p.name for p in root.iterdir()} == {RECEIPT, *profile.indexes[arch]}, "unexpected solver metadata root")
    raw = assets.read_asset(root / RECEIPT, assets.MAX_METADATA)
    assets.require(digest(raw) == expected and json.loads(raw) == substrate(root, arch, False, profile),
                   "solver metadata receipt differs")
    return json.loads(raw)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=assets.NATIVE_ARCH, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--profile", choices=(HISTORICAL_PROFILE_NAME, REFRESHED_PROFILE_NAME),
                        default=HISTORICAL_PROFILE_NAME)
    parser.add_argument("--signed-indices", type=Path, help="reuse the frozen signed repomd files and two public keys")
    parser.add_argument("--objects", type=Path, help="optional existing compressed objects, named by their signed path basenames")
    args = parser.parse_args()
    os.umask(0o077)
    receipt = materialize(args.arch, args.output.absolute(), args.signed_indices, args.objects, profile_name=args.profile)
    print(json.dumps({"state": "observed", "scope": FORMAT, "architecture": args.arch, "receipt_sha256": receipt}))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, AttributeError, ElementTree.ParseError) as error:
        print(json.dumps({"state": "unavailable", "scope": FORMAT, "reason": str(error)}))
        sys.exit(1)
