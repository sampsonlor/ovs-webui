#!/usr/bin/env python3
"""Disposable kernel OVS fixture; never operates on the host's OVS service."""
import argparse
import json
import hashlib
import os
from pathlib import Path
import socket
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import uuid


VERSION = os.environ["OVS_WITNESS_VERSION"]
assert VERSION in ["3.3.9", "3.7.1", "4.0.0"]
EXTENSION = Path("extensions/ovs-witness") / VERSION
PROFILE = Path("internal/fdbbuild") / ("build-profile-fdb-" + VERSION + ".json")

def control(path, method, args):
    with socket.socket(socket.AF_UNIX) as sock:
        sock.settimeout(2)
        sock.connect(str(path))
        sock.sendall(json.dumps({"method": method, "params": args, "id": 1}).encode() + b"\n")
        data = b""
        while len(data) <= 65536:
            chunk = sock.recv(min(4096, 65537 - len(data)))
            assert chunk, "truncated control reply"
            data += chunk
            try:
                value = json.loads(data)
                assert value["id"] == 1
                return value
            except json.JSONDecodeError:
                continue
        raise AssertionError("wire budget")


def members(value):
    return value[1] if isinstance(value, list) and value[0] == "set" else [value]


def preflight(f, mode, report):
    """Actual private Go provider composition; never installed as a service."""
    profile = PROFILE.read_bytes()
    Path("test-results/ovs-witness/server-schema-" + mode + ".json").write_text(
        f.run("ovsdb-client", "get-schema", "unix:" + str(f.root / "db.sock"), "Open_vSwitch"), encoding="utf-8")
    manifest = {"format": "ovs-webui.stp-build.v1",
                "profile_sha256": hashlib.sha256(profile).hexdigest(),
                "architecture": {"x86_64": "amd64", "aarch64": "arm64"}[os.uname().machine],
                "variant": mode, "executable_sha256": f.manifest["ovs-vswitchd"]}
    path = f.root / "preflight-build.json"
    path.write_text(json.dumps(manifest) + "\n", encoding="utf-8")
    path.chmod(0o600)
    out = Path("outputs/ovs-witness-ci").resolve()
    result = subprocess.run([str(out / "test2json"), "-t", "-p", "witness/preflight",
                             "ip", "netns", "exec", f.ns, str(out / "preflight.test"),
                             "-test.v=test2json", "-test.run=^TestNativeWitnessPreflight$"],
                            env=dict(f.env, OVS_WITNESS_ROOT=str(f.root), OVS_WITNESS_PID=str(f.vswitchd.pid)),
                            capture_output=True, timeout=60)
    Path("test-results/ovs-witness/preflight-" + mode + ".json").write_bytes(result.stdout)
    Path("test-results/ovs-witness/preflight-" + mode + ".stderr").write_bytes(result.stderr)
    assert result.returncode == 0, result.stdout.decode()[-12000:] + result.stderr.decode()[-2000:]
    events = [json.loads(line) for line in result.stdout.splitlines()]
    passed = sorted(e["Test"].split("/", 1)[1] for e in events
                    if e.get("Action") == "pass" and e.get("Test", "").startswith("TestNativeWitnessPreflight/"))
    assert len(passed) == 21 and not any(e.get("Action") == "fail" for e in events), passed
    report["preflight"] = {"status": "pass", "cases": passed,
                           "profile_sha256": manifest["profile_sha256"], "manifest": manifest}
    execution = subprocess.run([str(out / "test2json"), "-t", "-p", "witness/execution",
                                "ip", "netns", "exec", f.ns, str(out / "preflight.test"),
                                "-test.v=test2json", "-test.run=^TestNativeWitnessExecution$"],
                               env=dict(f.env, OVS_WITNESS_ROOT=str(f.root), OVS_WITNESS_PID=str(f.vswitchd.pid)),
                               capture_output=True, timeout=120)
    Path("test-results/ovs-witness/execution-" + mode + ".json").write_bytes(execution.stdout)
    Path("test-results/ovs-witness/execution-" + mode + ".stderr").write_bytes(execution.stderr)
    assert execution.returncode == 0, execution.stdout.decode()[-16000:] + execution.stderr.decode()[-2000:]
    events = [json.loads(line) for line in execution.stdout.splitlines()]
    passed = sorted(e["Test"].split("/", 1)[1] for e in events
                    if e.get("Action") == "pass" and e.get("Test", "").startswith("TestNativeWitnessExecution/"))
    assert len(passed) == 16 and not any(e.get("Action") == "fail" for e in events), passed
    report["execution"] = {"status": "pass", "cases": passed,
                           "database_executable_sha256": f.manifest["ovsdb-server"]}


def multicast_groups(f, mode, report):
    out = Path('outputs/ovs-witness-ci').resolve()
    result = subprocess.run([str(out/'test2json'),'-t','-p','witness/multicast-groups',
                             'ip','netns','exec',f.ns,str(out/'preflight.test'),
                             '-test.v=test2json','-test.run=^TestNativeMulticastGroups$'],
                            env=dict(f.env,OVS_WITNESS_ROOT=str(f.root)),capture_output=True,timeout=60)
    Path('test-results/ovs-witness/multicast-groups-'+mode+'.json').write_bytes(result.stdout)
    Path('test-results/ovs-witness/multicast-groups-'+mode+'.stderr').write_bytes(result.stderr)
    assert result.returncode==0,result.stdout.decode()[-16000:]+result.stderr.decode()[-2000:]
    events=[json.loads(line) for line in result.stdout.splitlines()]
    passed=sorted(e['Test'].split('/',1)[1] for e in events if e.get('Action')=='pass' and e.get('Test','').startswith('TestNativeMulticastGroups/'))
    assert len(passed)==7 and not any(e.get('Action') in ['fail','skip'] for e in events),passed
    report['multicast_groups']={'status':'pass','cases':passed}


def multicast_write(f, mode, report):
    out=Path('outputs/ovs-witness-ci').resolve()
    # Select the same attested actual binaries, not distro OVS plus a different
    # schema. The test creates its own disposable DB/daemon/namespace peers.
    env=dict(f.env,PATH=str(f.bin)+os.pathsep+os.environ['PATH'],OVS_EXECUTION_NATIVE_TEST='1',
             OVS_EXECUTION_SCHEMA=str(f.source/'vswitchd/vswitch.ovsschema'))
    # Two independent ovs-vswitchd instances must not own the same namespace's
    # kernel ovs-system datapath. Keep the writer separate from the live witness
    # fixture while still selecting exactly the same attested binaries.
    writer_ns='ow-mc-'+uuid.uuid4().hex[:8]
    subprocess.run(['ip','netns','add',writer_ns],check=True,timeout=5)
    try:
        result=subprocess.run([str(out/'test2json'),'-t','-p','witness/multicast-execution',
                               'ip','netns','exec',writer_ns,str(out/'multicast-execution.test'),
                               '-test.v=test2json','-test.run=^TestNativeMulticast$','-test.timeout=150s'],
                              env=env,capture_output=True,timeout=180)
    except subprocess.TimeoutExpired as failure:
        Path('test-results/ovs-witness/multicast-execution-'+mode+'.json').write_bytes(failure.stdout or b'')
        Path('test-results/ovs-witness/multicast-execution-'+mode+'.stderr').write_bytes(failure.stderr or b'')
        raise
    finally:
        # Only this newly created disposable namespace is eligible for cleanup.
        for pid in subprocess.check_output(['ip','netns','pids',writer_ns],timeout=5).split():
            try:os.kill(int(pid),signal.SIGKILL)
            except ProcessLookupError:pass
        subprocess.run(['ip','netns','del',writer_ns],check=True,timeout=5)
    Path('test-results/ovs-witness/multicast-execution-'+mode+'.json').write_bytes(result.stdout)
    Path('test-results/ovs-witness/multicast-execution-'+mode+'.stderr').write_bytes(result.stderr)
    assert result.returncode==0,result.stdout.decode()[-16000:]+result.stderr.decode()[-2000:]
    events=[json.loads(line) for line in result.stdout.splitlines()]
    assert sum(e.get('Action')=='pass' and e.get('Test')=='TestNativeMulticast' for e in events)==1
    assert not any(e.get('Action') in ['fail','skip'] for e in events)
    report['multicast_execution']={'status':'pass','runtime':VERSION,'schema':str(f.source/'vswitchd/vswitch.ovsschema'),
                                   'executables':f.manifest,'datapath_isolation':'separate-network-namespace'}


def static_tunnel_write(f, mode, report):
    out = Path('outputs/ovs-witness-ci').resolve()
    env = dict(f.env, PATH=str(f.bin)+os.pathsep+os.environ['PATH'], OVS_STATIC_TUNNEL_NATIVE_TEST='1',
               OVS_EXECUTION_SCHEMA=str(f.source/'vswitchd/vswitch.ovsschema'))
    prefix = Path('test-results/ovs-witness/static-tunnel-execution-'+mode)
    ipv4 = ('vxlan_ipv4', 'geneve_ipv4', 'gre_ipv4')
    ipv6 = ('vxlan_ipv6', 'geneve_ipv6')
    expected = sorted(ipv4 + ipv6)
    groups = (ipv4 + ipv6,) if mode == "sanitized" else (ipv4, ipv6)
    suite_timeout = 360 if mode == "sanitized" else 150
    # Ordinary fixtures can finish their operation checks and still exhaust a
    # shared process budget during the fifth fixture's bounded cleanup.
    with prefix.with_suffix('.json').open('wb') as evidence, prefix.with_suffix('.stderr').open('wb') as diagnostic:
        for cases in groups:
            writer_ns = 'ow-tn-'+uuid.uuid4().hex[:8]
            subprocess.run(['ip', 'netns', 'add', writer_ns], check=True, timeout=5)
            selector = '^TestNativeStaticTunnels$'
            if mode != "sanitized":
                selector += '/^(' + '|'.join(cases) + ')$'
            try:
                result = subprocess.run([str(out/'test2json'), '-t', '-p', 'witness/static-tunnel-execution',
                                         'ip', 'netns', 'exec', writer_ns, str(out/'multicast-execution.test'),
                                         '-test.v=test2json', '-test.run='+selector, f'-test.timeout={suite_timeout}s'],
                                        env=env, stdout=evidence, stderr=diagnostic, timeout=suite_timeout + 30)
            finally:
                for pid in subprocess.check_output(['ip', 'netns', 'pids', writer_ns], timeout=5).split():
                    try:
                        os.kill(int(pid), signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                subprocess.run(['ip', 'netns', 'del', writer_ns], check=True, timeout=5)
            assert result.returncode == 0, (prefix.with_suffix('.json').read_text()[-20000:]
                                            + prefix.with_suffix('.stderr').read_text()[-2000:])
    events = [json.loads(line) for line in prefix.with_suffix('.json').read_bytes().splitlines()]
    passed = sorted(e['Test'].split('/', 1)[1] for e in events
                    if e.get('Action') == 'pass' and e.get('Test', '').startswith('TestNativeStaticTunnels/'))
    assert passed == expected and not any(e.get('Action') in ['fail', 'skip'] for e in events), passed
    report['static_tunnel_execution'] = {'status': 'pass', 'runtime': VERSION, 'cases': passed,
                                        'schema': str(f.source/'vswitchd/vswitch.ovsschema'),
                                        'executables': f.manifest, 'datapath_isolation': 'separate-network-namespace'}


def mirror_write(f, mode, report):
    out = Path('outputs/ovs-witness-ci').resolve()
    env = dict(f.env, PATH=str(f.bin)+os.pathsep+os.environ['PATH'], OVS_MIRROR_NATIVE_TEST='1',
               OVS_EXECUTION_SCHEMA=str(f.source/'vswitchd/vswitch.ovsschema'))
    if mode == 'default':
        env['OVS_MIRROR_REPRODUCE_UNFIXED']='1'
    else:
        env['OVS_MIRROR_BUILD_PROFILE']=hashlib.sha256(PROFILE.read_bytes()).hexdigest()
        env['OVS_MIRROR_BUILD_VARIANT']='witness-'+mode
    writer_ns = 'ow-mi-'+uuid.uuid4().hex[:8]
    subprocess.run(['ip', 'netns', 'add', writer_ns], check=True, timeout=5)
    prefix = Path('test-results/ovs-witness/mirror-execution-'+mode)
    try:
        # Reuse the full field-execution package binary, selecting only the new
        # explicit kernel test. Both daemons come from these attested binaries.
        result = subprocess.run([str(out/'test2json'), '-t', '-p', 'witness/mirror-execution',
                                 'ip', 'netns', 'exec', writer_ns, str(out/'multicast-execution.test'),
                                 '-test.v=test2json', '-test.run=^TestNativeMirrorSessions$', '-test.timeout=360s'],
                                env=env, capture_output=True, timeout=390)
    except subprocess.TimeoutExpired as failure:
        prefix.with_suffix('.json').write_bytes(failure.stdout or b'')
        prefix.with_suffix('.stderr').write_bytes(failure.stderr or b'')
        raise
    finally:
        for pid in subprocess.check_output(['ip', 'netns', 'pids', writer_ns], timeout=5).split():
            try:
                os.kill(int(pid), signal.SIGKILL)
            except ProcessLookupError:
                pass
        subprocess.run(['ip', 'netns', 'del', writer_ns], check=True, timeout=5)
    prefix.with_suffix('.json').write_bytes(result.stdout)
    prefix.with_suffix('.stderr').write_bytes(result.stderr)
    assert result.returncode == 0, result.stdout.decode()[-20000:]+result.stderr.decode()[-2000:]
    events = [json.loads(line) for line in result.stdout.splitlines()]
    expected = ['all_ports_vlan_filter', 'destination_direction', 'rspan_vlan', 'snaplen', 'source_direction']
    passed = sorted(e['Test'].split('/', 1)[1] for e in events
                    if e.get('Action') == 'pass' and e.get('Test', '').startswith('TestNativeMirrorSessions/'))
    assert passed == expected and not any(e.get('Action') in ['fail', 'skip'] for e in events), passed
    report['mirror_reproduction' if mode=='default' else 'mirror_execution'] = {'status': 'pass', 'runtime': VERSION, 'cases': passed, 'kind':'unfixed-cached-residual-and-write-denial' if mode=='default' else 'qualified-fixed-full-recovery',
                                        'schema': str(f.source/'vswitchd/vswitch.ovsschema'),
                                        'executables': f.manifest, 'datapath_isolation': 'separate-network-namespace', 'go_test_budget_seconds':360, 'process_budget_seconds':390}


class Fixture:
    def __init__(self, build, source, decoder=None):
        self.build, self.source = Path(build).resolve(), Path(source).resolve()
        self.temp = tempfile.TemporaryDirectory(prefix="ow-")
        self.root = Path(self.temp.name)
        self.ns = "ow-" + uuid.uuid4().hex[:10]
        self.procs, self.logs = [], []
        self.decoder = decoder
        self.manifest = {}
        self.bin = self.root / "bin"
        self.bin.mkdir(mode=0o700)
        for name in ["ovs-vswitchd", "ovsdb-server", "ovsdb-tool", "ovs-vsctl", "ovsdb-client", "ovs-appctl"]:
            folder = "ovsdb" if name.startswith("ovsdb-") else "vswitchd" if name == "ovs-vswitchd" else "utilities"
            dest = self.bin / name
            shutil.copyfile(self.build / folder / name, dest)
            dest.chmod(0o755)
            self.manifest[name] = hashlib.sha256(dest.read_bytes()).hexdigest()
        manifest = self.root / "build-manifest.json"
        manifest.write_text(json.dumps(self.manifest), encoding="utf-8")
        manifest.chmod(0o600)
        self.manifest_path = manifest
        self.env = dict(os.environ, OVS_RUNDIR=str(self.root), OVS_LOGDIR=str(self.root),
                        OVS_DBDIR=str(self.root), OVS_SYSCONFDIR=str(self.root))

    def tool(self, name):
        return str(self.bin / name)

    def network(self, *args):
        return subprocess.check_output(["ip", "netns", "exec", self.ns, "ip", *args], timeout=5)

    def transaction(self, ops):
        value = json.loads(self.run("ovsdb-client", "transact", "unix:" + str(self.root / "db.sock"),
                                    json.dumps(["Open_vSwitch", *ops])))
        assert all("error" not in result for result in value), value
        return value

    def independent_inputs(self):
        columns = json.loads((EXTENSION / "input-columns.json").read_text())
        operations = [{"op": "select", "table": table, "where": [],
                       "columns": ["_uuid", *names, *(["ofport"] if table == "Interface" else [])]}
                      for table, names in columns.items()]
        result = self.transaction(operations)
        rows = {table: reply["rows"] for table, reply in zip(columns, result)}
        rows["Bridge"] = [r for r in rows["Bridge"] if r["_uuid"][1] == self.bridge_uuid]
        assert len(rows["Bridge"]) == 1
        ports = {r[1] for r in members(rows["Bridge"][0]["ports"])}
        rows["Port"] = [r for r in rows["Port"] if r["_uuid"][1] in ports]
        interfaces = {r[1] for p in rows["Port"] for r in members(p["interfaces"])}
        rows["Interface"] = [r for r in rows["Interface"] if r["_uuid"][1] in interfaces]
        assert len(rows["Port"]) == len(ports) and len(rows["Interface"]) == len(interfaces)
        return rows

    def attest(self):
        # No cached path hash: hash the opened actual peer executable FD and
        # check identity/content on every isolated test sample. Production
        # startup caching and its budget remain a later integration decision.
        manifest_stat = self.manifest_path.stat()
        assert manifest_stat.st_uid == 0 and manifest_stat.st_mode & 0o022 == 0
        manifest = json.loads(self.manifest_path.read_text())
        with socket.socket(socket.AF_UNIX) as sock:
            sock.connect(str(self.root / "vsd.ctl"))
            import struct
            pid, uid, _ = struct.unpack("3i", sock.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
            assert uid == 0 and pid == self.vswitchd.pid
        with open("/proc/" + str(pid) + "/exe", "rb") as exe:
            before = os.fstat(exe.fileno())
            expected = os.stat(self.tool("ovs-vswitchd"))
            assert before.st_uid == 0 and before.st_mode & 0o022 == 0
            assert (before.st_dev, before.st_ino) == (expected.st_dev, expected.st_ino)
            digest = hashlib.file_digest(exe, "sha256").hexdigest()
            after = os.fstat(exe.fileno())
            fields = ("st_dev", "st_ino", "st_size", "st_mtime_ns", "st_ctime_ns", "st_mode", "st_uid", "st_gid")
            assert all(getattr(before, k) == getattr(after, k) for k in fields)
            assert digest == manifest["ovs-vswitchd"]
        return digest

    def run(self, name, *args):
        return subprocess.check_output(["ip", "netns", "exec", self.ns, self.tool(name), *args],
                                       env=self.env, stderr=subprocess.PIPE, timeout=10).decode().strip()

    def vsctl(self, *args):
        return self.run("ovs-vsctl", "--timeout=5", "--db=unix:" + str(self.root / "db.sock"), *args)

    def sync(self):
        # Explicit disposable-fixture counter barrier. OVS 3.3.9 has no
        # ovs-vsctl "sync" command. This is never used by a provider read.
        roots = self.transaction([{"op": "select", "table": "Open_vSwitch", "where": [],
                                   "columns": ["_uuid", "next_cfg"]}])[0]["rows"]
        assert len(roots) == 1
        root = roots[0]
        self.transaction([
            {"op": "wait", "table": "Open_vSwitch", "where": [["_uuid", "==", root["_uuid"]]],
             "columns": ["next_cfg"], "until": "==", "rows": [{"next_cfg": root["next_cfg"]}], "timeout": 0},
            {"op": "update", "table": "Open_vSwitch", "where": [["_uuid", "==", root["_uuid"]]],
             "row": {"next_cfg": root["next_cfg"] + 1}}])
        self.vsctl("wait-until", "Open_vSwitch", ".", "cur_cfg=" + str(root["next_cfg"] + 1))

    def database_ready(self):
        import struct
        try:
            with socket.socket(socket.AF_UNIX) as sock:
                sock.settimeout(1)
                sock.connect(str(self.root / "db.sock"))
                pid, uid, _ = struct.unpack("3i", sock.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
                return uid == 0 and pid == self.server.pid
        except OSError:
            return False

    def start(self, name, *args):
        log = open(self.root / (name + ".log"), "ab")
        self.logs.append(log)
        proc = subprocess.Popen(["ip", "netns", "exec", self.ns, self.tool(name), *args],
                                env=self.env, stdout=log, stderr=log)
        self.procs.append(proc)
        return proc

    def __enter__(self):
        try:
            return self.setup()
        except BaseException:
            self.__exit__()
            raise

    def setup(self):
        subprocess.run(["ip", "netns", "add", self.ns], check=True)
        subprocess.run(["ip", "netns", "exec", self.ns, "ip", "link", "set", "lo", "up"], check=True)
        self.run("ovsdb-tool", "create", str(self.root / "conf.db"), str(self.source / "vswitchd/vswitch.ovsschema"))
        self.server = self.start("ovsdb-server", "--no-chdir", "--unixctl=" + str(self.root / "db.ctl"),
                                 "--remote=punix:" + str(self.root / "db.sock"), str(self.root / "conf.db"))
        deadline = time.monotonic() + 5
        while not (self.root / "db.sock").exists():
            assert self.server.poll() is None and time.monotonic() < deadline
            time.sleep(.02)
        self.vsctl("--no-wait", "init")
        self.vswitchd = self.start("ovs-vswitchd", "--no-chdir", "--unixctl=" + str(self.root / "vsd.ctl"),
                                  "unix:" + str(self.root / "db.sock"))
        self.vsctl("add-br", "br-witness", "--", "set", "Bridge", "br-witness", "stp_enable=true")
        self.bridge_uuid = self.vsctl("get", "Bridge", "br-witness", "_uuid")
        return self

    def witness(self, bridge=None):
        self.attest()
        nonce = os.urandom(32).hex()
        outer = control(self.root / "vsd.ctl", "ovs-webui/stp-witness-v1", [bridge or self.bridge_uuid, nonce])
        self.attest()
        assert outer.get("error") is None, outer
        value = json.loads(outer["result"])
        assert value["nonce"] == nonce and value["schema_version"] == "ovs-webui.stp-witness.v1"
        if value["state"] == "withheld":
            assert set(value) == {"nonce", "schema_version", "state", "reason"}
        if self.decoder:
            checked = subprocess.run([self.decoder, "--nonce", nonce, "--bridge", bridge or self.bridge_uuid],
                                     input=json.dumps(outer).encode(), capture_output=True, timeout=5)
            if value["state"] == "known":
                assert checked.returncode == 0, checked.stderr.decode()
                assert json.loads(checked.stdout) == value
                inputs = self.independent_inputs()
                hashed = subprocess.run([self.decoder, "--input"], input=json.dumps(inputs).encode(),
                                        capture_output=True, timeout=5)
                assert hashed.returncode == 0, hashed.stderr.decode()
                assert hashed.stdout.decode().strip() == value["configuration"]["runtime_input_digest"], value
            else:
                assert checked.returncode != 0 and not checked.stdout
        return value

    def __exit__(self, *_):
        for proc in reversed(self.procs):
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(5)
        for log in self.logs:
            log.close()
        clean = True
        for p in self.root.glob("*.log"):
            text = p.read_text(errors="replace")
            print(p.name + ":\n" + text[-12000:])
            clean &= "ERROR: AddressSanitizer" not in text and "runtime error:" not in text
        subprocess.run(["ip", "netns", "del", self.ns], check=True)
        self.temp.cleanup()
        assert clean, "native sanitizer error"


def extended(f, report):
    def case(name, check):
        check()
        report["cases"].append({"name": name, "status": "pass"})
        print("PASS " + name, flush=True)

    def known():
        value = f.witness()
        assert value["state"] == "known", value
        return value

    def withheld(reason=None, bridge=None):
        value = f.witness(bridge)
        assert value["state"] == "withheld", value
        if reason:
            assert value["reason"] == reason, value
        return value

    def wait_fixture(predicate, seconds=10):
        # Setup only: wait for an explicitly induced native state, never retry
        # an acceptance assertion or the production provider's failed call.
        deadline = time.monotonic() + seconds
        while not predicate():
            assert time.monotonic() < deadline, "fixture state did not arrive"
            time.sleep(.05)

    def args_rejected():
        for params in [[f.bridge_uuid], [f.bridge_uuid, "f" * 64, "extra"],
                       ["br-witness", "f" * 64], [f.bridge_uuid, "F" * 64],
                       [f.bridge_uuid, "f" * 63], ["/tmp/socket", "f" * 64]]:
            assert control(f.root / "vsd.ctl", "ovs-webui/stp-witness-v1", params).get("error") is not None
    case("fixed_uuid_nonce_and_exact_arity", args_rejected)
    case("foreign_uuid_has_no_partial_evidence", lambda: withheld("BRIDGE_NOT_CONFIGURED", str(uuid.uuid4())))

    def invalid_build():
        original = f.manifest_path.read_bytes()
        bad = dict(f.manifest, **{"ovs-vswitchd": "0" * 64})
        f.manifest_path.write_text(json.dumps(bad))
        try:
            f.attest()
        except AssertionError:
            pass
        else:
            raise AssertionError("wrong actual executable hash was trusted")
        finally:
            f.manifest_path.write_bytes(original)
        f.manifest_path.chmod(0o666)
        try:
            f.attest()
        except AssertionError:
            pass
        else:
            raise AssertionError("writable manifest was trusted")
        finally:
            f.manifest_path.chmod(0o600)
        f.attest()
    case("actual_peer_executable_hash_and_manifest_permissions_are_required", invalid_build)

    def no_side_effects():
        before = known()
        inputs = f.independent_inputs()
        for _ in range(12):
            after = known()
            for key in ["bridge", "database", "configuration", "native", "daemon_instance_id"]:
                assert before[key] == after[key], key
        assert inputs == f.independent_inputs()
        report["independent_input_image"] = inputs
    case("repeat_reads_preserve_configuration_epochs_and_native_local", no_side_effects)

    def raw_values():
        f.vsctl("set", "Bridge", "br-witness", "stp_enable=true", "rstp_enable=false",
                "other_config:stp-priority=4096", "other_config:rstp-priority=8192")
        value = known()
        p = value["configuration"]["source"]["parameters"]
        assert p["stp-priority"] == "4096" and p["rstp-priority"] == "8192"
        assert value["native"]["stp"]["local"]["priority"] == 4096
        f.vsctl("remove", "Bridge", "br-witness", "other_config", "stp-priority", "rstp-priority")
        assert known()["configuration"]["source"]["parameters"]["stp-priority"] is None
    case("raw_active_inactive_and_unset_values_are_preserved", raw_values)

    def unicode_digest():
        f.vsctl("set", "Bridge", "br-witness", 'other_config:witness-opaque="a:b,雪\\nvalue"')
        known()  # Each known call independently compares the actual C/Go hash.
        f.vsctl("remove", "Bridge", "br-witness", "other_config", "witness-opaque")
        known()
    case("c_go_typed_digest_includes_unicode_and_opaque_map_values", unicode_digest)

    def budget():
        f.vsctl("set", "Bridge", "br-witness", "other_config:stp-priority=" + "1" * 129)
        withheld("WITNESS_BUDGET")
        f.vsctl("remove", "Bridge", "br-witness", "other_config", "stp-priority")
        known()
    case("oversized_raw_parameter_withholds_all_fields", budget)

    def unit_caveat():
        f.vsctl("set", "Bridge", "br-witness", "other_config:stp-hello-time=2")
        value = known()
        assert value["configuration"]["source"]["parameters"]["stp-hello-time"] == "2"
        assert value["native"]["stp"]["local"]["hello_time_ms"] == 1000
        f.vsctl("remove", "Bridge", "br-witness", "other_config", "stp-hello-time")
        assert known()["native"]["stp"]["local"]["hello_time_ms"] == 2000
    case("native_stp_unit_caveat_is_reported_without_correction", unit_caveat)

    def external_reference():
        f.vsctl("--", "--id=@m", "create", "Mirror", "name=witness-mirror",
                "--", "set", "Bridge", "br-witness", "mirrors=@m")
        withheld("BINDING_UNPROVEN")
        f.vsctl("clear", "Bridge", "br-witness", "mirrors")
        known()
    case("unmodelled_table_reference_is_withheld", external_reference)

    def same_name_uuid():
        before = known()
        old = f.bridge_uuid
        columns = json.loads((EXTENSION / "input-columns.json").read_text())["Bridge"]
        rows = f.transaction([{"op": "select", "table": "Bridge", "where": [["_uuid", "==", ["uuid", old]]], "columns": columns},
                              {"op": "select", "table": "Open_vSwitch", "where": [], "columns": ["_uuid", "next_cfg"]}])
        root = rows[1]["rows"][0]
        next_cfg = root["next_cfg"] + 1
        result = f.transaction([
            {"op": "insert", "table": "Bridge", "uuid-name": "new_bridge", "row": rows[0]["rows"][0]},
            {"op": "mutate", "table": "Open_vSwitch", "where": [], "mutations": [
                ["bridges", "delete", ["set", [["uuid", old]]]],
                ["bridges", "insert", ["set", [["named-uuid", "new_bridge"]]]]]},
            {"op": "delete", "table": "Bridge", "where": [["_uuid", "==", ["uuid", old]]]},
            {"op": "update", "table": "Open_vSwitch", "where": [], "row": {"next_cfg": next_cfg}}])
        f.bridge_uuid = result[0]["uuid"][1]
        wait_fixture(lambda: int(f.vsctl("get", "Open_vSwitch", ".", "cur_cfg")) == next_cfg)
        after = known()
        assert after["bridge"]["ovs_uuid"] != old
        assert after["bridge"]["runtime_instance_id"] == before["bridge"]["runtime_instance_id"], "fixture must exercise real runtime reuse"
        assert int(after["bridge"]["binding_epoch"]) > int(before["bridge"]["binding_epoch"])
        withheld("BRIDGE_NOT_CONFIGURED", old)
    case("same_name_new_uuid_invalidates_binding_even_when_runtime_is_reused", same_name_uuid)

    def settled_aba():
        before = known()
        f.vsctl("set", "Bridge", "br-witness", "other_config:stp-priority=4096")
        middle = known()
        f.vsctl("remove", "Bridge", "br-witness", "other_config", "stp-priority")
        after = known()
        assert before["native"] == after["native"] and middle["native"] != after["native"]
        assert int(after["configuration"]["epoch"]) > int(before["configuration"]["epoch"])
    case("processed_configuration_ABA_advances_epoch", settled_aba)

    def non_alert_input():
        before = known()
        row = f.transaction([{"op": "select", "table": "Port", "where": [["name", "==", "br-witness"]], "columns": ["_uuid"]}])[0]["rows"][0]
        f.transaction([{"op": "update", "table": "Port", "where": [["_uuid", "==", row["_uuid"]]], "row": {"trunks": ["set", [7, 9]]}}])
        after = f.witness()
        if after["state"] == "known":
            assert int(after["configuration"]["epoch"]) > int(before["configuration"]["epoch"])
            assert after["configuration"]["runtime_input_digest"] != before["configuration"]["runtime_input_digest"]
        f.transaction([{"op": "update", "table": "Port", "where": [["_uuid", "==", row["_uuid"]]], "row": {"trunks": ["set", []]}}])
        f.sync()
        known()
    case("omit_alert_input_change_cannot_reuse_old_configuration_evidence", non_alert_input)

    def both_config_flags():
        f.vsctl("set", "Bridge", "br-witness", "stp_enable=true", "rstp_enable=true")
        value = known()
        assert value["configuration"]["source"]["stp_enable"] and value["configuration"]["source"]["rstp_enable"]
        assert not value["native"]["stp"]["enabled"] and value["native"]["rstp"]["enabled"]
        if f.decoder:
            checked = subprocess.run([f.decoder, "--nonce", value["nonce"], "--bridge", f.bridge_uuid, "--exclusive"],
                                     input=json.dumps({"id": 1, "error": None, "result": json.dumps(value)}).encode(), capture_output=True, timeout=5)
            assert checked.returncode != 0 and not checked.stdout
        f.vsctl("set", "Bridge", "br-witness", "stp_enable=true", "rstp_enable=false")
        known()
    case("both_config_flags_report_native_rstp_precedence_without_authorizing_transition", both_config_flags)

    def disabled():
        f.vsctl("set", "Bridge", "br-witness", "stp_enable=false", "rstp_enable=false")
        value = known()
        assert all(e == {"enabled": False, "local": None} for e in value["native"].values())
        f.vsctl("set", "Bridge", "br-witness", "stp_enable=true")
        known()
    case("both_disabled_are_observed_without_default_local_values", disabled)

    def paused():
        os.kill(f.vswitchd.pid, signal.SIGSTOP)
        start = time.monotonic()
        try:
            f.witness()
        except socket.timeout:
            pass
        else:
            raise AssertionError("paused daemon unexpectedly returned a witness")
        finally:
            os.kill(f.vswitchd.pid, signal.SIGCONT)
        report["paused_control_elapsed_seconds"] = time.monotonic() - start
        f.sync()
        known()
    case("paused_daemon_times_out_without_cached_evidence", paused)

    def native_non_root():
        f.network("link", "add", "witness-a", "type", "veth", "peer", "name", "witness-b")
        f.network("link", "set", "witness-a", "up")
        f.network("link", "set", "witness-b", "up")
        f.vsctl("add-br", "br-peer", "--", "add-port", "br-witness", "witness-a",
                "--", "add-port", "br-peer", "witness-b", "--", "set", "Bridge", "br-peer",
                "stp_enable=true", "other_config:stp-priority=4096", "other_config:stp-max-age=12", "other_config:stp-forward-delay=9")
        for protocol in ["stp", "rstp"]:
            if protocol == "rstp":
                f.vsctl("set", "Bridge", "br-witness", "stp_enable=false", "rstp_enable=true", "--",
                        "set", "Bridge", "br-peer", "stp_enable=false", "rstp_enable=true",
                        "other_config:rstp-priority=4096", "other_config:rstp-max-age=12", "other_config:rstp-forward-delay=9")
            def learned():
                text = control(f.root / "vsd.ctl", protocol + "/show", ["br-witness"])["result"]
                root = text.split("Root ID:")[1].split("Bridge ID:")[0]
                timers = text.split("Bridge ID:")[1] if protocol == "stp" else root
                return "This bridge is the root" not in root and "12s" in timers
            wait_fixture(learned, 15)
            value = known()
            local = value["native"][protocol]["local"]
            assert local["max_age_ms"] == 20000 and local["forward_delay_ms"] == 15000
            report["cases"].append({"name": protocol + "_non_root_local_differs_from_learned_timers", "status": "pass"})
    native_non_root()

    def setter_error():
        f.network("link", "add", "witness-c", "type", "veth", "peer", "name", "witness-d")
        f.network("link", "set", "witness-c", "up")
        f.vsctl("add-port", "br-witness", "witness-c", "--",
                "set", "Bridge", "br-witness", "stp_enable=true", "rstp_enable=false", "--",
                "set", "Port", "witness-a", "other_config:stp-port-num=1")
        withheld("SETTER_REPORTED_ERROR")
        f.vsctl("remove", "Port", "witness-a", "other_config", "stp-port-num")
        known()
    case("real_mixed_manual_stp_port_ids_withhold_setter_completion", setter_error)

    def contention():
        before = known()
        with socket.socket(socket.AF_UNIX) as thief:
            thief.settimeout(2)
            thief.connect(str(f.root / "db.sock"))
            thief.sendall(b'{"method":"steal","params":["ovs_vswitchd"],"id":77}\n')
            data = b""
            while len(data) < 65536:
                data += thief.recv(4096)
                try:
                    reply = json.loads(data)
                    break
                except json.JSONDecodeError:
                    continue
            assert reply["result"]["locked"]
            wait_fixture(lambda: "br-witness" not in control(f.root / "vsd.ctl", "dpif/show", [])["result"])
            withheld("IDL_LOCK_CONTENDED")
        # Native IDL re-acquisition recreates the bridge; wait on its standard
        # status surface before making a single acceptance witness call.
        wait_fixture(lambda: "br-witness" in control(f.root / "vsd.ctl", "dpif/show", [])["result"])
        f.sync()
        after = known()
        assert after["daemon_instance_id"] == before["daemon_instance_id"]
        assert int(after["database"]["authority_epoch"]) > int(before["database"]["authority_epoch"])
        assert after["bridge"]["runtime_instance_id"] != before["bridge"]["runtime_instance_id"]
    case("actual_lock_steal_and_reacquire_changes_authority_and_runtime", contention)

    def restart_daemon():
        before = known()
        f.vswitchd.terminate()
        f.vswitchd.wait(5)
        f.vswitchd = f.start("ovs-vswitchd", "--no-chdir", "--unixctl=" + str(f.root / "vsd.ctl"),
                             "unix:" + str(f.root / "db.sock"))
        f.sync()
        after = known()
        assert after["daemon_instance_id"] != before["daemon_instance_id"]
        assert after["bridge"]["runtime_instance_id"] != before["bridge"]["runtime_instance_id"]
    case("process_restart_does_not_reuse_daemon_or_runtime_instance", restart_daemon)

    def connection_reset():
        before = known()
        f.server.terminate()
        f.server.wait(5)
        states = []
        def disconnected():
            value = f.witness()
            states.append(value["state"] if value["state"] == "known" else value["reason"])
            return value["state"] == "withheld" and value["reason"] == "IDL_NOT_CONNECTED"
        wait_fixture(disconnected)
        withheld("IDL_NOT_CONNECTED")
        f.server = f.start("ovsdb-server", "--no-chdir", "--unixctl=" + str(f.root / "db.ctl"),
                           "--remote=punix:" + str(f.root / "db.sock"), str(f.root / "conf.db"))
        wait_fixture(f.database_ready)
        f.sync()
        after = known()
        assert after["daemon_instance_id"] == before["daemon_instance_id"]
        assert int(after["database"]["authority_epoch"]) > int(before["database"]["authority_epoch"])
        report["disconnect_fixture_states"] = states
    case("real_database_disconnect_and_reconnect_do_not_reuse_authority_epoch", connection_reset)


def fdb_sample_fixture(f, report):
    """Check the native command on disposable Linux Bridges and one veth."""
    bridge, port, peer = "br-fdb", "fdb-port", "fdb-peer"
    method = "ovs-webui/fdb-sample-v1"
    ctl = f.root / "vsd.ctl"
    f.vsctl("add-br", bridge)
    bridge_uuid = f.vsctl("get", "Bridge", bridge, "_uuid")

    def sample():
        outer = control(ctl, method, [bridge_uuid, bridge])
        assert outer.get("error") is None, outer
        value = json.loads(outer["result"])
        assert set(value) == {"version", "bridge_uuid", "bridge_name", "total", "rows"}
        assert value["version"] == 1 and value["bridge_uuid"] == bridge_uuid and value["bridge_name"] == bridge
        assert len(value["rows"]) == min(value["total"], 256)
        for row in value["rows"]:
            assert set(row) == {"mac", "vlan", "ofport", "port_name", "age_seconds"}
        return value

    assert sample()["total"] == 0
    for params in [[bridge_uuid], [bridge_uuid, bridge, "1"], [f.bridge_uuid, bridge],
                   [bridge_uuid, "br-witness"], [bridge_uuid.upper(), bridge], [bridge_uuid, "../sock"]]:
        response = control(ctl, method, params)
        assert response.get("error") and response.get("result") is None, response
    report["cases"].append({"name": "fdb_fixed_bridge_binding_and_empty_sample", "status": "pass"})

    f.network("link", "add", port, "type", "veth", "peer", "name", peer)
    f.vsctl("add-port", bridge, port, "--", "set", "Port", port, "tag=27")
    f.network("link", "set", port, "up")
    f.network("link", "set", peer, "up")
    ofport = int(f.vsctl("get", "Interface", port, "ofport"))
    assert ofport > 0
    static, learned = "02:00:70:10:00:01", "02:00:70:10:00:02"
    response = control(ctl, "fdb/add", [bridge, port, "27", static])
    assert response.get("error") is None, response
    frame = bytes.fromhex("ff ff ff ff ff ff 02 00 70 10 00 02 88 b5") + bytes(46)
    code = ("import socket; "
            "s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(0x88b5)); "
            "s.bind((" + repr(peer) + ", 0x88b5)); s.send(bytes.fromhex(" + repr(frame.hex()) + "))")
    subprocess.run(["ip", "netns", "exec", f.ns, sys.executable, "-c", code],
                   check=True, timeout=5)
    deadline = time.monotonic() + 5
    while True:
        rows = {row["mac"]: row for row in sample()["rows"]}
        if learned in rows:
            break
        assert time.monotonic() < deadline, "OVS did not learn the isolated veth frame"
        time.sleep(.05)
    assert static in rows and rows[static]["age_seconds"] is None
    assert isinstance(rows[learned]["age_seconds"], int) and rows[learned]["age_seconds"] >= 0
    for mac in [static, learned]:
        row = rows[mac]
        assert (row["vlan"], row["port_name"], row["ofport"]) == (27, port, ofport), row
    report["cases"].append({"name": "fdb_static_and_learned_veth_rows", "status": "pass"})

    for i in range(260):
        mac = f"02:00:70:11:{i >> 8:02x}:{i & 255:02x}"
        response = control(ctl, "fdb/add", [bridge, port, "27", mac])
        assert response.get("error") is None, response
    bounded = sample()
    assert bounded["total"] >= 262 and len(bounded["rows"]) == 256
    assert len({(r["mac"], r["vlan"]) for r in bounded["rows"]}) == 256
    report["fdb_sample"] = {"native_total": bounded["total"], "returned_rows": len(bounded["rows"])}
    report["cases"].append({"name": "fdb_native_cap_has_explicit_total", "status": "pass"})

    f.vsctl("del-br", bridge)
    f.vsctl("add-br", bridge)
    replacement = f.vsctl("get", "Bridge", bridge, "_uuid")
    assert replacement != bridge_uuid
    wrong = control(ctl, method, [bridge_uuid, bridge])
    assert wrong.get("error") and wrong.get("result") is None, wrong
    f.vsctl("del-br", bridge)
    f.network("link", "del", port)
    report["cases"].append({"name": "fdb_same_name_replacement_cannot_reuse_uuid", "status": "pass"})


def main():
    parser = argparse.ArgumentParser()
    for name in ["build", "source", "mode", "report"]:
        parser.add_argument("--" + name, required=True)
    args = parser.parse_args()
    subprocess.run(["modprobe", "openvswitch"], check=True)
    report = {"mode": args.mode, "cases": [], "runtime": VERSION, "architecture": os.uname().machine}
    try:
        decoder = str(Path("outputs/ovs-witness-ci/decoder").resolve())
        with Fixture(args.build, args.source, decoder if Path(decoder).exists() else None) as f:
            listing = control(f.root / "vsd.ctl", "list-commands", [])["result"]
            if args.mode == "default":
                assert "ovs-webui/" not in listing
                report["cases"].append({"name": "default_build_has_no_extension_command", "status": "pass"})
            else:
                value = f.witness()
                assert value["state"] == "known", value
                assert value["bridge"]["ovs_uuid"] == f.bridge_uuid
                assert value["native"]["stp"]["enabled"] and not value["native"]["rstp"]["enabled"]
                assert value["native"]["stp"]["local"]["hello_time_ms"] == 2000
                report["sample"] = value
                report["cases"].append({"name": "kernel_stp_identity_and_local_snapshot", "status": "pass"})
                preflight(f, args.mode, report)
                f.vsctl("set", "Bridge", "br-witness", "stp_enable=false", "rstp_enable=true")
                value = f.witness()
                assert value["state"] == "known", value
                assert value["native"]["rstp"]["enabled"] and not value["native"]["stp"]["enabled"]
                report["cases"].append({"name": "kernel_rstp_exclusive_local_snapshot", "status": "pass"})
                extended(f, report)
                multicast_groups(f,args.mode,report)
                assert "ovs-webui/fdb-sample-v1" in listing
                fdb_sample_fixture(f, report)
            multicast_write(f,args.mode,report)
            static_tunnel_write(f,args.mode,report)
            mirror_write(f,args.mode,report)
            report["executable_sha256"] = f.attest()
        report["status"] = "pass"
    except BaseException as e:
        report["status"] = "fail"
        report["error"] = repr(e)
        raise
    finally:
        Path(args.report).write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
