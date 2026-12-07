"""Materialize RPMs from an observed AlmaLinux solve without running a transaction."""

import argparse
import gzip
import io
import json
import mmap
import os
from pathlib import Path
import struct
import sys
import tempfile
from xml.etree import ElementTree

import alma9_asset_verify as assets
import alma9_dry_solve as solver
import alma9_solver_metadata as metadata
import alma9_stock_preflight as stock
import alma9_stock_rpmdb as rpmdb


FORMAT = "ovs-webui.alma-rpm-acquisition.v1"
MAX_SOLVE_REPORT = 256 << 10
PRIMARY = "{http://linux.duke.edu/metadata/common}"
SOURCE_FIELDS = {*stock.NEVRA_FIELDS, "sha256", "size", "repository", "signer", "url"}
KEY_FILES = {assets.ALMA_KEY: "alma9", assets.NFV_KEY: "nfv"}


def selected_sources(solution, arch, installed):
    rows = solution["candidate_selection"]["packages"]
    assets.require(all(type(row["epoch"]) is int for row in rows), "invalid selected RPM epoch")
    candidates = {stock.nevra_key(row): row["sha256"] for row in rows}
    expected = solver.reviewed_roots(arch)
    sources = solution["package_sources"]
    assets.require(isinstance(sources, list) and len(sources) == len(candidates), "selection source count differs")
    selected, filenames, total = {}, set(), 0
    for row in sources:
        assets.require(isinstance(row, dict) and set(row) == SOURCE_FIELDS, "invalid selected RPM source fields")
        key = stock.nevra_key(row)
        name, epoch, version, release, package_arch = key
        size, repo, checksum = row["size"], row["repository"], row["sha256"]
        assets.require(stock.RPM_NAME.fullmatch(name) and name != "gpg-pubkey" and type(epoch) is int and 0 <= epoch < 2**32 and
                       stock.RPM_COMPONENT.fullmatch(version) and stock.RPM_COMPONENT.fullmatch(release) and
                       package_arch in (assets.NATIVE_ARCH[arch], "noarch") and key not in installed and
                       key not in selected and key in candidates and checksum == candidates[key] and
                       type(size) is int and 0 < size <= solver.MAX_PACKAGE and repo in metadata.PINS[arch],
                       "invalid selected RPM identity, budget, or repository")
        assets.require(not name.startswith("openvswitch") or key in expected and repo == "nfv", "unreviewed OVS target")
        origin, signer = metadata.source(repo, arch)
        pin = assets.RPMPin(name, version, release, package_arch, checksum, signer)
        allowed = (origin + "Packages/" + pin.filename, origin + f"Packages/{name[0].lower()}/" + pin.filename)
        assets.require(row["signer"] == signer and row["url"] in allowed and pin.filename not in filenames,
                       "selected RPM path, signer, or filename differs")
        total += size
        assets.require(total <= solver.MAX_SELECTION, "selected RPM bytes exceed the aggregate budget")
        filenames.add(pin.filename)
        selected[key] = (row, pin)
    assets.require(set(selected) == set(candidates) and set(expected) <= set(selected), "selected RPM sources differ from solve")
    return selected


def primary_matches(document, selected, origin):
    assets.require(b"<!DOCTYPE" not in document and b"<!ENTITY" not in document, "unexpected primary XML declaration")
    entries = ElementTree.iterparse(io.BytesIO(document), events=("start", "end"))
    event, root = next(entries)
    assets.require(event == "start" and root.tag == PRIMARY + "metadata", "unexpected primary XML namespace")
    matched = set()
    for event, node in entries:
        if event != "end" or node.tag != PRIMARY + "package":
            continue
        version = node.find(PRIMARY + "version").attrib
        key = (node.findtext(PRIMARY + "name"), int(version["epoch"]), version["ver"], version["rel"],
               node.findtext(PRIMARY + "arch"))
        if key in selected:
            row, _ = selected[key]
            checksum = node.find(PRIMARY + "checksum")
            location = node.find(PRIMARY + "location").attrib
            size = node.find(PRIMARY + "size").attrib
            assets.require(key not in matched and checksum.attrib.get("type") == "sha256" and checksum.text == row["sha256"] and
                           location == {"href": row["url"][len(origin):]} and int(size["package"]) == row["size"],
                           "selected RPM differs from signed primary metadata")
            matched.add(key)
        root.remove(node)
    assets.require(matched == set(selected), "selected RPM is absent from signed primary metadata")


def prepare_keyring(work, keys):
    home = work / "gpg"
    home.mkdir(mode=0o700)
    for signer, name in KEY_FILES.items():
        key = home / (name + ".key")
        key.write_bytes(assets.read_asset(keys / key.name, assets.MAX_METADATA))
        assets.verify_key(assets.gpg(home, "--with-colons", "--show-keys", str(key)), signer)
        assets.gpg(home, "--output", str(home / (name + ".gpg")), "--dearmor", str(key))
    return home


def verify_detached(home, signature, signed, signer):
    sigfile, datafile = home / "current.sig", home / "current.data"
    sigfile.write_bytes(signature)
    datafile.write_bytes(signed)
    keyring = home / (KEY_FILES[signer] + ".gpg")
    status = assets.gpg(home, "--no-default-keyring", "--keyring", str(keyring), "--status-fd", "1",
                        "--verify", str(sigfile), str(datafile))
    assets.verify_signature_status(status, signer)


def verify_index(home, root, repo, record, selected, profile):
    local = root / repo / "repodata"
    repomd = assets.read_asset(local / "repomd.xml", assets.MAX_METADATA)
    signature = assets.read_asset(local / "repomd.xml.asc", assets.MAX_METADATA)
    assets.require(metadata.digest(repomd) == record["repomd_sha256"] and metadata.digest(signature) == record["signature_sha256"],
                   "retained signed repo index changed")
    verify_detached(home, signature, repomd, record["signer"])
    entries = metadata.references(repomd, repo, max_file=profile.max_file, max_open=profile.max_open)
    primary = next(item for item in entries if item.kind == "primary")
    packed = assets.read_asset(root / repo / primary.href, primary.size)
    assets.require(len(packed) == primary.size and metadata.digest(packed) == primary.sha256, "signed primary bytes differ")
    with gzip.GzipFile(fileobj=io.BytesIO(packed)) as stream:
        document = stream.read(primary.open_size + 1)
    assets.require(len(document) == primary.open_size and metadata.digest(document) == primary.open_sha256,
                   "decoded signed primary bytes differ")
    primary_matches(document, selected, record["origin"])


def verify_package(path, key, pin, size, home):
    # These bytes are already in a private stage. Map one package at a time,
    # using the legacy offline verifier's full SHA, signed epoch and payload checks.
    with assets.open_asset(path, size) as stream, mmap.mmap(stream.fileno(), 0, access=mmap.ACCESS_READ) as rpm:
        assets.require(len(rpm) == size and metadata.digest(rpm) == pin.sha256, "selected RPM SHA-256 or size differs")
        signature, header, payload = assets.rpm_metadata(rpm, pin)
    tags, end = assets.rpm_header(header, 0)
    epoch = struct.unpack(">I", assets.rpm_tag(header, tags, end, 1003, 4, 1))[0] if 1003 in tags else 0
    assets.require(epoch == key[1], "selected signed RPM epoch differs")
    verify_detached(home, signature, header, pin.signer)
    return {"filename": pin.filename, "header_sha256": metadata.digest(header), "payload_sha256": payload}


def copy_cached(source, target, size):
    with assets.open_asset(source, size) as data, target.open("xb") as output:
        count = 0
        while block := data.read(min(metadata.CHUNK, size + 1 - count)):
            count += len(block)
            assets.require(count <= size, "cached RPM exceeds its reviewed size")
            output.write(block)
    assets.require(count == size, "cached RPM differs from reviewed size")


def materialize(args, *, profile_name=metadata.HISTORICAL_PROFILE_NAME):
    raw_stock = assets.read_asset(args.stock_report.absolute(), stock.MAX_REPORT)
    report = json.loads(raw_stock)
    stock.validate_report(report, args.arch, args.commit)
    raw_solver = assets.read_asset(args.solver_report.absolute(), MAX_SOLVE_REPORT)
    assets.require(metadata.digest(raw_solver) == args.solver_sha256, "reviewed solver report digest differs")
    solution = json.loads(raw_solver)
    assets.require(isinstance(solution, dict) and solution.get("state") == "observed", "observed native solve required")
    headers = rpmdb.verify(args.rpmdb_evidence.absolute(), report, raw_stock, args.run_id, args.run_attempt)
    assets.require(headers is not None, "observed stock RPMDB required")
    identity = solver.guest_report_identity(report, raw_stock, args.run_id, args.run_attempt, args.metadata_sha256)
    solver.verify_guest_solution(solution, identity, metadata.digest(headers))
    installed = {stock.nevra_key(entry) for entry in report["observations"]["installed_rpms"]["nevra"]}
    selected = selected_sources(solution, args.arch, installed)
    profile = metadata.metadata_profile(profile_name)
    substrate = metadata.verify_materialized(args.metadata.absolute(), args.arch, args.metadata_sha256, profile_name=profile_name)
    output = args.output.absolute()
    assets.require(output.parent.resolve(strict=True) == output.parent and not os.path.lexists(output),
                   "use a new canonical package directory")
    with tempfile.TemporaryDirectory(prefix="alma-rpm-acquire-", dir=output.parent) as temp:
        work = Path(temp).resolve()
        home = prepare_keyring(work, args.keys.absolute())
        for repo, record in substrate["repositories"].items():
            subset = {key: entry for key, entry in selected.items() if entry[0]["repository"] == repo}
            if subset:
                verify_index(home, args.metadata.absolute(), repo, record, subset, profile)
        staging = work / "stage"
        rpms = staging / "rpms"
        staging.mkdir(mode=0o700)
        rpms.mkdir(mode=0o700)
        evidence = []
        for key, (row, pin) in sorted(selected.items()):
            path = rpms / pin.filename
            local = args.rpm_cache.absolute() / pin.filename if args.rpm_cache is not None else None
            if local is not None and os.path.lexists(local):
                copy_cached(local, path, row["size"])
            else:
                assets.require(args.fetch, "selected RPM missing from retained cache")
                metadata.download(row["url"], path, row["size"])
            evidence.append({**row, **verify_package(path, key, pin, row["size"], home)})
        receipt = {**identity, "format": FORMAT, "scope": "signed-rpm-materialization-only", "state": "observed",
                   "solver_sha256": args.solver_sha256, "source_headers_sha256": solution["source_headers_sha256"],
                   "rpmdb_sha256": solution["rpmdb_sha256"], "ovs_release": "3.3.4-107.el9", "packages": evidence}
        (staging / "acquisition.json").write_bytes((json.dumps(receipt, indent=2, sort_keys=True) + "\n").encode("ascii"))
        assets.require(not os.path.lexists(output), "package directory was created concurrently")
        staging.rename(output)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=assets.NATIVE_ARCH, required=True)
    parser.add_argument("--commit", required=True)
    parser.add_argument("--run-id", type=int, required=True)
    parser.add_argument("--run-attempt", type=int, required=True)
    for field in ("stock-report", "rpmdb-evidence", "solver-report", "metadata", "keys", "output"):
        parser.add_argument("--" + field, type=Path, required=True)
    parser.add_argument("--solver-sha256", required=True, help="digest from the verified native solution artifact")
    parser.add_argument("--metadata-sha256", required=True)
    parser.add_argument("--rpm-cache", type=Path)
    parser.add_argument("--fetch", action="store_true", help="fetch missing bytes from their exact signed URLs")
    materialize(parser.parse_args())


if __name__ == "__main__":
    try:
        main()
    except (AttributeError, KeyError, OSError, RuntimeError, TypeError, ValueError, ElementTree.ParseError) as error:
        sys.exit(f"AlmaLinux RPM acquisition unavailable: {error}")
