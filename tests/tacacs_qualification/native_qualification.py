"""Opt-in, hosted-only qualification for the pinned TACACS+ interop fixture."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shutil
import socket
import stat
import subprocess
import sys
import tarfile
import tempfile
import threading
import time


SOURCE_COMMIT = "27afb13b003d2cf198124a81968f97481d846809"
SOURCE_SHA256 = "124d9c99633e3c041cc2383cdf19e7c7fa1f8b7f43d6c19288437322fb876279"
SOURCE_PREFIX = "event-driven-servers-" + SOURCE_COMMIT
PROTOTYPES = {
    "pap.go": ("tacacspreview", "865866277b6af87c9bf856525d2a2d9fa8d0c65b0596120d23d44443d109f80c"),
    "trust.go": ("tacacstrustpreview", "7cf1245db8a9c6d4957172a58c0b3ec149ae2ba331193d8a8a9625651c6a9107"),
}
CONFIG_REJECTED = "pinned tac_plus-ng TLS configuration rejected"
CASE_RESULTS = {
    "pass": "pap-pass",
    "fail": "pap-fail",
    "wrong-server-ca": "server-untrusted",
    "wrong-server-san": "server-untrusted",
    "revoked-server": "server-revoked",
    "no-client-certificate": "transport-denied",
    "wrong-client-ca": "transport-denied",
    "marker-client-control": "pap-pass",
    "marker-revoked-client": "transport-denied",
    "unlisted-client-after-signed-crl": "pap-pass",
    "refused": "connection-refused",
    "timed-out": "timeout",
    "tls12-denied": "transport-denied",
    "blocked-endpoint": "destination-denied",
    "blocked-plaintext-port": "destination-denied",
}
CASE_OUTCOMES = frozenset(CASE_RESULTS.values()) | {
    "local-error", "pap-provider-error", "protocol-denied", "reply-unavailable", "request-denied", "unexpected-handshake",
}
CLIENT_CRL_RESULTS = {
    "client-crl-clear": "no-revocation",
    "client-crl-missing": "withheld",
    "client-crl-stale": "withheld",
    "client-crl-foreign": "withheld",
    "client-crl-tampered": "withheld",
    "client-crl-revoked": "published",
}
HERE = Path(__file__).resolve().parent
HOST_NETNS = Path("/proc/self/ns/net")


def require(predicate, reason):
    if not predicate:
        raise ValueError(reason)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def hosted():
    if not (sys.platform == "linux" and os.getenv("GITHUB_ACTIONS") == "true" and
            os.getenv("RUNNER_ENVIRONMENT") == "github-hosted" and platform.machine() in ("x86_64", "aarch64")):
        return False
    release = platform.freedesktop_os_release()
    return release.get("ID") == "ubuntu" and release.get("VERSION_ID") == "24.04"


def small_file(path, maximum):
    meta = path.lstat()
    require(stat.S_ISREG(meta.st_mode) and 0 < meta.st_size <= maximum, "reviewed fixture input has invalid size or type")
    return path.read_bytes()


def extract_reviewed_source(data, destination):
    require(digest(data) == SOURCE_SHA256, "upstream source archive digest differs")
    from io import BytesIO
    with tarfile.open(fileobj=BytesIO(data), mode="r:gz") as archive:
        members = archive.getmembers()
        require(0 < len(members) <= 2048 and sum(row.size for row in members) < 24 << 20,
                "upstream source exceeds file budget")
        require(all((row.isfile() or row.isdir()) and row.name.split("/", 1)[0] == SOURCE_PREFIX
                    for row in members), "unexpected source archive members")
        archive.extractall(destination, members=members, filter="data")
    return destination / SOURCE_PREFIX


def source_text(raw, name):
    package, checksum = PROTOTYPES[name]
    prefix = f"package {package}\n".encode("ascii")
    require(digest(raw) == checksum and raw.count(prefix) == 1, "Go prototype bytes differ from the reviewed source")
    return raw.replace(prefix, b"package main\n", 1)


def quiet(argv, *, timeout, stage, cwd=None, env=None, capture=False):
    result = subprocess.run(argv, cwd=cwd, env=env, timeout=timeout, stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE if capture else subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    require(result.returncode == 0, stage)
    return result.stdout


def build_pinned_daemon(source):
    # Upstream's own test runner uses serial Make. Generated headers and
    # directories have undeclared ordering dependencies in this source tree.
    with tempfile.TemporaryFile() as transcript:
        result = subprocess.run(["make", "-j1"], cwd=source, timeout=360, stdin=subprocess.DEVNULL,
                                stdout=transcript, stderr=subprocess.STDOUT)
        if result.returncode != 0:
            # Capture bounded compiler/build diagnostics before creating any
            # credentials, test configuration, or native authentication input.
            length = transcript.tell()
            transcript.seek(max(0, length - (16 << 10)))
            tail = transcript.read().decode("utf-8", errors="replace").replace(str(source), "<source>")
            diagnostics = [line.strip()[:220] for line in tail.splitlines()
                           if any(marker in line for marker in ("error:", "Error ", "No rule to make target", "No such file"))]
            for line in diagnostics[-8:]:
                print("TACACS build: " + re.sub(r"[^ -~]", "?", line), file=sys.stderr)
            raise ValueError("pinned upstream serial compilation failed")


def build(work, archive):
    source = extract_reviewed_source(small_file(archive, 8 << 20), work)
    runtime_lib = work / "runtime-lib"
    runtime_lib.mkdir(mode=0o700)
    for tool in ("perl", "make", "cc", "pkg-config", "go"):
        require(shutil.which(tool), "hosted build dependencies unavailable")
    quiet(["pkg-config", "--exists", "openssl", "libpcre2-8"], timeout=10, stage="required TLS or PCRE2 headers unavailable")
    quiet(["pkg-config", "--atleast-version=3.0", "openssl"], timeout=10, stage="requires OpenSSL 3.x")
    quiet(["perl", "configure", "--with-cc=cc", f"--libarchdir={runtime_lib}", "--without-doc", "--without-pam", "--without-curl",
           "--without-ldap", "--without-sctp", "tac_plus-ng"], cwd=source, timeout=45, stage="pinned upstream configure failed")
    configs = list((source / "build").glob("Makefile.inc.*"))
    require(len(configs) == 1 and b"WITH_SSL=1\n" in small_file(configs[0], 64 << 10),
            "pinned upstream compilation lacks verified TLS support")
    build_pinned_daemon(source)
    executables = list((source / "build").glob("*/tac_plus-ng/tac_plus-ng"))
    require(len(executables) == 1 and executables[0].is_file() and not executables[0].is_symlink(), "unexpected upstream binary layout")
    daemon = executables[0]
    # Link-time MAVIS lives under the build tree. Stage only the reviewed
    # library in the private runpath instead of installing it on the host.
    library = daemon.parent.parent / "mavis" / "libmavis.so"
    (runtime_lib / library.name).write_bytes(small_file(library, 16 << 20))
    cdir = work / "client-source"
    cdir.mkdir(mode=0o700)
    for name in ("client.go", "client_revocation.go", "client_test.go"):
        (cdir / name).write_bytes(small_file(HERE / "testdata" / name, 64 << 10))
    (cdir / "go.mod").write_text("module tacacsnativelab\n\ngo 1.27.4\n", encoding="ascii")
    for name in PROTOTYPES:
        shared = HERE.parent.parent / "internal" / "tacacstrustpreview" / name
        source_path = shared if name == "trust.go" else HERE / "testdata" / name
        (cdir / name).write_bytes(source_text(small_file(source_path, 64 << 10), name))
    client = work / "client"
    goenv = {**os.environ, "GOTOOLCHAIN": "local", "GOPROXY": "off", "GOSUMDB": "off", "CGO_ENABLED": "0"}
    version = quiet(["go", "env", "GOVERSION"], cwd=cdir, env=goenv, timeout=10, stage="reviewed Go version unavailable", capture=True)
    require(version.strip() == b"go1.27.4", "reviewed Go 1.27.4 toolchain required")
    quiet(["go", "test", "-count=1", "."], cwd=cdir, env=goenv, timeout=60, stage="offline TLS regression failed")
    quiet(["go", "build", "-trimpath", "-o", str(client), "."], cwd=cdir, env=goenv, timeout=120, stage="reviewed Go client compilation failed")
    return daemon, client


def render_config(directory, password):
    require(re.fullmatch(r"[a-f0-9]{40}", password) and re.fullmatch(r"/[A-Za-z0-9_./-]+", str(directory)),
            "invalid synthetic fixture provisioning")
    return f"""id = spawnd {{
    background = no
    listen {{
        address = 127.0.0.1
        port = 1300
        protocol = TCP
        tls = TLSv1.3
        aaa.protocol = tacacs.tls
        haproxy = no
    }}
    spawn {{ instances min = 1 instances max = 1 }}
}}
id = tac_plus-ng {{
    tls cert-file = "{directory / 'server.pem'}"
    tls key-file = "{directory / 'server.key'}"
    tls ca-file = "{directory / 'client-ca.pem'}"
    tls crl-dir = "{directory / 'revocation-markers'}"
    tls accept expired = no
    tls auto-detect = no
    tls psk = no
    host fixture-loopback {{
        address = 127.0.0.1/32
        tls.peer.cert.validation = cert
        tls.peer.cert.san.validation = yes
    }}
    user interopfixture {{
        password pap = clear "{password}"
        profile {{ script {{ deny }} }}
    }}
}}
"""


def listener_set():
    listeners = set()
    for name in ("tcp", "tcp6"):
        path = Path("/proc/net") / name
        if not path.exists() and name == "tcp6":
            continue
        for line in path.read_text(encoding="ascii").splitlines()[1:]:
            items = line.split()
            if items[3] == "0A":
                listeners.add((name, items[1]))
    return listeners


def assert_namespace(outer):
    require(hosted() and os.getuid() > 0 and os.getpid() == 1 and re.fullmatch(r"net:\[[0-9]+\]", outer) and
            HOST_NETNS.readlink().as_posix() != outer, "managed interop requires the isolated hosted namespace")
    interfaces = [name for _, name in socket.if_nameindex()]
    require(interfaces == ["lo"] and not listener_set(), "namespace is not private or already has a listener")


def qualify_client_crl_imports(client, fixture):
    markers = fixture / "revocation-markers"
    results = {}
    for name, expected in CLIENT_CRL_RESULTS.items():
        result = run_fixture_case(client, fixture, name)
        require(result == expected, f"unexpected signed client CRL result for {name}")
        if expected != "published":
            require(not any(markers.iterdir()), "withheld client CRL changed the marker directory")
        results[name] = result

    issuers = list(markers.iterdir())
    require(len(issuers) == 1 and re.fullmatch(r"[a-f0-9]{40}", issuers[0].name) and
            not issuers[0].is_symlink() and issuers[0].is_dir(), "invalid fixture revocation marker identity")
    entries = list(issuers[0].iterdir())
    require(len(entries) == 1 and entries[0].name == "0f" and
            stat.S_ISREG(entries[0].lstat().st_mode) and entries[0].lstat().st_size == 0,
            "invalid fixture revocation marker identity")
    return results


def validate_fixture_config(daemon, config):
    # Enable diagnostics without a terminal. The parser can echo the
    # configuration around an error, so keep the transcript private.
    with tempfile.TemporaryFile() as transcript:
        result = subprocess.run([daemon, "-D", "-P", config], timeout=10, stdin=subprocess.DEVNULL,
                                stdout=transcript, stderr=subprocess.STDOUT)
        if result.returncode:
            transcript.seek(max(0, transcript.tell() - 4096))
            diagnostic = re.search(re.escape(os.fsencode(config)) + rb":([1-9][0-9]{0,2}): ", transcript.read())
            location = f" at line {int(diagnostic[1])}" if diagnostic else ""
            raise ValueError(f"{CONFIG_REJECTED}{location} (exit {result.returncode})")


def dispatch_fixture(daemon, client, work, outer):
    assert_namespace(outer)
    require(work.resolve() == work and stat.S_IMODE(work.stat().st_mode) == 0o700 and work.stat().st_uid == os.getuid() and
            daemon.is_relative_to(work) and client == work / "client", "unexpected private fixture paths")
    quiet([daemon, "-v"], timeout=10, stage="pinned tac_plus-ng runtime startup failed")
    fixture = work / "native-private"
    fixture.mkdir(mode=0o700)
    (fixture / "revocation-markers").mkdir(mode=0o700)
    quiet([client, fixture, "provision"], timeout=10, stage="ephemeral certificate provisioning failed")
    password = small_file(fixture / "fixture-password", 64).decode("ascii")
    config = fixture / "tac_plus-ng.cfg"
    descriptor = os.open(config, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(descriptor, "w") as file:
        file.write(render_config(fixture, password))
    validate_fixture_config(daemon, config)
    with subprocess.Popen([daemon, config], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL) as server:
        try:
            deadline = time.monotonic() + 10
            bound = {("tcp", "0100007F:0514")}
            while listener_set() != bound:
                require(server.poll() is None and time.monotonic() < deadline, "exact TLS loopback listener did not become ready")
                time.sleep(0.05)
            results = {}
            client_crl_import = {}
            for name, expected in CASE_RESULTS.items():
                if name == "marker-revoked-client":
                    require(results.get("marker-client-control") == "pap-pass",
                            "fixture marker control did not authenticate")
                    client_crl_import = qualify_client_crl_imports(client, fixture)
                if name == "timed-out":
                    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as stall:
                        stall.bind(("127.0.0.1", 1301))
                        stall.listen(1)
                        stall.settimeout(3)
                        accepted = threading.Event()
                        release = threading.Event()

                        def hold():
                            with stall.accept()[0]:
                                accepted.set()
                                release.wait(3)

                        worker = threading.Thread(target=hold, daemon=True)
                        worker.start()
                        try:
                            result = run_fixture_case(client, fixture, name)
                        finally:
                            release.set()
                            worker.join(timeout=4)
                        require(accepted.is_set() and not worker.is_alive(), "timeout fixture did not accept exactly one connection")
                else:
                    result = run_fixture_case(client, fixture, name)
                outcome = result if result in CASE_OUTCOMES else "unrecognized"
                require(result == expected, f"unexpected TACACS+ result for {name} (observed {outcome})")
                results[name] = result
            require(listener_set() == bound, "unexpected extra listener on completion")
        finally:
            if server.poll() is None:
                server.terminate()
                try:
                    server.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    server.kill()
                    server.wait(timeout=3)
    return {"cases": results, "signed_client_crl_import": client_crl_import}


def run_fixture_case(client, directory, name):
    return quiet([client, directory, name], timeout=7, stage=f"fixture client failed: {name}", capture=True).decode("ascii").strip()


def qualification(archive):
    require(hosted() and os.getuid() > 0, "requires an unprivileged hosted Ubuntu 24.04 runner")
    outer = HOST_NETNS.readlink().as_posix()
    temporary = Path(os.environ["RUNNER_TEMP"]).resolve(strict=True)
    require(temporary.stat().st_uid == os.getuid(), "hosted fixture temporary directory differs")
    with tempfile.TemporaryDirectory(prefix="tacacs-fixture-", dir=temporary) as folder:
        work = Path(folder)
        daemon, client = build(work, archive)
        # Only the root-owned namespace wrapper can change the new link. The
        # fixture and both reviewed executables run as the caller without sudo.
        wrapper = """[ "$(readlink /proc/self/ns/net)" != "$1" ]
/usr/sbin/ip link set dev lo up
exec /usr/bin/setpriv --reuid "$2" --regid "$3" --clear-groups --no-new-privs \
  /usr/bin/env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin GITHUB_ACTIONS=true RUNNER_ENVIRONMENT=github-hosted \
  OVS_TACACS_OUTER_NETNS="$1" /usr/bin/python3 -I -B "$4" --private-worker "$5" "$6" "$7"
"""
        args = ["sudo", "-n", "--", "unshare", "--net", "--pid", "--fork", "--kill-child", "--mount-proc",
                "/bin/sh", "-eu", "-c", wrapper, "tacacs-fixture", outer, str(os.getuid()), str(os.getgid()),
                __file__, str(daemon), str(client), str(work)]
        result = subprocess.run(args, timeout=120, stdin=subprocess.DEVNULL, capture_output=True)
        require(result.returncode == 0, approved_worker_failure(result.stderr))
        evidence = json.loads(result.stdout)
        require(evidence == {"cases": CASE_RESULTS, "signed_client_crl_import": CLIENT_CRL_RESULTS},
                "private worker evidence differs")
        return {"source_commit": SOURCE_COMMIT, "source_sha256": SOURCE_SHA256,
                "daemon_sha256": digest(small_file(daemon, 32 << 20)),
                "mavis_sha256": digest(small_file(work / "runtime-lib" / "libmavis.so", 16 << 20)),
                "prototype_sha256": {name: info[1] for name, info in PROTOTYPES.items()}, "arch": platform.machine(),
                "tls": "1.3", "address_boundary": "private-loopback", **evidence,
                "server_side_client_crl": "native-marker-only"}


def approved_worker_failure(stderr):
    # A subprocess can report only fixed stages, case names and outcomes.
    match = re.fullmatch(rb"TACACS_LAB_FAILED: (.*?)\n", stderr)
    safe = {"managed interop requires the isolated hosted namespace", "namespace is not private or already has a listener",
            "unexpected private fixture paths", "ephemeral certificate provisioning failed",
            "pinned tac_plus-ng runtime startup failed", "exact TLS loopback listener did not become ready",
            "timeout fixture did not accept exactly one connection", "unexpected extra listener on completion",
            "invalid fixture revocation marker identity", "fixture marker control did not authenticate",
            "withheld client CRL changed the marker directory"}
    message = match[1].decode("ascii", errors="replace") if match else ""
    case = re.fullmatch(r"unexpected TACACS\+ result for ([a-z0-9-]+) \(observed ([a-z-]+)\)", message)
    if case and case[1] in CASE_RESULTS and case[2] in CASE_OUTCOMES | {"unrecognized"}:
        return message
    safe.update(f"fixture client failed: {name}" for name in CASE_RESULTS.keys() | CLIENT_CRL_RESULTS.keys())
    safe.update(f"unexpected signed client CRL result for {name}" for name in CLIENT_CRL_RESULTS)
    if message in safe or re.fullmatch(re.escape(CONFIG_REJECTED) +
                                       r"(?: at line [1-9][0-9]{0,2})? \(exit -?[1-9][0-9]{0,2}\)", message):
        return message
    return "private TACACS+ worker failed"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--archive", type=Path)
    parser.add_argument("--private-worker", nargs=3, type=Path, help=argparse.SUPPRESS)
    args = parser.parse_args()
    try:
        if args.private_worker and args.archive is None:
            daemon, client, work = args.private_worker
            result = dispatch_fixture(daemon, client, work, os.getenv("OVS_TACACS_OUTER_NETNS", ""))
        elif args.archive and not args.private_worker:
            result = qualification(args.archive)
        else:
            raise ValueError("one reviewed archive is required")
        print(json.dumps(result, sort_keys=True))
        return 0
    except ValueError as error:
        print(f"TACACS_LAB_FAILED: {error}", file=sys.stderr)
    except (OSError, subprocess.TimeoutExpired):
        print("TACACS_LAB_FAILED: fixture I/O or deadline exceeded", file=sys.stderr)
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
