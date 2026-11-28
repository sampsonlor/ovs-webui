"""Capture and replay an exact stock RPM header list without a package transaction."""

import argparse
from contextlib import closing
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shlex
import stat
import struct
import subprocess
import sys
import tempfile

import alma9_asset_verify as assets
from guest_os_release import read_guest_os_release
import qemu_lifecycle as vm


FORMAT = "ovs-webui.alma-stock-rpmdb.v1"
RECEIPT = "rpmdb-evidence.json"
HEADERS = "rpmdb.headers"
MAX_EXPORT = 128 << 20
MAX_HEADERS = 4112
MAX_REPLAY_DB = MAX_EXPORT + (32 << 20)
SQLITE_MAGIC = b"SQLite format 3\0"
SQLITE_SIDECARS = ("-wal", "-shm", "-journal")
REPLAY_STAGES = ("rpmdb-native-import", "rpmdb-sqlite-standalone", "rpmdb-native-export", "rpmdb-verify-nevra",
                 "rpmdb-verify-headers", "rpmdb-publish")
FIELDS = ("name", "epoch", "version", "release", "arch")
UNAVAILABLE = frozenset({"stock-nevra-unavailable", "rpmdb-unavailable", "export-failed", "export-size-limit",
                         "export-nevra-unproven", "stock-nevra-changed", "stock-nevra-reread-unavailable"})


def sha256(blob):
    return hashlib.sha256(blob).hexdigest()


def nevra_digest(rows):
    return sha256(json.dumps(rows, sort_keys=True, separators=(",", ":")).encode("ascii"))


def header_records(blob):
    assets.require(0 < len(blob) <= MAX_EXPORT, "RPMDB export outside byte budget")
    position = count = 0
    while position < len(blob):
        count += 1
        assets.require(count <= MAX_HEADERS, "RPMDB export outside header count budget")
        tags, end = assets.rpm_header(blob, position)
        yield tags, position, end
        position = end


def exported_nevra(blob):
    rows = []
    for tags, _, end in header_records(blob):
        name = assets.rpm_tag(blob, tags, end, 1000, 6, 1)
        if name != "gpg-pubkey":
            version, release, arch = (assets.rpm_tag(blob, tags, end, tag, 6, 1) for tag in (1001, 1002, 1022))
            epoch = struct.unpack(">I", assets.rpm_tag(blob, tags, end, 1003, 4, 1))[0] if 1003 in tags else 0
            rows.append(dict(zip(FIELDS, (name, epoch, version, release, arch))))
    return sorted(rows, key=lambda row: tuple(row[field] for field in FIELDS))


def guest_export(work, port):
    # The normal guest JSON channel retains its 128 KiB ceiling. This exact
    # binary operation uses the same pinned SSH transport and a separate bound.
    command = f"/usr/bin/timeout 55 /usr/bin/rpmdb --noplugins --exportdb 2>/dev/null | /usr/bin/head -c {MAX_EXPORT + 1}"
    arguments = ["/usr/bin/env", "LC_ALL=C", "/usr/bin/bash", "-o", "pipefail", "-c", command]
    return vm.command(vm.ssh_arguments(port) + [shlex.join(arguments)], work, timeout=70, check=False)


def capture(remote, export, earlier, read_current):
    if earlier["state"] != "observed":
        return "stock-nevra-unavailable", None
    try:
        found = remote(["/usr/bin/test", "-x", "/usr/bin/rpmdb"])
    except subprocess.TimeoutExpired:
        return "rpmdb-unavailable", None
    if found.returncode != 0:
        return "rpmdb-unavailable", None
    try:
        result = export()
    except subprocess.TimeoutExpired:
        return "export-failed", None
    if len(result.stdout) > MAX_EXPORT:
        return "export-size-limit", None
    if result.returncode != 0 or not result.stdout:
        return "export-failed", None
    try:
        if exported_nevra(result.stdout) != earlier["nevra"]:
            return "export-nevra-unproven", None
    except ValueError:
        return "export-nevra-unproven", None
    try:
        current = read_current()
    except subprocess.TimeoutExpired:
        return "stock-nevra-reread-unavailable", None
    if current["state"] != "observed":
        return "stock-nevra-reread-unavailable", None
    if current != earlier:
        return "stock-nevra-changed", None
    return "", result.stdout


def identity(report, raw_report, run_id, run_attempt):
    installed = report["observations"]["installed_rpms"]
    return {"format": FORMAT, "scope": "stock-rpmdb-export-only", "architecture": report["architecture"],
            "boot_id": report["boot_id"], "commit": report["commit"], "image_sha256": report["image"]["sha256"],
            "run_id": run_id, "run_attempt": run_attempt, "stock_report_sha256": sha256(raw_report),
            "installed_nevra_count": len(installed["nevra"]),
            "installed_nevra_sha256": nevra_digest(installed["nevra"]) if installed["state"] == "observed" else None}


def check_run(run_id, run_attempt):
    assets.require(type(run_id) is int and 0 < run_id < 10**16 and type(run_attempt) is int and 0 < run_attempt <= 10000,
                   "exact workflow run and attempt are required")


def publish(directory, report, raw_report, run_id, run_attempt, reason, headers):
    check_run(run_id, run_attempt)
    assets.require(directory.resolve(strict=True) == directory and directory.is_dir() and not list(directory.iterdir()),
                   "RPMDB evidence directory must be canonical and empty")
    bound = identity(report, raw_report, run_id, run_attempt)
    if headers is not None:
        assets.require(not reason and bound["installed_nevra_sha256"] and exported_nevra(headers) == report["observations"]["installed_rpms"]["nevra"],
                       "RPMDB artifact differs from observed stock packages")
        with (directory / HEADERS).open("xb") as output:
            output.write(headers)
        detail = {"state": "observed", "file": HEADERS, "size": len(headers), "sha256": sha256(headers)}
    else:
        assets.require(reason in UNAVAILABLE, "unknown RPMDB export state")
        detail = {"state": "unavailable", "reason": reason}
    with (directory / RECEIPT).open("x", encoding="utf-8", newline="\n") as output:
        json.dump({**bound, "export": detail}, output, indent=2, sort_keys=True)
        output.write("\n")


def verify(directory, report, raw_report, run_id, run_attempt):
    check_run(run_id, run_attempt)
    assets.require(directory.resolve(strict=True) == directory and directory.is_dir(), "RPMDB evidence directory is not canonical")
    document = json.loads(assets.read_asset(directory / RECEIPT, assets.MAX_METADATA))
    detail = document.pop("export")
    assets.require(document == identity(report, raw_report, run_id, run_attempt), "RPMDB artifact run, image, report or NEVRA identity differs")
    entries = {path.name for path in directory.iterdir()}
    if detail.get("state") == "unavailable":
        assets.require(set(detail) == {"state", "reason"} and detail["reason"] in UNAVAILABLE and entries == {RECEIPT},
                       "RPMDB unavailable artifact contains unexpected evidence")
        return None
    assets.require(detail.get("state") == "observed" and set(detail) == {"state", "file", "size", "sha256"} and
                   detail["file"] == HEADERS and entries == {RECEIPT, HEADERS} and document["installed_nevra_sha256"],
                   "invalid RPMDB export receipt")
    data = assets.read_asset(directory / HEADERS, MAX_EXPORT)
    assets.require(type(detail["size"]) is int and detail["size"] == len(data) and detail["sha256"] == sha256(data) and
                   exported_nevra(data) == report["observations"]["installed_rpms"]["nevra"], "RPMDB export bytes or installed NEVRA differ")
    return data


def make_replay_standalone(db):
    import sqlite3

    with assets.open_asset(db, MAX_REPLAY_DB) as database:
        stat_info = os.fstat(database.fileno())
        assets.require(stat_info.st_nlink == 1 and database.read(16) == SQLITE_MAGIC, "replay did not produce a private SQLite RPMDB")
    for suffix in SQLITE_SIDECARS:
        sidecar = db.with_name(db.name + suffix)
        if os.path.lexists(sidecar):
            info = sidecar.lstat()
            assets.require(suffix != "-journal" and stat.S_ISREG(info.st_mode) and info.st_nlink == 1 and
                           info.st_uid == stat_info.st_uid and info.st_size <= MAX_REPLAY_DB,
                           "unexpected private RPMDB sidecar")
    # RPM 4.16 uses persistent WAL even after a successful native close.
    # SQLite incorporates committed frames and removes its own sidecars here.
    try:
        with closing(sqlite3.connect(db.as_uri() + "?mode=rw", uri=True, timeout=3)) as connection:
            mode = connection.execute("PRAGMA journal_mode").fetchone()
            assets.require(mode in (("delete",), ("wal",)), "unexpected private RPMDB journal mode")
            if mode == ("wal",):
                assets.require(connection.execute("PRAGMA wal_checkpoint(TRUNCATE)").fetchone() == (0, 0, 0),
                               "private RPMDB WAL checkpoint could not complete")
                assets.require(connection.execute("PRAGMA journal_mode=DELETE").fetchone() == ("delete",),
                               "private RPMDB journal was not closed")
    except sqlite3.Error:
        raise ValueError("could not checkpoint the private RPMDB SQLite database") from None


def replay(headers, expected_nevra, destination, run, *, report_stage=lambda _stage: None):
    assets.require(not re.search(r"[%\x00-\x1f]", str(destination)) and not os.path.lexists(destination) and
                   destination.parent.resolve(strict=True) == destination.parent,
                   "use a new replay directory in a canonical private parent")
    with tempfile.TemporaryDirectory(prefix="rpmdb-replay-", dir=destination.parent) as temp:
        database = Path(temp) / "rpmdb"
        database.mkdir(mode=0o700)
        prefix = ["--noplugins", "--define", "_db_backend sqlite", "--define", "_rpmlock_path %{_dbpath}/.rpm.lock",
                  "--dbpath", str(database)]
        report_stage("rpmdb-native-import")
        run(["/usr/bin/rpmdb", *prefix, "--importdb"], input=headers, timeout=180)
        db = database / "rpmdb.sqlite"
        report_stage("rpmdb-sqlite-standalone")
        make_replay_standalone(db)
        assets.require(not any(os.path.lexists(db.with_name(db.name + suffix)) for suffix in SQLITE_SIDECARS),
                       "checkpointed replay database is not standalone")
        # Re-export the closed standalone bytes through RPM so the complete
        # header authority also covers SQLite checkpointing before handoff.
        report_stage("rpmdb-native-export")
        check = run(["/usr/bin/rpmdb", *prefix, "--exportdb"], timeout=70)
        report_stage("rpmdb-verify-nevra")
        assets.require(exported_nevra(check.stdout) == expected_nevra, "replayed native RPMDB NEVRA differs from the stock guest")
        def record_hashes(blob):
            view = memoryview(blob)
            return sorted(sha256(view[start:end]) for _, start, end in header_records(blob))

        report_stage("rpmdb-verify-headers")
        assets.require(record_hashes(check.stdout) == record_hashes(headers), "native replay changed exported RPM header bytes")
        report_stage("rpmdb-publish")
        assets.require(not any(os.path.lexists(db.with_name(db.name + suffix)) for suffix in SQLITE_SIDECARS),
                       "replay database is not closed")
        payload = assets.read_asset(db, MAX_REPLAY_DB)
        assets.require(payload.startswith(SQLITE_MAGIC), "replay did not produce a SQLite RPMDB")
        destination.mkdir(mode=0o700)
        db.rename(destination / db.name)
    return {"scope": "stock-rpmdb-replay-only", "source_headers_sha256": sha256(headers), "replay_rpmdb_sha256": sha256(payload),
            "installed_nevra_sha256": nevra_digest(expected_nevra)}


def main():
    from alma9_stock_preflight import MAX_REPORT, validate_report

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--stock-report", type=Path, required=True)
    parser.add_argument("--evidence", type=Path, required=True)
    parser.add_argument("--arch", choices=assets.NATIVE_ARCH, required=True)
    parser.add_argument("--commit", required=True)
    parser.add_argument("--run-id", type=int, required=True)
    parser.add_argument("--run-attempt", type=int, required=True)
    parser.add_argument("--replay-directory", type=Path, help="import only into this new private directory on a native AlmaLinux solver")
    args = parser.parse_args()
    assets.require(re.fullmatch(r"[a-f0-9]{40}", args.commit), "exact stock preflight source revision required")
    raw = assets.read_asset(args.stock_report.absolute(), MAX_REPORT)
    report = json.loads(raw)
    validate_report(report, args.arch, args.commit)
    headers = verify(args.evidence.absolute(), report, raw, args.run_id, args.run_attempt)
    if args.replay_directory is None:
        return
    assets.require(headers is not None, "this stock run did not observe portable RPMDB headers")
    assets.require(sys.platform == "linux" and os.geteuid() != 0 and platform.machine() == assets.NATIVE_ARCH[args.arch] and
                   read_guest_os_release() == {"ID": "almalinux", "VERSION_ID": "9.9"}, "use an unprivileged native AlmaLinux 9.9 replay host")
    os.umask(0o077)
    destination = args.replay_directory.absolute()
    parent = destination.parent.lstat()
    assets.require(stat.S_ISDIR(parent.st_mode) and parent.st_uid == os.geteuid() and not parent.st_mode & 0o077,
                   "replay output parent must be private to the solver account")

    def run(command, **options):
        return subprocess.run(command, capture_output=True, check=True, env={**os.environ, "LC_ALL": "C"}, **options)

    print(json.dumps(replay(headers, report["observations"]["installed_rpms"]["nevra"], destination, run), indent=2))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, subprocess.SubprocessError) as error:
        sys.exit(str(error))
