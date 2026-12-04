"""Opt-in, hosted-only qualification for the pinned TACACS+ interop fixture."""

import argparse
from contextlib import closing
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shutil
import socket
import sqlite3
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
FIXTURE_HANDSHAKE_PATCH_SHA256 = "a7f6f933ff9bf2941e7c07e4b972120d1815e029fe328229e21b9b9724696543"
FIXTURE_RECEIPT_PATCH_SHA256 = "e3f157bd99fbb14daf364608e2b7f66eb0a6b259716ef441e390009766abb485"
FIXTURE_RECEIPT_PROVEN = "single-receipt-reoffered-full-reauthentication-proven"
EMPTY_CERT_CONTROL_UNPROVEN = "upstream-missing-certificate-control-unproven"
POSITIVE_RECEIPT_UNOBSERVED = "upstream-receipt-unobserved"
PROTOTYPES = {
    "pap.go": ("tacacstrustpreview", "b4427d2ef109bb2ea38377b539f1c28bea787d6c9886a90a77f6d52bdf8ccf38"),
    "trust.go": ("tacacstrustpreview", "d8b100faab7f162cafac8048c9592cab48508acf9c1d6e6c761ac916fbae496e"),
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
MANAGER_DESTINATION = "127.0.0.1:1300"
MANAGER_LISTENER = {("tcp", "0100007F:0514")}
MANAGER_TLS_OUTCOMES = {
    "TACACS_LIVE_TLS_BOUND_HANDSHAKES_OBSERVED": "observed",
    "TACACS_LIVE_PEER_RECEIPT_UNOBSERVED": "withheld",
    "TACACS_LIVE_MISSING_CERTIFICATE_REFUSAL_UNPROVEN": "withheld",
    "TACACS_LIVE_UNTRUSTED_CERTIFICATE_REFUSAL_UNPROVEN": "withheld",
    "TACACS_LIVE_CLIENT_CERTIFICATE_NOT_REQUESTED": "withheld",
    "TACACS_LIVE_TRANSPORT_UNAVAILABLE": "withheld",
    "TACACS_LIVE_SERVER_TRUST_UNPROVEN": "withheld",
    "TACACS_LIVE_CLIENT_NOT_ADMITTED": "withheld",
    "TACACS_LIVE_UNEXPECTED_APPLICATION_DATA": "withheld",
}
MANAGER_PAP_OUTCOMES = {
    "TACACS_PAP_TRIAL_ACCEPTED": "accepted",
    "TACACS_PAP_TRIAL_REJECTED": "rejected",
    "TACACS_PAP_TRIAL_PROVIDER_ERROR": "provider-error",
    "TACACS_PAP_TRIAL_TIMED_OUT": "withheld",
    "TACACS_PAP_TRIAL_UNAVAILABLE": "withheld",
    "TACACS_PAP_TRIAL_INVALID_REPLY": "withheld",
    **{reason: status for reason, status in MANAGER_TLS_OUTCOMES.items() if status == "withheld"},
}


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


def build(work, archive, *, patch_handshake=False, patch_receipt=False):
    source = extract_reviewed_source(small_file(archive, 8 << 20), work)
    reviewed = []
    if patch_handshake or patch_receipt:
        reviewed.append(("require-client-certificate.fixture.patch", FIXTURE_HANDSHAKE_PATCH_SHA256))
    if patch_receipt:
        reviewed.append(("single-receipt.fixture.patch", FIXTURE_RECEIPT_PATCH_SHA256))
    for name, pin in reviewed:
        patch = small_file(HERE / name, 16 << 10)
        require(digest(patch) == pin, "fixture upstream patch digest differs")
        checked_patch = work / name
        checked_patch.write_bytes(patch)
        quiet(["git", "apply", "--whitespace=error", "--check", checked_patch], cwd=source, timeout=10,
              stage="reviewed fixture upstream patch does not apply")
        quiet(["git", "apply", "--whitespace=error", checked_patch], cwd=source, timeout=10,
              stage="reviewed fixture upstream patch could not be applied")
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
    for name in ("client.go", "client_receipt.go", "client_revocation.go", "client_test.go"):
        (cdir / name).write_bytes(small_file(HERE / "testdata" / name, 64 << 10))
    (cdir / "go.mod").write_text("module tacacsnativelab\n\ngo 1.27.4\n", encoding="ascii")
    for name in PROTOTYPES:
        shared = HERE.parent.parent / "internal" / "tacacstrustpreview" / name
        (cdir / name).write_bytes(source_text(small_file(shared, 64 << 10), name))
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


def exact_fixture_file(path, owner, maximum):
    # Root consumes only stable bounded files reached without following any
    # symlink. The fixture binaries and signed public files are copied out of
    # the unprivileged directory before Manager can use them.
    require(path.is_absolute() and all(part not in ("..", ".") for part in path.parts),
            "invalid Manager fixture input path")
    dir_flags = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC
    directory = os.open("/", dir_flags)
    try:
        for part in path.parts[1:-1]:
            child = os.open(part, dir_flags, dir_fd=directory)
            os.close(directory)
            directory = child
        flags = os.O_RDONLY | os.O_NOFOLLOW | os.O_CLOEXEC | os.O_NONBLOCK
        with os.fdopen(os.open(path.name, flags, dir_fd=directory), "rb") as file:
            before = os.fstat(file.fileno())
            require(stat.S_ISREG(before.st_mode) and before.st_uid == owner and before.st_nlink == 1 and
                    not before.st_mode & 0o022 and 0 < before.st_size <= maximum,
                    "unsafe Manager fixture input")
            data = file.read(maximum + 1)
            after = os.fstat(file.fileno())
            require(len(data) == before.st_size == after.st_size and
                    before.st_mtime_ns == after.st_mtime_ns and before.st_ctime_ns == after.st_ctime_ns,
                    "Manager fixture input changed")
            return data
    finally:
        os.close(directory)


def write_fixture_file(path, data, mode=0o600, owner=None):
    descriptor = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC, mode)
    with os.fdopen(descriptor, "wb") as file:
        file.write(data)
        file.flush()
        if owner is not None:
            os.fchown(file.fileno(), *owner)
    return {"path": str(path), "sha256": digest(data)}


def write_fixture_manifest(path, content):
    return write_fixture_file(path, json.dumps(content, sort_keys=True, separators=(",", ":")).encode("ascii"))


def manager_invocation(binary, database, args, *, input_bytes=None):
    command = [binary, "--database", database, *args]
    result = subprocess.run(command, input=input_bytes,
                            stdin=subprocess.DEVNULL if input_bytes is None else None,
                            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=25, cwd=database.parent)
    require(len(result.stdout) <= 4096, "oversized Manager fixture response")
    return result


def manager_cli_report(result, scope, outcomes):
    require(len(result.stdout) <= 1024, "invalid Manager fixture response")
    try:
        report = json.loads(result.stdout)
    except (ValueError, UnicodeError):
        raise ValueError("invalid Manager fixture response") from None
    require(isinstance(report, dict) and set(report) == {"scope", "status", "reason"} and
            all(isinstance(value, str) for value in report.values()) and report["scope"] == scope and
            outcomes.get(report["reason"]) == report["status"] and
            result.returncode == (0 if report["status"] in ("admitted", "observed", "accepted") else 1),
            "unexpected Manager fixture outcome")
    return report


def manager_fixture_gate(tls, correct, incorrect):
    if tls["status"] == "observed" and correct["status"] == "accepted" and incorrect["status"] == "rejected":
        return "compatible"
    guards = {
        "TACACS_LIVE_PEER_RECEIPT_UNOBSERVED": POSITIVE_RECEIPT_UNOBSERVED,
        "TACACS_LIVE_MISSING_CERTIFICATE_REFUSAL_UNPROVEN": EMPTY_CERT_CONTROL_UNPROVEN,
        "TACACS_LIVE_UNTRUSTED_CERTIFICATE_REFUSAL_UNPROVEN": "upstream-untrusted-certificate-control-unproven",
        "TACACS_LIVE_CLIENT_CERTIFICATE_NOT_REQUESTED": "upstream-client-certificate-not-requested",
    }
    if correct["status"] == incorrect["status"] == "withheld" and correct["reason"] == incorrect["reason"]:
        if tls["status"] == "withheld" and tls["reason"] == correct["reason"] and tls["reason"] in guards:
            return guards[tls["reason"]]
        if tls["status"] == "observed" and correct["reason"] == "TACACS_LIVE_PEER_RECEIPT_UNOBSERVED":
            return "pap-connection-receipt-unobserved"
    return "manager-interop-unproven"


def verify_manager_evidence(result, digest):
    fields = {"status", "manager_sha256", "tls", "correct_password", "wrong_password",
              "upstream_control", "credential_counts"}
    require(isinstance(result, dict) and set(result) == fields and result["manager_sha256"] == digest and
            result["upstream_control"] == {"pass": "pap-pass", "fail": "pap-fail"} and
            result["credential_counts"] == {"grants": 0, "auth_grants": 0, "api_tokens": 0},
            "Manager worker evidence differs")
    require(all(type(count) is int for count in result["credential_counts"].values()), "Manager worker evidence differs")
    reports = []
    for field, outcomes in (("tls", MANAGER_TLS_OUTCOMES), ("correct_password", MANAGER_PAP_OUTCOMES),
                            ("wrong_password", MANAGER_PAP_OUTCOMES)):
        reason = result[field]
        require(isinstance(reason, str) and reason in outcomes, "Manager worker evidence differs")
        reports.append({"reason": reason, "status": outcomes[reason]})
    require(result["status"] == manager_fixture_gate(*reports), "Manager worker evidence differs")


def manager_grant_counts(database):
    # The database was created under the root-only fixture and is closed by
    # every command. No row or credential is projected to the artifact.
    with closing(sqlite3.connect(database.as_uri() + "?mode=ro", uri=True, timeout=2)) as db:
        db.execute("PRAGMA query_only=ON")
        counts = {
            "grants": db.execute("SELECT count(*) FROM grants").fetchone()[0],
            "auth_grants": db.execute("SELECT count(*) FROM auth_grants").fetchone()[0],
            "api_tokens": db.execute("SELECT count(*) FROM api_tokens").fetchone()[0],
        }
    require(all(count == 0 for count in counts.values()), "Manager fixture created a credential")
    return counts


def run_manager_interop(daemon, client, work, manager, manager_sha, owner, outer, mode):
    require(hosted() and os.getuid() == 0 and os.getpid() == 1 and all(0 < id < 2**32 - 1 for id in owner) and
            re.fullmatch(r"net:\[[0-9]+\]", outer) and HOST_NETNS.readlink().as_posix() != outer,
            "Manager interop requires the isolated hosted namespace")
    require([name for _, name in socket.if_nameindex()] == ["lo"] and not listener_set() and
            work.is_absolute() and work.resolve() == work and work.stat().st_uid == owner[0] and
            stat.S_IMODE(work.stat().st_mode) == 0o700 and daemon.is_relative_to(work) and client == work / "client",
            "unexpected Manager fixture namespace or paths")
    raw_binary = exact_fixture_file(manager, owner[0], 64 << 20)
    require(re.fullmatch(r"[a-f0-9]{64}", manager_sha) and digest(raw_binary) == manager_sha,
            "Manager executable digest differs")
    quiet(["/usr/sbin/ip", "link", "set", "dev", "lo", "up"], timeout=3,
          stage="Manager fixture loopback setup failed")
    drop = ["/usr/bin/setpriv", "--reuid", str(owner[0]), "--regid", str(owner[1]), "--clear-groups", "--no-new-privs",
            "/usr/bin/env", "-i", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "GITHUB_ACTIONS=true",
            "RUNNER_ENVIRONMENT=github-hosted", "OVS_TACACS_OUTER_NETNS=" + outer]
    with tempfile.TemporaryDirectory(prefix="ovs-tacacs-manager-", dir="/var/lib") as folder:
        root = Path(folder)
        root.chmod(0o711)
        private = root / "manager"
        fixture = root / "upstream"
        private.mkdir(mode=0o700)
        fixture.mkdir(mode=0o700)
        os.chown(fixture, *owner)
        markers = fixture / "revocation-markers"
        markers.mkdir(mode=0o700)
        os.chown(markers, *owner)
        binary = private / "ovs-mgrd"
        write_fixture_file(binary, raw_binary, mode=0o700)
        database = private / "manager.db"
        os.umask(0o077)
        for operation in ("--init-database", "--init-secret-store"):
            result = manager_invocation(binary, database, [operation])
            require(result.returncode == 0 and not result.stdout, "Manager fixture database setup failed")
        csr = manager_invocation(binary, database, ["--prepare-tacacs-client-csr", "127.0.0.1"])
        require(csr.returncode == 0 and csr.stdout.startswith(b"-----BEGIN CERTIFICATE REQUEST-----\n"),
                "Manager fixture CSR preparation failed")
        write_fixture_file(fixture / "manager-client.csr", csr.stdout, owner=owner)
        quiet([*drop, client, fixture, "provision-manager"], timeout=10, stage="Manager fixture CA issuance failed")

        def public(name, limit):
            return write_fixture_file(private / name, exact_fixture_file(fixture / name, owner[0], limit))

        client_admission = write_fixture_manifest(private / "client-admission.json", {
            "format": "ovs-webui.tacacs-client-certificate.v1", "client_name": "127.0.0.1",
            "anchor": public("client-ca.der", 16 << 10),
            "client_chain": [public("manager-client.der", 16 << 10)],
            "issuer_crls": [public("client-clear.crl", 256 << 10)],
        })
        server_trust = write_fixture_manifest(private / "server-trust.json", {
            "format": "ovs-webui.tacacs-server-trust.v1", "peer_name": "aaa.fixture.invalid",
            "anchor": public("server-ca.der", 16 << 10),
            "peer_chain": [public("manager-server.der", 16 << 10)],
            "issuer_crls": [public("current.crl", 256 << 10)],
        })
        admitted = manager_invocation(binary, database, [
            "--admit-tacacs-client-certificate", client_admission["path"], "--tacacs-client-certificate-sha256",
            client_admission["sha256"],
        ])
        manager_cli_report(admitted, "staged-tacacs-client-certificate", {"TACACS_CLIENT_CERTIFICATE_ADMITTED": "admitted"})
        password = exact_fixture_file(fixture / "fixture-password", owner[0], 64)
        require(re.fullmatch(rb"[a-f0-9]{40}", password), "invalid synthetic fixture provisioning")
        config = fixture / "tac_plus-ng.cfg"
        write_fixture_file(config, render_config(fixture, password.decode("ascii")).encode("ascii"), owner=owner)
        daemon_command = [*drop]
        if mode in ("strict", "receipt"):
            daemon_command.append("OVS_TACACS_FIXTURE_REQUIRE_CLIENT_CERT=1")
        if mode == "receipt":
            daemon_command.append("OVS_TACACS_FIXTURE_SINGLE_RECEIPT=1")
        daemon_command.append(daemon)
        quiet([*daemon_command, "-D", "-P", config], timeout=10, stage="Manager fixture upstream profile rejected")
        with subprocess.Popen([*daemon_command, config], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL) as server:
            try:
                deadline = time.monotonic() + 10
                while listener_set() != MANAGER_LISTENER:
                    require(server.poll() is None and time.monotonic() < deadline,
                            "Manager fixture exact upstream listener unavailable")
                    time.sleep(0.05)
                if mode == "receipt":
                    marker = quiet([*drop, client, fixture, "client-crl-revoked"], timeout=7, capture=True,
                                   stage="fixture receipt marker control failed").strip()
                    require(marker == b"published", "fixture receipt marker control failed")
                    receipt = quiet([*drop, client, fixture, "prove-fixture-receipt"], timeout=10, capture=True,
                                    stage="fixture TLS receipt control failed").strip()
                    require(receipt == FIXTURE_RECEIPT_PROVEN.encode("ascii"), "fixture TLS receipt control withheld")
                reference = {}
                for case, outcome in (("pass", "pap-pass"), ("fail", "pap-fail")):
                    actual = quiet([*drop, client, fixture, case], timeout=7, stage="Manager fixture upstream control failed",
                                   capture=True).strip()
                    require(actual == outcome.encode("ascii"), "Manager fixture upstream control differs")
                    reference[case] = outcome
                common = {"destination": MANAGER_DESTINATION, "server_trust": server_trust, "client_admission": client_admission}
                live = write_fixture_manifest(private / "live.json", {
                    **common, "format": "ovs-webui.tacacs-live-tls.v1",
                })
                trial = write_fixture_manifest(private / "trial.json", {
                    **common, "format": "ovs-webui.tacacs-pap-trial.v1", "trial_principal": "interopfixture",
                })
                tls = manager_cli_report(manager_invocation(binary, database, [
                    "--inspect-tacacs-live-tls", live["path"], "--tacacs-live-tls-sha256", live["sha256"],
                ]), "tacacs-live-tls-transport", MANAGER_TLS_OUTCOMES)
                args = ["--qualify-tacacs-login", trial["path"], "--tacacs-live-tls-sha256", trial["sha256"]]
                correct = manager_cli_report(manager_invocation(binary, database, args, input_bytes=password + b"\n"),
                                             "tacacs-provider-login-trial", MANAGER_PAP_OUTCOMES)
                incorrect = manager_cli_report(manager_invocation(binary, database, args, input_bytes=b"x" + password[1:] + b"\n"),
                                               "tacacs-provider-login-trial", MANAGER_PAP_OUTCOMES)
                require(listener_set() == MANAGER_LISTENER, "Manager fixture has unexpected listener")
            finally:
                if server.poll() is None:
                    server.terminate()
                    try:
                        server.wait(timeout=3)
                    except subprocess.TimeoutExpired:
                        server.kill()
                        server.wait(timeout=3)
        return {"status": manager_fixture_gate(tls, correct, incorrect), "manager_sha256": manager_sha,
                "tls": tls["reason"], "correct_password": correct["reason"], "wrong_password": incorrect["reason"],
                "upstream_control": reference, "credential_counts": manager_grant_counts(database)}


def manager_qualification(daemon, client, work, manager, manager_sha, outer, *, mode="default"):
    # Give sudo a stable script snapshot without reopening a file from the unprivileged checkout.
    script = HERE / "native_qualification.py"
    worker = "import sys\n__file__ = sys.argv.pop(1)\n" + exact_fixture_file(script, os.getuid(), 64 << 10).decode("utf-8")
    args = ["sudo", "-n", "--", "unshare", "--net", "--pid", "--fork", "--kill-child", "--mount-proc",
            "/usr/bin/env", "-i", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "GITHUB_ACTIONS=true",
            "RUNNER_ENVIRONMENT=github-hosted", "OVS_TACACS_OUTER_NETNS=" + outer,
            "/usr/bin/python3", "-I", "-B", "-c", worker, str(script),
            "--private-manager-worker", str(daemon), str(client), str(work), str(manager), manager_sha,
            str(os.getuid()), str(os.getgid()), mode]
    result = subprocess.run(args, timeout=120, stdin=subprocess.DEVNULL, capture_output=True)
    require(result.returncode == 0, approved_worker_failure(result.stderr))
    report = json.loads(result.stdout)
    verify_manager_evidence(report, manager_sha)
    return report


def fixture_handshake_result(stock, patched_default, patched_explicit):
    if stock["status"] == patched_default["status"] == EMPTY_CERT_CONTROL_UNPROVEN and \
            patched_explicit["status"] == POSITIVE_RECEIPT_UNOBSERVED:
        return "missing-client-certificate-control-proven"
    return "unproven"


def qualification(archive, manager=None, manager_sha=None, *, prove_fixture_handshake=False, prove_fixture_receipt=False):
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
        if manager is not None:
            compatibility = manager_qualification(daemon, client, work, manager, manager_sha, outer)
            evidence["manager_compatibility"] = compatibility
            if prove_fixture_handshake or prove_fixture_receipt:
                patched = work / "patched-handshake"
                patched.mkdir(mode=0o700)
                hardened, control = build(patched, archive, patch_handshake=True)
                default = manager_qualification(hardened, control, patched, manager, manager_sha, outer)
                explicit = manager_qualification(hardened, control, patched, manager, manager_sha, outer,
                                                 mode="strict")
                evidence["fixture_handshake_proof"] = {
                    "status": fixture_handshake_result(compatibility, default, explicit),
                    "patch_sha256": FIXTURE_HANDSHAKE_PATCH_SHA256,
                    "patched_daemon_sha256": digest(small_file(hardened, 32 << 20)),
                    "patched_mavis_sha256": digest(small_file(patched / "runtime-lib" / "libmavis.so", 16 << 20)),
                    "patched_default": default,
                    "patched_explicit": explicit,
                }
            if prove_fixture_receipt and evidence["fixture_handshake_proof"]["status"] == "missing-client-certificate-control-proven":
                patched_receipt = work / "patched-receipt"
                patched_receipt.mkdir(mode=0o700)
                with_receipt, control = build(patched_receipt, archive, patch_receipt=True)
                proof = manager_qualification(with_receipt, control, patched_receipt, manager, manager_sha, outer,
                                              mode="receipt")
                evidence["fixture_receipt_proof"] = {
                    "transport": FIXTURE_RECEIPT_PROVEN,
                    "patch_sha256": FIXTURE_RECEIPT_PATCH_SHA256,
                    "daemon_sha256": digest(small_file(with_receipt, 32 << 20)),
                    "mavis_sha256": digest(small_file(patched_receipt / "runtime-lib" / "libmavis.so", 16 << 20)),
                    "manager": proof,
                }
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
    safe.update({"fixture receipt marker control failed", "fixture TLS receipt control failed",
                 "fixture TLS receipt control withheld"})
    safe.update({
        "Manager interop requires the isolated hosted namespace", "unexpected Manager fixture namespace or paths",
        "unsafe Manager fixture input", "Manager fixture input changed", "Manager executable digest differs",
        "Manager fixture loopback setup failed", "Manager fixture database setup failed", "Manager fixture CSR preparation failed",
        "Manager fixture CA issuance failed", "invalid synthetic fixture provisioning", "Manager fixture upstream profile rejected",
        "Manager fixture exact upstream listener unavailable", "Manager fixture upstream control failed",
        "Manager fixture upstream control differs", "Manager fixture has unexpected listener", "Manager fixture created a credential",
        "invalid Manager fixture response", "unexpected Manager fixture outcome", "oversized Manager fixture response",
    })
    safe.update({
        "Manager interop requires the isolated hosted namespace", "unexpected Manager fixture namespace or paths",
        "invalid Manager fixture input path", "unsafe Manager fixture input", "Manager fixture input changed",
        "Manager executable digest differs", "Manager fixture loopback setup failed", "Manager fixture database setup failed",
        "Manager fixture CSR preparation failed", "Manager fixture CA issuance failed", "Manager fixture upstream profile rejected",
        "Manager fixture exact upstream listener unavailable", "Manager fixture upstream control failed",
        "Manager fixture upstream control differs", "Manager fixture has unexpected listener", "oversized Manager fixture response",
        "invalid Manager fixture response", "unexpected Manager fixture outcome", "Manager fixture created a credential",
    })
    if message in safe or re.fullmatch(re.escape(CONFIG_REJECTED) +
                                       r"(?: at line [1-9][0-9]{0,2})? \(exit -?[1-9][0-9]{0,2}\)", message):
        return message
    return "private TACACS+ worker failed"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--archive", type=Path)
    parser.add_argument("--manager-binary", type=Path, help="exact Manager executable built from the reviewed checkout")
    parser.add_argument("--manager-sha256", help="independent SHA-256 of the reviewed Manager executable")
    parser.add_argument("--prove-fixture-client-certificate", action="store_true",
                        help="compare the stock daemon with an opt-in fixture-only handshake patch")
    parser.add_argument("--prove-fixture-manager-pap", action="store_true",
                        help="test the Manager with a verified non-resumable fixture-only TLS receipt")
    parser.add_argument("--private-worker", nargs=3, type=Path, help=argparse.SUPPRESS)
    parser.add_argument("--private-manager-worker", nargs=8, help=argparse.SUPPRESS)
    args = parser.parse_args()
    try:
        require((args.manager_binary is None) == (args.manager_sha256 is None), "Manager binary and reviewed digest are both required")
        require(not (args.prove_fixture_client_certificate or args.prove_fixture_manager_pap) or args.manager_binary is not None,
                "fixture handshake proof requires the reviewed Manager executable")
        if args.manager_binary:
            require(args.archive and not args.private_worker and not args.private_manager_worker and
                    args.manager_binary.is_absolute() and re.fullmatch(r"[a-f0-9]{64}", args.manager_sha256),
                    "invalid Manager fixture input path")
        if args.private_manager_worker and args.archive is None and not args.private_worker:
            daemon, client, work, manager, mgr_sha, uid, gid, mode = args.private_manager_worker
            require(mode in ("default", "strict", "receipt"), "unexpected Manager fixture handshake mode")
            result = run_manager_interop(Path(daemon), Path(client), Path(work), Path(manager), mgr_sha,
                                         (int(uid), int(gid)), os.getenv("OVS_TACACS_OUTER_NETNS", ""), mode)
        elif args.private_worker and args.archive is None:
            daemon, client, work = args.private_worker
            result = dispatch_fixture(daemon, client, work, os.getenv("OVS_TACACS_OUTER_NETNS", ""))
        elif args.archive and not args.private_worker and not args.private_manager_worker:
            result = qualification(args.archive, args.manager_binary, args.manager_sha256,
                                   prove_fixture_handshake=args.prove_fixture_client_certificate,
                                   prove_fixture_receipt=args.prove_fixture_manager_pap)
        else:
            raise ValueError("one reviewed archive is required")
        print(json.dumps(result, sort_keys=True))
        if args.prove_fixture_manager_pap:
            receipt = result.get("fixture_receipt_proof")
            return 0 if receipt and receipt["manager"]["status"] == "compatible" else 3
        if args.prove_fixture_client_certificate:
            return 0 if result["fixture_handshake_proof"]["status"] == "missing-client-certificate-control-proven" else 3
        return 3 if args.manager_binary and result["manager_compatibility"]["status"] != "compatible" else 0
    except ValueError as error:
        print(f"TACACS_LAB_FAILED: {error}", file=sys.stderr)
    except (OSError, subprocess.TimeoutExpired):
        print("TACACS_LAB_FAILED: fixture I/O or deadline exceeded", file=sys.stderr)
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
