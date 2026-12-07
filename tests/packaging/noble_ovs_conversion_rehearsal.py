"""Rehearse standalone OVSDB conversion and byte recovery on new temporary files."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import stat
import subprocess
import sys
import tarfile
import tempfile

from noble_ovs_transition_inputs import (
    INRELEASE_SHA256, NATIVE_MACHINE, PACKAGES, REVIEWED_SNAPSHOT, SIGNER, SLOTS, open_deb_payload, require, require_native_host,
)
from ubuntu_ovs_debs import MAX_DEB, MAX_MEMBER, payload_files, unique_object
from ubuntu_qemu_pilot import download_archive_packages, ubuntu_sources


APPROVED_PACKAGES = {
    "amd64": {
        "prior": {
            "openvswitch-common": "72ef462d3353005bf11bede16032db94707e7c4cd5b01e98f03f02a94be42398",
            "openvswitch-switch": "f0cc168287fe1d990497f425d8c8de6e06cf1f601e4914c336128960a4a49612",
        },
        "candidate": {
            "openvswitch-common": "5f6a21e2b1b1695549a11506e1b686cd00236a65813515a3e0629028e791e941",
            "openvswitch-switch": "7a9a359d6a3bc207b210ef2cf6b9f11244f89eb2a910b4ba863ebef08e85dd0a",
        },
    },
    "arm64": {
        "prior": {
            "openvswitch-common": "582c39fd9667a339af59a951597a69ddd85db1637a43e5431aa848acc5aefbdd",
            "openvswitch-switch": "a6a1176733fa34216dc621cdd2c176ac854e31ab85cc96ba7af42664645bc180",
        },
        "candidate": {
            "openvswitch-common": "087671646dee4bedc9de360ff803f6fd39c48e2141294f20819cf569147259c9",
            "openvswitch-switch": "0bc31001d400e96cd60666059a04b16bc18dc2c2e8638dd66c16da20bb3467c7",
        },
    },
}
APPROVED_SCHEMAS = {
    "prior": ("8.5.0", "4dd66f8dd00d0fa51bf4dfbb3ed75741b9031a4b2cb660ee558c4d368a87e221"),
    "candidate": ("8.5.1", "c18c754664bdb880c73d7ba49553fc898c43b1b8fbc80b6c0e53162b3cd36fba"),
}
TOOL_LIBRARIES = {
    "amd64": {
        "libunbound8": {
            "version": "1.19.2-1ubuntu3.12", "sha256": "e1d2295698567b1dfadc940d7fd69a8bab9be617bb886de2fc8297de514df3b0",
            "size": 449758, "archive_filename": "pool/main/u/unbound/libunbound8_1.19.2-1ubuntu3.12_amd64.deb", "source": "unbound",
        },
        "libevent-2.1-7t64": {
            "version": "2.1.12-stable-9ubuntu2.2", "sha256": "083ced6efb23476cb4de4e441b741af02db5653e67fa7fcd6cf7e5f7b78f6101",
            "size": 145930, "archive_filename": "pool/main/libe/libevent/libevent-2.1-7t64_2.1.12-stable-9ubuntu2.2_amd64.deb", "source": "libevent",
        },
    },
    "arm64": {
        "libunbound8": {
            "version": "1.19.2-1ubuntu3.12", "sha256": "6cc65ae8ff67197c41b2c3d36db3818008f3bc5a43d2202a9163c85be29b4442",
            "size": 432658, "archive_filename": "pool/main/u/unbound/libunbound8_1.19.2-1ubuntu3.12_arm64.deb", "source": "unbound",
        },
        "libevent-2.1-7t64": {
            "version": "2.1.12-stable-9ubuntu2.2", "sha256": "fa673bc6df96f47db3aad32fa0158fccd0d15af9065fa4a4e11d90007abe4c9f",
            "size": 140880, "archive_filename": "pool/main/libe/libevent/libevent-2.1-7t64_2.1.12-stable-9ubuntu2.2_arm64.deb", "source": "libevent",
        },
    },
}
SWITCH_LIBRARY = {
    "amd64": {"version": "1.4.2-1ubuntu4", "sha256": "6eaf69551fd4d4a97ef454a5dc9c8a47a53ab072079a8bf6230832c9bcf11aaa",
              "size": 62472, "archive_filename": "pool/main/x/xdp-tools/libxdp1_1.4.2-1ubuntu4_amd64.deb", "source": "xdp-tools"},
    "arm64": {"version": "1.4.2-1ubuntu4", "sha256": "0dfa45ca1c55032c1f2ce6b860f7884edc508489cabda3c79e0ba1242a9d5de5",
              "size": 62842, "archive_filename": "pool/main/x/xdp-tools/libxdp1_1.4.2-1ubuntu4_arm64.deb", "source": "xdp-tools"},
}
MAX_DB = 8 << 20
MAX_MANIFEST = 64 << 10
MAX_REPLY = 64 << 10
UUID = re.compile(r"[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}")
PREFIXES = ("ip_src", "ip_dst", "ipv6_src", "ipv6_dst")
MARKER_KEY = "ovs-webui-rehearsal-id"


def checksum(data):
    return hashlib.sha256(data).hexdigest()


def read_regular(path, limit):
    require(path.absolute().resolve(strict=True) == path.absolute(), "rehearsal inputs must be regular files without symlinks")
    fd = os.open(path, os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_BINARY", 0))
    with os.fdopen(fd, "rb") as stream:
        info = os.fstat(stream.fileno())
        require(stat.S_ISREG(info.st_mode) and 0 < info.st_size <= limit, "rehearsal file exceeds its size boundary")
        data = stream.read(limit + 1)
        require(len(data) == info.st_size, "rehearsal file changed during reading")
        return data


def write_new(path, data, mode=0o600):
    with path.open("xb") as stream:
        stream.write(data)
        stream.flush()
        os.fsync(stream.fileno())
    path.chmod(mode)


def json_bytes(document):
    return (json.dumps(document, indent=2, sort_keys=True) + "\n").encode("ascii")


def schema_identity(raw, slot):
    schema = json.loads(raw, object_pairs_hook=unique_object)
    version, digest = APPROVED_SCHEMAS[slot]
    capacity = schema["tables"]["Flow_Table"]["columns"]["prefixes"]["type"]["max"]
    require(checksum(raw) == digest and (schema["name"], schema["version"], capacity) ==
            ("Open_vSwitch", version, 3 if slot == "prior" else 4) and isinstance(schema["cksum"], str) and
            re.fullmatch(r"[0-9]+ [0-9]+", schema["cksum"]), "packaged OVSDB schema identity differs")
    return {"name": schema["name"], "version": version, "ovsdb_cksum": schema["cksum"], "sha256": digest, "prefix_capacity": capacity}


def stage_inputs(source, expected_digest, work, arch, *, daemons=False):
    raw = read_regular(source / "manifest.json", MAX_MANIFEST)
    require(checksum(raw) == expected_digest, "reviewed signed-input manifest SHA-256 differs")
    manifest = json.loads(raw, object_pairs_hook=unique_object)
    require((manifest["scope"], manifest["snapshot"], manifest["architecture"], manifest["schema_bytes_equal"]) ==
            ("signed-ovs-rehearsal-inputs-only", REVIEWED_SNAPSHOT, arch, False) and
            set(manifest["slots"]) == set(SLOTS[arch]), "reviewed signed-input manifest scope differs")
    stages = {}
    for slot, (pocket, version) in SLOTS[arch].items():
        row = manifest["slots"][slot]
        require((row["pocket"], row["signer"], row["version"], row["inrelease_sha256"]) ==
                (pocket, SIGNER, version, INRELEASE_SHA256[pocket]) and set(row["packages"]) == set(PACKAGES),
                "reviewed signed-input source differs")
        directory = work / slot
        directory.mkdir(mode=0o700)
        selected = {"openvswitch-common": "bin/ovsdb-tool", "openvswitch-switch": "vswitch.ovsschema"}
        runtime = {}
        for name, item in row["packages"].items():
            path = directory / (name + ".deb")
            data = read_regular(source / slot / path.name, MAX_DEB)
            digest = APPROVED_PACKAGES[arch][slot][name]
            require((item["version"], item["sha256"], item["size"]) == (version, digest, len(data)) and
                    checksum(data) == digest, "reviewed signed DEB bytes differ")
            write_new(path, data, 0o400)
            with open_deb_payload(path, name, version, directory, arch) as archive:
                for key, asset in payload_files(archive, name, arch):
                    if not daemons and key != selected[name]:
                        continue
                    digest = checksum(asset)
                    require(item["payload"][key]["sha256"] == digest and item["payload"][key]["size"] == len(asset),
                            "signed input executable or schema payload differs")
                    executable = key.startswith("bin/")
                    target = directory / (Path(key).name if executable else "schema")
                    write_new(target, asset, 0o500 if executable else 0o400)
                    if executable:
                        runtime[target.name] = {"path": target, "sha256": digest}
        schema = directory / "schema"
        tool = directory / "ovsdb-tool"
        stages[slot] = {"tool": tool, "schema": schema, "identity": schema_identity(read_regular(schema, MAX_MEMBER), slot),
                        "tool_sha256": checksum(read_regular(tool, MAX_MEMBER))}
        if daemons:
            stages[slot]["runtime"] = runtime
    return stages


def run_tool(root, executable, *arguments):
    env = {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C", "HOME": str(root), "TMPDIR": str(root),
           "LD_LIBRARY_PATH": str(root / "lib")}
    result = subprocess.run([str(executable), *map(str, arguments)], cwd=root, env=env, stdin=subprocess.DEVNULL,
                            capture_output=True, timeout=20, check=False)
    require(result.returncode == 0 and len(result.stdout) <= MAX_REPLY,
            f"isolated ovsdb-tool {arguments[0]} failed with status {result.returncode}")
    return result.stdout.decode("utf-8").strip()


def tool_libraries(arch, daemons):
    approved = TOOL_LIBRARIES[arch]
    if daemons:
        approved = {**approved, "libxdp1": SWITCH_LIBRARY[arch]}
    return approved


def fetch_tool_libraries(root, arch, approved):
    versions = {name: row["version"] for name, row in approved.items()}
    packages = download_archive_packages(root, arch, "ubuntu", ubuntu_sources(arch), versions)
    require(packages == approved, "reviewed OVSDB tool library archive identity differs")


def stage_tool_libraries(root, arch, *, daemons=False, source=None):
    approved = tool_libraries(arch, daemons)
    if source is None:
        fetch_tool_libraries(root, arch, approved)
        source = root
    (root / "lib").mkdir(mode=0o700)
    evidence = {}
    for name, details in approved.items():
        path = source / (name + ".deb")
        package = read_regular(path, MAX_DEB)
        require(len(package) == details["size"] and checksum(package) == details["sha256"], "reviewed tool library bytes differ")
        with open_deb_payload(path, name, details["version"], root, arch) as archive:
            [(location, contents)] = list(payload_files(archive, name, arch))
        write_new(root / location, contents, 0o400)
        evidence[name] = {**details, "staged_file": location, "staged_sha256": checksum(contents)}
    return evidence


def transaction(tool, mode, db, operations):
    result = json.loads(tool(mode, db, json.dumps(["Open_vSwitch", *operations], separators=(",", ":"))), object_pairs_hook=unique_object)
    require(isinstance(result, list) and len(result) == len(operations) and
            all(isinstance(row, dict) and "error" not in row for row in result), "isolated OVSDB transaction did not succeed")
    return result


def seed_database(tool, database, schema, marker):
    tool("create", database, schema)
    transaction(tool, "transact", database, [
        {"op": "insert", "table": "Flow_Table", "uuid-name": "flow",
         "row": {"prefixes": ["set", list(PREFIXES[:3])]}},
        {"op": "insert", "table": "Bridge", "uuid-name": "bridge",
         "row": {"name": "rehearsal0", "flow_tables": ["map", [[0, ["named-uuid", "flow"]]]]}},
        {"op": "insert", "table": "Open_vSwitch",
         "row": {"bridges": ["set", [["named-uuid", "bridge"]]], "external_ids": ["map", [[MARKER_KEY, marker]]]}},
    ])


def prove_database(tool, database, schema, marker, count):
    for command, field in (("db-name", "name"), ("db-version", "version"), ("db-cksum", "ovsdb_cksum")):
        require(tool(command, database) == schema[field], "standalone OVSDB name, version or schema checksum differs")
    tables = {"Open_vSwitch": "external_ids", "Bridge": "name", "Flow_Table": "prefixes"}
    rows = transaction(tool, "query", database, [{"op": "select", "table": table, "where": [], "columns": ["_uuid", field]}
                                                 for table, field in tables.items()])
    selected = {}
    for table, reply in zip(tables, rows):
        [row] = reply["rows"]
        uuid = row["_uuid"]
        require(isinstance(uuid, list) and len(uuid) == 2 and uuid[0] == "uuid" and UUID.fullmatch(uuid[1]), "standalone OVSDB row identity differs")
        selected[table] = row
    prefixes = selected["Flow_Table"]["prefixes"]
    require(selected["Open_vSwitch"]["external_ids"] == ["map", [[MARKER_KEY, marker]]] and
            selected["Bridge"]["name"] == "rehearsal0" and prefixes[0] == "set" and sorted(prefixes[1]) == sorted(PREFIXES[:count]),
            "standalone OVSDB retained marker or scoped prefixes differ")
    return {table: row["_uuid"][1] for table, row in selected.items()}


def recover_sealed(seal, expected, target):
    recorded = json.loads(read_regular(seal / "manifest.json", MAX_MANIFEST), object_pairs_hook=unique_object)
    database = read_regular(seal / "old.db", MAX_DB)
    schema = read_regular(seal / "schema", MAX_MEMBER)
    require(recorded == expected and checksum(database) == recorded["database_sha256"] and checksum(schema) == recorded["schema_sha256"],
            "sealed old database or schema differs")
    write_new(target, database)


def rehearse(root, stages, marker, arch, invoke=run_tool):
    prior, candidate = stages["prior"], stages["candidate"]

    def old(*args):
        return invoke(root, prior["tool"], *args)

    def new(*args):
        return invoke(root, candidate["tool"], *args)

    original, target, recovered = (root / name for name in ("original.db", "converted-copy.db", "recovered.db"))
    require(not any(os.path.lexists(path) for path in (original, target, recovered, root / "seal")), "rehearsal database files must be new")
    seed_database(old, original, prior["schema"], marker)
    row_ids = prove_database(old, original, prior["identity"], marker, 3)
    old_bytes = read_regular(original, MAX_DB)
    sealed = {"database_sha256": checksum(old_bytes), "schema_sha256": prior["identity"]["sha256"], "rows": row_ids}
    seal = root / "seal"
    seal.mkdir(mode=0o700)
    write_new(seal / "old.db", old_bytes, 0o400)
    write_new(seal / "schema", read_regular(prior["schema"], MAX_MEMBER), 0o400)
    write_new(seal / "manifest.json", json_bytes(sealed), 0o400)

    recover_sealed(seal, sealed, target)
    new("convert", target, candidate["schema"])
    require(prove_database(new, target, candidate["identity"], marker, 3) == row_ids, "conversion changed row identities")
    converted = checksum(read_regular(target, MAX_DB))
    require(converted != sealed["database_sha256"], "candidate conversion did not change the scoped database")
    update = transaction(new, "transact", target, [{"op": "update", "table": "Flow_Table",
        "where": [["_uuid", "==", ["uuid", row_ids["Flow_Table"]]]], "row": {"prefixes": ["set", list(PREFIXES)]}}])
    require(update == [{"count": 1}] and prove_database(new, target, candidate["identity"], marker, 4) == row_ids,
            "candidate-only schema boundary was not observed")
    require(read_regular(original, MAX_DB) == old_bytes, "the original database changed while rehearsing the copy")
    original.rename(root / "held-original.db")

    recover_sealed(seal, sealed, recovered)
    require(prove_database(old, recovered, prior["identity"], marker, 3) == row_ids and read_regular(recovered, MAX_DB) == old_bytes,
            "independent sealed recovery differs from the original bytes or identities")
    return {"scope": "isolated-ovsdb-file-conversion-and-recovery", "snapshot": REVIEWED_SNAPSHOT, "architecture": arch,
            "prior_schema": prior["identity"], "candidate_schema": candidate["identity"],
            "prior_tool_sha256": prior["tool_sha256"], "candidate_tool_sha256": candidate["tool_sha256"],
            "sealed_database_sha256": sealed["database_sha256"], "converted_database_sha256": converted,
            "candidate_four_prefix_database_sha256": checksum(read_regular(target, MAX_DB)),
            "independent_old_byte_recovery": True, "original_copy_preserved": True, "row_identities_verified": row_ids}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=NATIVE_MACHINE, required=True)
    parser.add_argument("--inputs", type=Path, required=True, help="previously verified Noble signed-input acquisition")
    parser.add_argument("--manifest-sha256", required=True)
    args = parser.parse_args()
    require_native_host(args.arch)
    require(re.fullmatch(r"[a-f0-9]{64}", args.manifest_sha256), "exact reviewed acquisition manifest SHA-256 required")
    with tempfile.TemporaryDirectory(prefix="ovsdb-file-rehearsal-", dir="/tmp") as directory:
        root = Path(directory).resolve(strict=True)
        status = root.stat()
        require(status.st_uid == os.geteuid() and stat.S_IMODE(status.st_mode) == 0o700, "private temporary workspace required")
        os.umask(0o077)
        stages = stage_inputs(args.inputs.absolute(), args.manifest_sha256, root, args.arch)
        libraries = stage_tool_libraries(root, args.arch)
        observed_versions = {}
        for slot, version in (("prior", "3.3.0"), ("candidate", "3.3.9")):
            reported = run_tool(root, stages[slot]["tool"], "--version").splitlines()
            require(reported and reported[0] == f"ovsdb-tool (Open vSwitch) {version}", "reviewed OVSDB tool did not load its exact version")
            observed_versions[slot] = reported[0]
        report = rehearse(root, stages, secrets.token_hex(16), args.arch)
    sys.stdout.buffer.write(json_bytes({**report, "input_manifest_sha256": args.manifest_sha256,
                                       "tool_versions": observed_versions, "tool_runtime_libraries": libraries}))


if __name__ == "__main__":
    try:
        main()
    except (KeyError, OSError, RuntimeError, TypeError, ValueError, subprocess.SubprocessError, tarfile.TarError) as error:
        sys.exit(f"Noble OVSDB rehearsal unavailable: {error}")
