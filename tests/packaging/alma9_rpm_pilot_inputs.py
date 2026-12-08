"""Stage reviewed Alma evidence and exact native package bytes on a hosted runner."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import sys
import tempfile
import time
from types import SimpleNamespace
from urllib.error import HTTPError
from urllib.parse import urlsplit
from urllib.request import Request, build_opener
from zipfile import BadZipFile, ZipFile

import alma9_acquire_selection as acquisition
from ubuntu_qemu_pilot import package_filename


assets, metadata, rpmdb, stock = acquisition.assets, acquisition.metadata, acquisition.rpmdb, acquisition.stock
REPOSITORY = "sampsonlor/ovs-webui"
STOCK_SOURCES = {
    metadata.HISTORICAL_PROFILE_NAME: (46208168761, "ac8f4c46bde8b48ffa9cbd36a5cf1b82df893494", 1),
    metadata.REFRESHED_PROFILE_NAME: (47776942944, "961a2922c2bd5aabca675028fe93970e33319ea8", 1),
}
STOCK_WORKFLOW = ".github/workflows/alma-stock-preflight.yml"
PACKAGE_WORKFLOW = ".github/workflows/linux-packages.yml"
PRIOR_COMMIT = "33e31ba1d9c8d31e9546e7a9495efa44871b514b"
MAX_API = 4 << 20
MAX_PAIR = 512 << 20
MAX_RPM = 256 << 20


def run_route(run_id):
    assets.require(type(run_id) is int and 0 < run_id < 10**16, "invalid GitHub Actions run ID")
    return f"/actions/runs/{run_id}"


class GitHub:
    def __init__(self, token):
        assets.require(token and "\n" not in token and "\r" not in token, "read-only GitHub Actions token required")
        self.token = token
        self.opener = build_opener(metadata.NoRedirect())

    def request(self, path):
        request = Request(f"https://api.github.com/repos/{REPOSITORY}" + path, headers={
            "Accept": "application/vnd.github+json", "Authorization": "Bearer " + self.token,
            "User-Agent": "ovs-webui-alma-fixture", "X-GitHub-Api-Version": "2022-11-28",
        })
        return self.opener.open(request, timeout=20)

    def json(self, path):
        with self.request(path) as reply:
            data = reply.read(MAX_API + 1)
            assets.require(reply.status == 200 and 0 < len(data) <= MAX_API, "GitHub Actions API response exceeds bound")
        return json.loads(data)

    def download(self, row, output):
        try:
            with self.request(f"/actions/artifacts/{row['id']}/zip"):
                raise RuntimeError("GitHub artifact did not provide a temporary download URL")
        except HTTPError as error:
            with error:
                assets.require(error.code == 302, f"GitHub artifact download returned HTTP {error.code}")
                url = error.headers["Location"]
        parsed = urlsplit(url)
        host = parsed.hostname or ""
        assets.require(parsed.scheme == "https" and parsed.port in (None, 443) and parsed.username is None and
                       parsed.password is None and (host.endswith(".blob.core.windows.net") or
                                                    host.endswith(".actions.githubusercontent.com")),
                       "GitHub artifact storage origin differs")
        # Never send the Actions token to the temporary storage URL.
        request = Request(url, headers={"Accept-Encoding": "identity", "User-Agent": "ovs-webui-alma-fixture"})
        checksum, count = hashlib.sha256(), 0
        bound = row["size_in_bytes"]
        budget = 360 if bound > 32 << 20 else 150
        deadline = time.monotonic() + budget
        with self.opener.open(request, timeout=20) as reply, output.open("xb") as target:
            while block := reply.read1(min(metadata.CHUNK, bound + 1 - count)):
                count += len(block)
                assets.require(count <= bound, "GitHub artifact exceeds its published byte count")
                assets.require(time.monotonic() <= deadline, "GitHub artifact download reached its time limit")
                target.write(block)
                checksum.update(block)
            assets.require(reply.status == 200 and count == bound and time.monotonic() <= deadline and
                           "sha256:" + checksum.hexdigest() == row["digest"], "GitHub artifact size or SHA-256 differs")


def check_run(doc, run_id, commit, workflow, events, *, statuses=("completed",)):
    assets.require(doc["id"] == run_id and doc["head_sha"] == commit and doc["path"].split("@", 1)[0] == workflow and
                   doc["event"] in events and doc["status"] in statuses and
                   doc["repository"]["full_name"] == doc["head_repository"]["full_name"] == REPOSITORY and
                   type(doc["run_attempt"]) is int and 1 <= doc["run_attempt"] <= 999,
                   "GitHub Actions workflow, repository, event or exact revision differs")
    if doc["event"] == "push":
        assets.require(doc["head_branch"] == "main", "package push must be to main")


def exact_job(api, run, name):
    attempt = run["run_attempt"]
    response = api.json(run_route(run["id"]) + f"/attempts/{attempt}/jobs?per_page=100")
    assets.require(response["total_count"] == len(response["jobs"]), "too many jobs in the exact Actions attempt")
    rows = [row for row in response["jobs"] if row["name"] == name]
    assets.require(len(rows) == 1, "missing or duplicated native Actions job")
    job = rows[0]
    assets.require((job["run_id"], job["run_attempt"], job["head_sha"], job["status"], job["conclusion"]) ==
                   (run["id"], attempt, run["head_sha"], "completed", "success"), "exact native Actions job did not succeed")
    return job


def exact_artifact(api, run, job, name, limit, pin=None):
    response = api.json(run_route(run["id"]) + "/artifacts?per_page=100")
    assets.require(response["total_count"] == len(response["artifacts"]), "too many artifacts in the exact Actions run")
    rows = [row for row in response["artifacts"] if row["name"] == name and row["expired"] is False and
            job["started_at"] <= row["created_at"] <= job["completed_at"]]
    assets.require(len(rows) == 1, "missing, expired or duplicated artifact from the exact native job")
    row = rows[0]
    assets.require((row["workflow_run"]["id"], row["workflow_run"]["head_sha"]) == (run["id"], run["head_sha"]) and
                   type(row["id"]) is int and 0 < row["id"] < 10**16 and
                   type(row["size_in_bytes"]) is int and 0 < row["size_in_bytes"] <= limit and
                   re.fullmatch(r"sha256:[a-f0-9]{64}", row["digest"]), "unexpected native artifact evidence")
    if pin is not None:
        assets.require((row["id"], row["digest"]) == (pin["id"], "sha256:" + pin["sha256"]),
                       "stock artifact ID or SHA-256 differs from the reviewed acquisition")
    return row


def unpack(archive, root, members, *, exact=True):
    with ZipFile(archive) as bundle:
        entries = bundle.infolist()
        names = {entry.filename for entry in entries}
        assets.require(len(entries) == len(names) <= 32 and set(members) <= names and (not exact or set(members) == names),
                       "unexpected native artifact ZIP layout")
        for name, limit in members.items():
            item = bundle.getinfo(name)
            assets.require(stat.S_IFMT(item.external_attr >> 16) in (0, stat.S_IFREG) and 0 < item.file_size <= limit,
                           "invalid native artifact ZIP member type or size")
            target = root / name
            target.parent.mkdir(mode=0o700, exist_ok=True)
            count = 0
            with bundle.open(item) as source, target.open("xb") as destination:
                while block := source.read(min(metadata.CHUNK, item.file_size + 1 - count)):
                    count += len(block)
                    assets.require(count <= item.file_size, "ZIP member exceeded declared size")
                    destination.write(block)
            assets.require(count == item.file_size, "incomplete native artifact ZIP member")


def package_inputs(work, api, row, commit, arch, kind="rpm"):
    assets.require(kind in ("rpm", "tar"), "unsupported Alma application package format")
    pair = work / "pair"
    pair.mkdir(mode=0o700)
    archive = work / "pair.zip"
    entries = {f"{slot}/{package_filename(version, arch, kind)}": MAX_RPM
               for slot, version in (("prior", "0.1.0"), ("candidate", "0.1.1"))}
    api.download(row, archive)
    unpack(archive, pair, {"pair.json": 32 << 10, **entries}, exact=False)
    doc = json.loads(assets.read_asset(pair / "pair.json", 32 << 10))
    assets.require(doc["architecture"] == arch and type(doc["release"]) is int and doc["release"] == 1,
                   "native package pair architecture or release differs")
    for name, sha, version in zip(entries, (PRIOR_COMMIT, commit), ("0.1.0", "0.1.1")):
        entry = doc["packages"][name.split("/", 1)[0]]
        artifact = entry["formats"][kind]
        assets.require((entry["commit"], entry["version"], artifact["file"]) == (sha, version, name) and
                       assets.SHA256.fullmatch(artifact["sha256"]) and stock.digest(pair / name) == artifact["sha256"],
                       f"native {kind} pair revision, path or checksum differs")
    assets.require(doc["packages"]["prior"]["formats"][kind]["sha256"] !=
                   doc["packages"]["candidate"]["formats"][kind]["sha256"], f"native {kind} pair bytes must differ")


def reviewed_stock(profile_name, arch, api):
    assets.require(profile_name in STOCK_SOURCES, "unknown reviewed stock source")
    run_id, commit, attempt = STOCK_SOURCES[profile_name]
    reviewed_path = Path(__file__).with_name(f"alma9_native_solve_{run_id}.json")
    reviewed = json.loads(assets.read_asset(reviewed_path, assets.MAX_METADATA))
    assets.require((reviewed["run_id"], reviewed["run_attempt"], reviewed["head"], reviewed["event"]) ==
                   (run_id, attempt, commit, "workflow_dispatch") and
                   reviewed["scope"] == "alma-hosted-rpm-acquisition-only" and
                   set(reviewed["architectures"]) == set(assets.NATIVE_ARCH), "unexpected reviewed stock source")
    pins = reviewed["architectures"][arch]
    run = api.json(run_route(run_id))
    check_run(run, run_id, commit, STOCK_WORKFLOW, {"workflow_dispatch"})
    assets.require(run["conclusion"] == "success" and run["run_attempt"] == attempt,
                   "reviewed stock solver attempt did not succeed")
    job = exact_job(api, run, f"AlmaLinux 9.9 stock preflight ({arch})")
    if profile_name == metadata.REFRESHED_PROFILE_NAME:
        assets.require(job["id"] == pins["native_job_id"] and
                       pins["metadata_sha256"] == metadata.REFRESHED_PROFILE.receipts[arch],
                       "refreshed native solver job or metadata receipt differs")
    return run, job, pins


def stage(args, api):
    arch = args.arch
    run, job, pins = reviewed_stock(args.evidence_profile, arch, api)
    layouts = {
        "report": (f"alma-9.9-stock-preflight-{arch}", {"alma-stock-preflight.json": stock.MAX_REPORT}),
        "rpmdb": (f"alma-9.9-stock-rpmdb-{arch}", {rpmdb.RECEIPT: assets.MAX_METADATA, rpmdb.HEADERS: rpmdb.MAX_EXPORT}),
        "solver": (f"alma-9.9-stock-dry-solve-{arch}", {"alma-stock-solver.json": acquisition.MAX_SOLVE_REPORT}),
    }
    rows = {key: exact_artifact(api, run, job, name, sum(members.values()) + (1 << 20), pins["artifacts"][key])
            for key, (name, members) in layouts.items()}
    build = api.json(run_route(args.package_run))
    check_run(build, args.package_run, args.candidate, PACKAGE_WORKFLOW, {"pull_request", "push", "workflow_dispatch"},
              statuses=("completed", "in_progress"))
    native = exact_job(api, build, f"Native package pair build and inspection ({arch})")
    pair = exact_artifact(api, build, native, f"internal-linux-package-pair-{arch}", MAX_PAIR)

    output = args.output.absolute()
    assets.require(output.parent.resolve(strict=True) == output.parent and not os.path.lexists(output),
                   "use a new canonical private input directory")
    with tempfile.TemporaryDirectory(prefix="alma-rpm-pilot-inputs-", dir=output.parent) as directory:
        work = Path(directory).resolve()
        for key, row in rows.items():
            archive = work / (key + ".zip")
            destination = work / key
            destination.mkdir(mode=0o700)
            api.download(row, archive)
            unpack(archive, destination, layouts[key][1])

        tree = work / "metadata"
        digest = metadata.materialize(arch, tree, args.signed_indices, args.objects, profile_name=args.evidence_profile,
                                      offline=args.evidence_profile == metadata.REFRESHED_PROFILE_NAME)
        assets.require(digest == pins["metadata_sha256"], "signed repositories differ from the observed solve")
        keys = work / "keys"
        keys.mkdir(mode=0o700)
        for signer, name in acquisition.KEY_FILES.items():
            key = keys / (name + ".key")
            if args.signed_indices is None:
                metadata.download(metadata.KEYS[signer][0], key, assets.MAX_METADATA)
            else:
                key.write_bytes(assets.read_asset(args.signed_indices / key.name, assets.MAX_METADATA))
        ready = work / "ready"
        ready.mkdir(mode=0o700)
        raw_stock = work / "report/alma-stock-preflight.json"
        acquisition_args = SimpleNamespace(
            arch=arch, commit=run["head_sha"], run_id=run["id"], run_attempt=run["run_attempt"],
            stock_report=raw_stock, rpmdb_evidence=work / "rpmdb", solver_report=work / "solver/alma-stock-solver.json",
            solver_sha256=pins["solver_sha256"], metadata=tree, metadata_sha256=digest, keys=keys,
            output=ready / "inputs", rpm_cache=args.rpm_cache, fetch=True,
        )
        acquisition.materialize(acquisition_args, profile_name=args.evidence_profile)
        receipt = ready / "inputs/acquisition.json"
        assets.require(stock.digest(receipt) == pins["acquisition_sha256"], "materialized signed RPM receipt differs from the review")
        raw_stock.rename(ready / "inputs/stock.json")
        package_inputs(work, api, pair, args.candidate, arch, args.format)
        (work / "pair").rename(ready / "pair")
        # Never retain private downloads or credentials in the staged outputs.
        identity = {"stock_run": run["id"], "evidence_commit": run["head_sha"], "acquisition_sha256": pins["acquisition_sha256"],
                    "candidate": args.candidate, "architecture": arch, "package_run": args.package_run,
                    "package_artifact": {"id": pair["id"], "digest": pair["digest"]}}
        if args.format == "tar":
            identity["application_format"] = args.format
        (ready / "sources.json").write_text(json.dumps(identity, indent=2) + "\n", encoding="ascii")
        ready.rename(output)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=assets.NATIVE_ARCH, required=True)
    parser.add_argument("--candidate", required=True)
    parser.add_argument("--package-run", type=int, required=True)
    parser.add_argument("--evidence-profile", choices=STOCK_SOURCES, default=metadata.HISTORICAL_PROFILE_NAME)
    parser.add_argument("--format", choices=("rpm", "tar"), default="rpm")
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--signed-indices", type=Path, help="optional already-reviewed frozen signed indices and public keys")
    parser.add_argument("--objects", type=Path, help="optional preexisting content-addressed repository objects")
    parser.add_argument("--rpm-cache", type=Path, help="optional preexisting exact RPM bytes")
    args = parser.parse_args()
    assets.require(os.environ.get("GITHUB_REPOSITORY") == REPOSITORY and os.environ.get("GITHUB_SHA") == args.candidate and
                   os.environ.get("GITHUB_EVENT_NAME") == "workflow_dispatch" and re.fullmatch(r"[a-f0-9]{40}", args.candidate),
                   "manual same-repository pilot with exact candidate and package run required")
    os.umask(0o077)
    stage(args, GitHub(os.environ.get("GH_TOKEN", "")))


if __name__ == "__main__":
    try:
        main()
    except HTTPError as error:
        sys.exit(f"Alma pilot inputs unavailable: authenticated source returned status {error.code}")
    except (BadZipFile, KeyError, OSError, RuntimeError, TypeError, ValueError) as error:
        message = str(error)
        reason = message if type(error) in (ValueError, RuntimeError) and re.fullmatch(r"[A-Za-z0-9 .,:_-]{1,180}", message) else (
            "invalid, unavailable or incomplete reviewed input")
        sys.exit(f"Alma pilot inputs unavailable: {reason}")
