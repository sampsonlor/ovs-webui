"""Resolve the exact AlmaLinux 9.9 OVS dependency set without a package transaction."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import subprocess
import sys
import tempfile
import time
from urllib.parse import unquote, urlsplit

import alma9_asset_verify as assets
import alma9_solver_metadata as metadata
import alma9_stock_preflight as stock
import alma9_stock_rpmdb as rpmdb
from guest_os_release import read_guest_os_release


SCOPE = "alma-rpm-offline-solve-only"
RPMDB_PATHS = {"/var/lib/rpm", "/usr/lib/sysimage/rpm"}
MAX_PACKAGES = 96
MAX_PACKAGE = 256 << 20
MAX_SELECTION = 512 << 20
GUEST_PYTHON = "/usr/bin/python3"
GUEST_ACCOUNT = "nobody"
MAX_DIAGNOSTIC_TAIL = 16 << 10
RPMDB_OPERATIONS = {"--importdb": "import", "--exportdb": "export"}
RPMDB_NATIVE_ERRORS = (
    ("sqlite-open", (b"unable to open sqlite database", b"cannot open packages database in")),
    ("sqlite-locked", (b"database is locked", b"database table is locked")),
    ("sqlite-write", (b"attempt to write a readonly database", b"disk i/o error", b"database or disk is full")),
    ("sqlite-failure", (b"sqlite failure:",)),
    ("privilege", (b"permission denied", b"operation not permitted", b"unable to change root directory")),
    ("options", (b"unknown option", b"unrecognized option", b"arguments to --dbpath must begin", b"only one major mode")),
    ("headers", (b"hdr blob", b"error reading header", b"header read failed")),
)
RPMDB_NATIVE_REASONS = ("timeout", "launch", "signal", "default-lock", "private-lock", "transaction-lock", "unclassified",
                        *(reason for reason, _ in RPMDB_NATIVE_ERRORS))
SOLVER_STAGES = ("guest-privilege", "code-bootstrap", "native-environment", "stock-evidence", "metadata-evidence",
                 "native-bindings", "rpmdb-path", "rpmdb-replay", *rpmdb.REPLAY_STAGES, "dnf-configuration", "dnf-repository-load",
                 "dnf-system-sack", "dnf-reviewed-targets", "dnf-resolve", "dnf-selection", "native-receipt",
                 *(f"rpmdb-{action}-{reason}" for action in RPMDB_OPERATIONS.values() for reason in RPMDB_NATIVE_REASONS))
SOLVER_MARKERS = {f"alma dry solve stage: {stage}".encode("ascii"): f"native-solver-{stage}-unavailable"
                  for stage in SOLVER_STAGES}
SOLVER_DECISIONS = {
    "solution would remove or replace stock packages and requires review": "stock-package-replacement-requires-review",
    "native DNF could not resolve the exact local inputs": "locked-dnf-closure-unavailable",
}
SOLVER_FILES = ("alma9_dry_solve.py", "alma9_solver_metadata.py", "alma9_asset_verify.py", "alma9_stock_preflight.py",
                "alma9_stock_rpmdb.py", "guest_os_release.py", "qemu_lifecycle.py", "ubuntu_qemu_pilot.py", "ubuntu_ovs_debs.py")
GUEST_STAGE = r"""
import os, pwd, re, stat, sys
from pathlib import Path
action, nonce, machine, boot = sys.argv[1:]
assert re.fullmatch(r"[a-f0-9]{32}", nonce) and os.geteuid() == 0
assert Path("/etc/machine-id").read_text().strip() == machine
assert Path("/proc/sys/kernel/random/boot_id").read_text().strip() == boot
assert os.uname().nodename == "ovs-webui-package-ci-" + nonce[:8]
user = pwd.getpwnam("nobody")
assert (user.pw_uid, user.pw_gid) == (65534, 65534)
root = Path("/run") / ("ovs-webui-alma-solver-" + nonce)
info = root.parent.lstat()
assert root.parent.resolve() == root.parent and stat.S_ISDIR(info.st_mode) and info.st_uid == 0 and not info.st_mode & 0o022
os.umask(0o077)
if action == "start":
    root.mkdir(mode=0o700)
    for rel in ("inputs/code", "inputs/evidence", "inputs/metadata/BaseOS/repodata", "inputs/metadata/AppStream/repodata",
                "inputs/metadata/CRB/repodata", "inputs/metadata/nfv/repodata", "work"):
        (root / rel).mkdir(mode=0o700, parents=True)
else:
    assert action == "seal" and root.resolve(strict=True) == root
    for directory, dirs, files in os.walk(root / "inputs"):
        p = Path(directory)
        for name in (*dirs, *files):
            source = p / name
            info = source.lstat()
            assert (info.st_uid == 0 and not stat.S_ISLNK(info.st_mode)
                    and (stat.S_ISDIR(info.st_mode) if name in dirs else stat.S_ISREG(info.st_mode) and info.st_nlink == 1))
            os.chown(source, 0, user.pw_gid, follow_symlinks=False)
            source.chmod(0o750 if name in dirs else 0o640)
    for rel, mode in (("", 0o710), ("inputs", 0o750)):
        p = root / rel
        os.chown(p, 0, user.pw_gid, follow_symlinks=False)
        p.chmod(mode)
    os.chown(root / "work", user.pw_uid, user.pw_gid, follow_symlinks=False)
"""
GUEST_SOLVE = r"""
import os, pathlib, runpy, sys
print("alma dry solve stage: guest-privilege", file=sys.stderr, flush=True)
assert os.geteuid() == os.getegid() == 65534 and set(os.getgroups()) <= {65534}
print("alma dry solve stage: code-bootstrap", file=sys.stderr, flush=True)
file = pathlib.Path(sys.argv.pop(1))
sys.path.insert(0, str(file.parent))
runpy.run_path(str(file), run_name="__main__")
"""


def report_stage(stage):
    print(f"alma dry solve stage: {stage}", file=sys.stderr, flush=True)


def guest_solver_failure(result):
    if result.stdout and len(result.stdout) <= 4096:
        try:
            verdict = json.loads(result.stdout)
        except (UnicodeError, ValueError):
            verdict = None
        if (isinstance(verdict, dict) and set(verdict) == {"state", "scope", "reason"} and
                verdict["state"] == "unavailable" and verdict["scope"] == SCOPE and
                verdict["reason"] in SOLVER_DECISIONS.values()):
            return verdict["reason"]
    stderr = result.stderr or b""
    tail = stderr[-MAX_DIAGNOSTIC_TAIL:]
    if len(tail) < len(stderr):
        tail = tail.partition(b"\n")[2]
    for line in reversed(tail.splitlines()):
        if line in SOLVER_MARKERS:
            return SOLVER_MARKERS[line]
    return "native-solver-ssh-unavailable" if result.returncode == 255 else "native-solver-launch-unavailable"


def guest_report_identity(report, raw, run_id, attempt, repo_digest):
    return {"scope": SCOPE, "architecture": report["architecture"], "commit": report["commit"], "run_id": run_id,
            "run_attempt": attempt, "boot_id": report["boot_id"], "image_sha256": report["image"]["sha256"],
            "stock_report_sha256": hashlib.sha256(raw).hexdigest(), "metadata_sha256": repo_digest}


def inputs_for_guest(metadata_root, tree, raw_path, evidence, identity):
    files = [(raw_path, "stock.json", raw_path.stat().st_size, identity["stock_report_sha256"])]
    files.append((metadata_root / metadata.RECEIPT, "metadata/" + metadata.RECEIPT, assets.MAX_METADATA, identity["metadata_sha256"]))
    receipt = evidence / rpmdb.RECEIPT
    data = assets.read_asset(receipt, assets.MAX_METADATA)
    recorded = json.loads(data)["export"]
    files.append((receipt, "evidence/" + rpmdb.RECEIPT, assets.MAX_METADATA, hashlib.sha256(data).hexdigest()))
    files.append((evidence / rpmdb.HEADERS, "evidence/" + rpmdb.HEADERS, recorded["size"], recorded["sha256"]))
    for name, repo in tree["repositories"].items():
        for filename, digest in (("repomd.xml", repo["repomd_sha256"]), ("repomd.xml.asc", repo["signature_sha256"])):
            rel = f"{name}/repodata/{filename}"
            files.append((metadata_root / rel, "metadata/" + rel, assets.MAX_METADATA, digest))
        for entry in repo["files"]:
            rel = name + "/" + entry["href"]
            files.append((metadata_root / rel, "metadata/" + rel, entry["size"], entry["sha256"]))
    for name in SOLVER_FILES:
        source = Path(__file__).resolve().parent / name
        files.append((source, "code/" + name, 1 << 20, None))
    assets.require(len(files) <= 40 and sum(entry[2] for entry in files) <= 180 << 20, "solver inputs exceed transfer budget")
    return files


def verify_guest_solution(value, identity, source_headers):
    assets.require(isinstance(value, dict) and value.get("state") == "observed" and
                   all(value.get(key) == expected for key, expected in identity.items()) and
                   value.get("source_headers_sha256") == source_headers and
                   assets.SHA256.fullmatch(value.get("rpmdb_sha256", "")), "solver report identity differs")
    candidate = value["candidate_selection"]
    packages = candidate["packages"]
    assets.require(candidate["format"] == "ovs-webui.alma-offline-rpm-selection.v1" and
                   candidate["architecture"] == identity["architecture"] and candidate["image_sha256"] == identity["image_sha256"] and
                   candidate["rpmdb_sha256"] == value["rpmdb_sha256"] and candidate["ovs_release"] == "3.3.4-107.el9" and
                   isinstance(packages, list) and 2 <= len(packages) <= MAX_PACKAGES, "solver selection does not match its evidence")
    fields = set(stock.NEVRA_FIELDS) | {"sha256"}
    assets.require(all(set(pkg) == fields and assets.SHA256.fullmatch(pkg["sha256"]) for pkg in packages),
                   "solver package entries lack exact identities")
    package_ids = {stock.nevra_key(pkg): pkg["sha256"] for pkg in packages}
    expected = reviewed_roots(identity["architecture"])
    assets.require(len(package_ids) == len(packages) and
                   all(package_ids.get(key) == digest for key, digest in expected.items()),
                   "solver package selection does not contain the reviewed roots")
    return value


def bind_solver_boot(result, identity, before, nonce, remote):
    if result["state"] == "observed":
        try:
            final = remote(["/bin/sh", "-c", stock.GUEST_IDENTITY])
            assets.require(final.returncode == 0 and stock.parse_identity(final.stdout, nonce, identity["architecture"]) == before,
                           "same-boot solver guest identity differs")
        except (OSError, RuntimeError, ValueError, subprocess.SubprocessError):
            return {**identity, "state": "unavailable", "reason": "solver-guest-identity-unavailable"}
    return result


def observe_in_guest(work, port, nonce, observed, report, raw, run_id, attempt, metadata_root, repo_digest, exported):
    identity = guest_report_identity(report, raw, run_id, attempt, repo_digest)
    unavailable = {**identity, "state": "unavailable"}
    reason, headers = exported
    if headers is None:
        return {**unavailable, "reason": reason}
    interpreter = report["observations"]["python"]
    if interpreter["state"] != "usable" or interpreter["dnf_python"] != "available":
        return {**unavailable, "reason": "native-solver-bindings-unavailable"}
    root = f"/run/ovs-webui-alma-solver-{nonce}"
    arch = identity["architecture"]
    try:
        tree = metadata.verify_materialized(metadata_root, arch, repo_digest)
        raw_path = work / "alma-solver-stock.json"
        raw_path.write_bytes(raw)
        evidence = work / "alma-solver-rpmdb"
        evidence.mkdir(mode=0o700)
        rpmdb.publish(evidence, report, raw, run_id, attempt, "", headers)
        files = inputs_for_guest(metadata_root, tree, raw_path, evidence, identity)
        stage_deadline = time.monotonic() + 240
        for action in ("start", "seal"):
            stock.vm.guest(work, port, [GUEST_PYTHON, "-I", "-B", "-c", GUEST_STAGE, action, nonce,
                                        observed["machine_id"], report["boot_id"]])
            if action == "start":
                for source, relative, maximum, digest in files:
                    assets.require(time.monotonic() < stage_deadline, "solver transfer reached its time budget")
                    stock.vm.upload(work, port, GUEST_PYTHON, source, f"{root}/inputs/{relative}", maximum, digest)
        inputs = root + "/inputs"
        command = ["/usr/sbin/runuser", "-u", GUEST_ACCOUNT, "--", "/usr/bin/env", "-i",
                   "LC_ALL=C", f"TMPDIR={root}/work", GUEST_PYTHON, "-I", "-B", "-c", GUEST_SOLVE,
                   inputs + "/code/alma9_dry_solve.py", "--arch", arch, "--commit", identity["commit"], "--run-id", str(run_id),
                   "--run-attempt", str(attempt), "--stock-report", inputs + "/stock.json",
                   "--stock-sha256", identity["stock_report_sha256"], "--rpmdb-evidence", inputs + "/evidence",
                   "--metadata", inputs + "/metadata", "--metadata-sha256", repo_digest]
        result = stock.vm.guest(work, port, command, timeout=260, check=False)
        if result.returncode != 0:
            return {**unavailable, "reason": guest_solver_failure(result)}
        return verify_guest_solution(json.loads(result.stdout), identity, hashlib.sha256(headers).hexdigest())
    except (OSError, RuntimeError, ValueError, KeyError, TypeError, AttributeError, subprocess.SubprocessError):
        return {**unavailable, "reason": "solver-input-or-evidence-unavailable"}


def native_key(pkg):
    return pkg.name, int(pkg.epoch or 0), pkg.version, pkg.release, pkg.arch


def reviewed_roots(arch):
    return {(item.name, 0, item.version, item.release, item.arch): item.sha256 for item in assets.rpm_pins(arch)[:2]}


def selection_row(pkg, arch, root, checksum_id):
    package = native_key(pkg)
    name, epoch, version, release, package_arch = package
    checksum_type, checksum = pkg.chksum
    size = pkg.downloadsize
    assets.require(stock.RPM_NAME.fullmatch(name) and 0 <= epoch < 2**32 and stock.RPM_COMPONENT.fullmatch(version) and
                   stock.RPM_COMPONENT.fullmatch(release) and package_arch in (assets.NATIVE_ARCH[arch], "noarch") and
                   checksum_type == checksum_id and isinstance(checksum, bytes) and len(checksum) == 32 and
                   type(size) is int and 0 < size <= MAX_PACKAGE and pkg.reponame in metadata.PINS[arch],
                   "selected package lacks supported signed identity")
    prefix, signer = metadata.source(pkg.reponame, arch)
    url = urlsplit(pkg.remote_location(schemes=("file",)) or "")
    repo = unquote(urlsplit((root / pkg.reponame).as_uri()).path)
    path = unquote(url.path)
    assets.require(url.scheme == "file" and not (url.netloc or url.query or url.fragment) and path.startswith(repo + "/"),
                   "selected package escaped its local signed repository")
    relative = path[len(repo) + 1:]
    basename = f"{name}-{version}-{release}.{package_arch}.rpm"
    assets.require(relative == f"Packages/{basename}" or relative == f"Packages/{name[0].lower()}/{basename}",
                   "selected package has an unexpected repository path")
    return {**dict(zip(stock.NEVRA_FIELDS, package)), "sha256": checksum.hex(), "size": size, "repository": pkg.reponame,
            "signer": signer, "url": prefix + relative}


def resolve_only(base, arch, work, install_root, repository_root, installed_keys, checksum_id):
    report_stage("dnf-configuration")
    conf = base.conf
    conf.installroot = str(install_root)
    conf.cachedir, conf.persistdir, conf.logdir = (str(work / name) for name in ("cache", "persist", "logs"))
    conf.plugins = False
    conf.install_weak_deps = False
    if hasattr(conf, "optional_metadata_types"):
        conf.optional_metadata_types = ["filelists"]
    conf.substitutions["releasever"] = stock.RELEASE
    conf.substitutions["basearch"] = assets.NATIVE_ARCH[arch]
    conf.module_platform_id = "platform:el9"
    assets.require(not list(base.repos.iter_enabled()), "ambient RPM repositories must stay unavailable")
    for name in metadata.PINS[arch]:
        # The materializer authenticates the signed repomd and the verifier
        # rechecks its exact bytes before DNF reads the private local tree.
        base.repos.add_new_repo(name, conf, baseurl=[(repository_root / name).as_uri() + "/"],
                                skip_if_unavailable=False, deltarpm=False)
    report_stage("dnf-repository-load")
    base.fill_sack(load_system_repo=True, load_available_repos=True)
    report_stage("dnf-system-sack")
    actual = sorted(native_key(pkg) for pkg in base.sack.query().installed() if pkg.name != "gpg-pubkey")
    assets.require(actual == installed_keys, "native DNF system sack differs from observed stock packages")
    expected = reviewed_roots(arch)
    report_stage("dnf-reviewed-targets")
    available = base.sack.query().available().filter(reponame="nfv")
    for key in sorted(expected):
        name, epoch, version, release, package_arch = key
        selected = list(available.filter(name=name, epoch=epoch, version=version, release=release, arch=package_arch))
        assets.require(len(selected) == 1 and selection_row(selected[0], arch, repository_root, checksum_id)["sha256"] == expected[key],
                       "exact reviewed NFV target identity unavailable")
        base.package_install(selected[0], strict=True)
    report_stage("dnf-resolve")
    assets.require(base.resolve(allow_erasing=False) and base.transaction is not None, "locked inputs did not resolve")
    assets.require(not base.transaction.remove_set, "solution would remove or replace stock packages and requires review")
    report_stage("dnf-selection")
    installs = list(base.transaction.install_set)
    identities = {native_key(pkg) for pkg in installs}
    assets.require(2 <= len(installs) <= MAX_PACKAGES and len(identities) == len(installs) and
                   identities >= set(expected) and not identities.intersection(installed_keys) and
                   all(not key[0].startswith("openvswitch") or key in expected for key in identities),
                   "solution includes unexpected package changes")
    output = [selection_row(pkg, arch, repository_root, checksum_id) for pkg in sorted(installs, key=native_key)]
    assets.require(sum(row["size"] for row in output) <= MAX_SELECTION, "solution exceeds package acquisition budget")
    return output


def rpmdb_failure_category(stderr, database):
    stderr = stderr or b""
    tail = stderr[-MAX_DIAGNOSTIC_TAIL:]
    if len(tail) < len(stderr):
        tail = tail.partition(b"\n")[2]
    # RPM 4.16 emits the effective lock path in this C-locale error. Compare it
    # only in memory and report a fixed path class even for unknown locations.
    marker = b"can't create transaction lock on "
    private_lock = os.fsencode(database + "/.rpm.lock")
    default_locks = (b"/var/lib/rpm/.rpm.lock", b"/usr/lib/sysimage/rpm/.rpm.lock")
    for line in reversed(tail.splitlines()):
        prefix, found, lock = line.partition(marker)
        if found and prefix in (b"", b"error: "):
            if lock.startswith(private_lock + b" ("):
                return "private-lock"
            if any(lock.startswith(path + b" (") for path in default_locks):
                return "default-lock"
            return "transaction-lock"
    tail = tail.lower()
    return next((reason for reason, markers in RPMDB_NATIVE_ERRORS if any(marker in tail for marker in markers)), "unclassified")


def private_native_rpm(command, **options):
    action = RPMDB_OPERATIONS[command[-1]]
    try:
        return subprocess.run(command, capture_output=True, check=True, env={**os.environ, "LC_ALL": "C"}, **options)
    except subprocess.TimeoutExpired:
        report_stage(f"rpmdb-{action}-timeout")
        raise
    except subprocess.CalledProcessError as error:
        database = command[command.index("--dbpath") + 1]
        reason = "signal" if error.returncode < 0 else rpmdb_failure_category(error.stderr, database)
        report_stage(f"rpmdb-{action}-{reason}")
        raise
    except OSError:
        report_stage(f"rpmdb-{action}-launch")
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=assets.NATIVE_ARCH, required=True)
    parser.add_argument("--commit", required=True)
    parser.add_argument("--run-id", type=int, required=True)
    parser.add_argument("--run-attempt", type=int, required=True)
    parser.add_argument("--stock-report", type=Path, required=True)
    parser.add_argument("--stock-sha256", required=True)
    parser.add_argument("--rpmdb-evidence", type=Path, required=True)
    parser.add_argument("--metadata", type=Path, required=True)
    parser.add_argument("--metadata-sha256", required=True)
    args = parser.parse_args()
    report_stage("native-environment")
    assets.require(sys.platform == "linux" and os.geteuid() != 0 and platform.machine() == assets.NATIVE_ARCH[args.arch] and
                   read_guest_os_release() == {"ID": "almalinux", "VERSION_ID": stock.RELEASE},
                   "use a disposable unprivileged native AlmaLinux 9.9 solver")
    assets.require(re.fullmatch(r"[a-f0-9]{40}", args.commit), "exact stock workflow source revision required")
    report_stage("stock-evidence")
    raw = assets.read_asset(args.stock_report.absolute(), stock.MAX_REPORT)
    assets.require(hashlib.sha256(raw).hexdigest() == args.stock_sha256, "stock report SHA-256 differs")
    report = json.loads(raw)
    stock.validate_report(report, args.arch, args.commit)
    rows = report["observations"]["installed_rpms"]
    assets.require(rows["state"] == "observed", "exact stock RPM inventory unavailable")
    headers = rpmdb.verify(args.rpmdb_evidence.absolute(), report, raw, args.run_id, args.run_attempt)
    assets.require(headers is not None, "portable stock RPM database unavailable")
    report_stage("metadata-evidence")
    repository_root = args.metadata.absolute()
    metadata.verify_materialized(repository_root, args.arch, args.metadata_sha256)
    os.umask(0o077)
    report_stage("native-bindings")
    import dnf
    import dnf.exceptions
    import hawkey
    import rpm

    report_stage("rpmdb-path")
    dbpath = rpm.expandMacro("%{_dbpath}")
    assets.require(dbpath in RPMDB_PATHS, "unsupported native RPM database path")
    report_stage("rpmdb-replay")
    with tempfile.TemporaryDirectory(prefix="alma-dry-solve-") as folder:
        work = Path(folder).resolve()
        replayed = work / "replayed"
        replay = rpmdb.replay(headers, rows["nevra"], replayed, private_native_rpm, report_stage=report_stage)
        install_root = work / "stock-root"
        installed_db = install_root / dbpath.lstrip("/")
        installed_db.parent.mkdir(parents=True, mode=0o700, exist_ok=True)
        replayed.rename(installed_db)
        installed = [stock.nevra_key(row) for row in rows["nevra"]]
        try:
            with dnf.Base() as base:
                selection = resolve_only(base, args.arch, work, install_root, repository_root, installed, hawkey.CHKSUM_SHA256)
        except dnf.exceptions.DepsolveError as error:
            raise ValueError("native DNF could not resolve the exact local inputs") from error
        except dnf.exceptions.Error as error:
            raise ValueError("native DNF operation failed") from error
    report_stage("native-receipt")
    candidate = {"format": "ovs-webui.alma-offline-rpm-selection.v1", "architecture": args.arch, "ovs_release": "3.3.4-107.el9",
                 "image_sha256": report["image"]["sha256"], "rpmdb_sha256": replay["replay_rpmdb_sha256"],
                 "packages": [{key: row[key] for key in (*stock.NEVRA_FIELDS, "sha256")} for row in selection]}
    print(json.dumps({"state": "observed", "scope": SCOPE, "architecture": args.arch, "commit": args.commit,
                      "run_id": args.run_id, "run_attempt": args.run_attempt, "boot_id": report["boot_id"],
                      "image_sha256": report["image"]["sha256"], "stock_report_sha256": args.stock_sha256,
                      "rpmdb_sha256": replay["replay_rpmdb_sha256"], "source_headers_sha256": replay["source_headers_sha256"],
                      "metadata_sha256": args.metadata_sha256, "candidate_selection": candidate, "package_sources": selection}, indent=2))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ImportError, RuntimeError, ValueError, KeyError, TypeError, AttributeError, subprocess.SubprocessError) as error:
        reason = SOLVER_DECISIONS.get(str(error), "native-solver-unavailable")
        print(json.dumps({"state": "unavailable", "scope": SCOPE, "reason": reason}))
        sys.exit(1)
