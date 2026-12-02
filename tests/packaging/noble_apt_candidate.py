"""Read-only setup-plan witness for a clean, disposable Ubuntu Noble guest."""

import hashlib
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile
import uuid


SCOPE = "isolated-noble-candidate-apt-setup-plan"
SNAPSHOT = "20261126T000000Z"
SIGNER = "F6ECB3762474EDA9D21B7022871920D1991BC93C"
TARGET = "3.3.9-0ubuntu0.24.04.1"
MACHINE = {"amd64": "x86_64", "arm64": "aarch64"}
STOCK_RECEIPT = "stock-apt-inputs.json"
STOCK_PINS = {
    "amd64": "350bd69aca12b8ed9bf49380b6ab185cd568466e1c9def5f4b6f7a276dbc26db",
    "arm64": "2babe32c8dd369aefc7c11bd65643f7057491903a2e2e78db1d180c45b397bfc",
}
OVS = ("openvswitch-common", "openvswitch-switch", "python3-openvswitch")
EXTRA_IDENTITIES = {
    "libevent-2.1-7t64": ("2.1.12-stable-9ubuntu2.2", "libe/libevent", "noble-updates"),
    "libunbound8": ("1.19.2-1ubuntu3.12", "u/unbound", "noble-updates"),
    "libxdp1": ("1.4.2-1ubuntu4", "x/xdp-tools", "noble"),
    "python3-sortedcontainers": ("2.4.0-2", "s/sortedcontainers", "noble"),
}
# Reviewed amd64 and arm64 main Packages entries from the fixed snapshot.
EXTRA_PINS = {
    "amd64": (
        (145930, "083ced6efb23476cb4de4e441b741af02db5653e67fa7fcd6cf7e5f7b78f6101"),
        (449758, "e1d2295698567b1dfadc940d7fd69a8bab9be617bb886de2fc8297de514df3b0"),
        (62472, "6eaf69551fd4d4a97ef454a5dc9c8a47a53ab072079a8bf6230832c9bcf11aaa"),
    ),
    "arm64": (
        (140880, "fa673bc6df96f47db3aad32fa0158fccd0d15af9065fa4a4e11d90007abe4c9f"),
        (432658, "6cc65ae8ff67197c41b2c3d36db3818008f3bc5a43d2202a9163c85be29b4442"),
        (62842, "0dfa45ca1c55032c1f2ce6b860f7884edc508489cabda3c79e0ba1242a9d5de5"),
    ),
    "all": (27620, "b7db13098aa10059e8fc252d0ebdd786604c3fde75036cec12565871af6959ad"),
}
PREREQUISITES = {
    "init-system-helpers", "kmod", "netbase", "openssl", "procps", "python3-netifaces",
    "uuid-runtime", "python3", "libbpf1", "libc6", "libcap-ng0", "libnuma1", "libssl3t64",
}
SUGGESTS = {"ethtool", "openvswitch-doc", "python3-netaddr", "python3-pyparsing", "python-sortedcontainers-doc"}
MOUNT = Path("/mnt/ovs-noble-apt-fixture")
SCRATCH = Path("/var/tmp")
STATUS = Path("/var/lib/dpkg/status")
BOOT = Path("/proc/sys/kernel/random/boot_id")
APT = "/usr/bin/apt-get"
ENV = {"PATH": "/usr/bin:/bin", "LC_ALL": "C"}
OPT_IN = "OVS_WEBUI_NATIVE_APT_SIMULATION"
MAX_STATUS = 32 << 20
MAX_OUTPUT = 64 << 10
MAX_DEB = 4 << 20
SHA = re.compile(r"[a-f0-9]{64}")
NAME = r"[a-z0-9][a-z0-9+.-]{1,127}"
VERSION = r"[0-9][A-Za-z0-9.+:~-]{0,127}"
ACTION = re.compile(rf"(Inst|Conf) ({NAME})(?::(amd64|arm64))? \(({VERSION}) local-deb \[(amd64|arm64|all)\]\)")
SUMMARY = re.compile(r"0 upgraded, 7 newly installed, 0 to remove and [0-9]+ not upgraded\.")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def stamp(info):
    return info.st_dev, info.st_ino, info.st_mode, info.st_size, info.st_mtime_ns, info.st_ctime_ns


def read_bounded(path, limit):
    before = path.lstat()
    require(stat.S_ISREG(before.st_mode) and before.st_nlink == 1 and 0 < before.st_size <= limit,
            "unexpected fixture file shape")
    with path.open("rb") as stream:
        opened = stamp(os.fstat(stream.fileno()))
        # Windows can supply different creation-time values for lstat and fstat.
        expected = stamp(before)
        require(opened == expected or os.name == "nt" and opened[:-1] == expected[:-1],
                "fixture file changed before reading")
        raw = stream.read(limit + 1)
        require(stamp(os.fstat(stream.fileno())) == opened, "fixture file changed during reading")
    require(stamp(path.lstat()) == stamp(before) and len(raw) == before.st_size, "fixture file changed after reading")
    return raw


def trusted_path(path, kind, *, scratch=False):
    info = None
    for component in (*reversed(path.parents), path):
        info = component.lstat()
        sticky = scratch and component == SCRATCH and info.st_mode & stat.S_ISVTX
        require((kind if component == path else stat.S_ISDIR)(info.st_mode) and info.st_uid == 0 and
                (sticky or not info.st_mode & 0o022), "unsafe installed fixture path")
    return info


def package_row(name, version, arch, pool, pocket, size, sha):
    basename = f"{name}_{version}_{arch}.deb"
    require(type(size) is int and 0 < size <= MAX_DEB and SHA.fullmatch(sha), "unexpected pinned package metadata")
    return {"package": name, "version": version, "architecture": arch, "basename": basename,
            "path": f"pool/main/{pool}/{basename}", "pocket": pocket, "size": size, "sha256": sha}


def extra_rows(arch):
    return {
        name: package_row(name, version, "all" if name == "python3-sortedcontainers" else arch, pool, pocket, *pin)
        for (name, (version, pool, pocket)), pin in zip(EXTRA_IDENTITIES.items(), (*EXTRA_PINS[arch], EXTRA_PINS["all"]))
    }


def pinned_rows(raw, arch, daemon_sha):
    require(digest(raw) == STOCK_PINS[arch], "stock receipt SHA256 differs")
    receipt = json.loads(raw)
    require((receipt["format"], receipt["scope"], receipt["snapshot"], receipt["architecture"],
             receipt["daemon_input_manifest_sha256"]) ==
            (1, "signed-noble-stock-apt-inputs-only", SNAPSHOT, arch, daemon_sha), "stock receipt identity differs")
    candidate = receipt["slots"]["candidate"]
    require((candidate["version"], candidate["pocket"], candidate["signer"]) == (TARGET, "noble-updates", SIGNER) and
            set(candidate["packages"]) == set(OVS), "stock candidate tuple differs")
    rows = {}
    for name, signed in candidate["packages"].items():
        item = package_row(name, TARGET, arch, "o/openvswitch", "noble-updates", signed["Size"], signed["SHA256"])
        require((signed["Package"], signed["Version"], signed["Architecture"], signed["Filename"]) ==
                (name, TARGET, arch, item["path"]) and signed["control_and_payload_sha256_verified"] is True,
                "stock candidate package identity differs")
        rows[name] = item
    return {**rows, **extra_rows(arch)}


def signed_bytes(path, row):
    raw = read_bounded(path, row["size"])
    require(len(raw) == row["size"] and digest(raw) == row["sha256"], "signed fixture DEB bytes differ")
    return raw


def fixture_sources(staged, rows):
    sources = {}
    for name, row in rows.items():
        if name in OVS:
            source = staged / (name + ".deb")
        elif name == "python3-sortedcontainers":
            source = staged / row["basename"]
        else:
            source = staged.parent.parent / "libraries" / (name + ".deb")
        sources[name] = source
    return sources


def add_inputs(work, arch, signed, daemon_sha, layout, inputs):
    """Add the exact candidate-only dependencies to the existing read-only QEMU medium."""
    from ubuntu_qemu_pilot import ARCHIVE, fetch

    require(ARCHIVE == f"https://snapshot.ubuntu.com/ubuntu/{SNAPSHOT}" and
            digest(read_bounded(signed / "manifest.json", MAX_OUTPUT)) == daemon_sha,
            "reviewed archive or daemon manifest differs")
    receipt = signed / STOCK_RECEIPT
    rows = pinned_rows(read_bounded(receipt, MAX_OUTPUT), arch, daemon_sha)
    destinations = fixture_sources(Path("artifacts/signed/candidate"), rows)
    for name, row in rows.items():
        destination = destinations[name]
        if name == "python3-openvswitch":
            source = signed / "candidate" / destination.name
        elif name == "python3-sortedcontainers":
            source = work / destination.name
            fetch(f"{ARCHIVE}/{row['path']}", source, row["size"])
        else:
            key = "candidate-" + name if name in OVS else name
            source, existing_sha = inputs[key]
            require(existing_sha == row["sha256"] and layout[key][0] == destination.as_posix(),
                    "daemon rehearsal input differs from the candidate fixture")
            signed_bytes(source, row)
            continue
        signed_bytes(source, row)
        layout[destination.name] = (destination.as_posix(), row["size"])
        inputs[destination.name] = (source, row["sha256"])
    layout[STOCK_RECEIPT] = (f"artifacts/signed/candidate/{STOCK_RECEIPT}", MAX_OUTPUT)
    inputs[STOCK_RECEIPT] = (receipt, STOCK_PINS[arch])
    script = Path(__file__)
    layout[script.name] = (f"launcher/tests/packaging/{script.name}", MAX_OUTPUT)
    inputs[script.name] = (script, digest(read_bounded(script, MAX_OUTPUT)))


def parse_status(raw, arch, names):
    require(0 < len(raw) <= MAX_STATUS and b"\x00" not in raw, "unexpected dpkg status bytes")
    seen, installed = set(), set()
    for stanza in raw.decode("utf-8").strip("\n").split("\n\n"):
        fields = {}
        for line in stanza.splitlines():
            if line.startswith((" ", "\t")):
                require(bool(fields), "invalid dpkg metadata continuation")
                continue
            key, separator, value = line.partition(":")
            require(separator and re.fullmatch(r"[A-Za-z0-9-]+", key) and key not in fields and
                    (not value or value.startswith(" ")), "invalid dpkg metadata field")
            fields[key] = value.removeprefix(" ")
        name, package_arch = fields.get("Package", ""), fields.get("Architecture", "")
        state = fields.get("Status", "").split()
        require(re.fullmatch(NAME, name) and package_arch in ("all", arch) and
                (name, package_arch) not in seen and len(state) == 3 and state[1] == "ok",
                "unexpected or unhealthy native dpkg status")
        require(name not in names, "setup target already has a dpkg row")
        seen.add((name, package_arch))
        if state[2] == "installed":
            require(state[0] in ("install", "hold") and re.fullmatch(VERSION, fields.get("Version", "")),
                    "invalid installed dpkg package")
            installed.add(name)
        else:
            require(state[0] in ("deinstall", "purge", "unknown") and
                    state[2] in ("config-files", "not-installed"), "dpkg has unsettled package state")
    require(PREREQUISITES <= installed, "reviewed stock image prerequisites absent")


def parse_plan(raw, arch, rows, paths):
    require(0 < len(raw) <= MAX_OUTPUT and b"\x00" not in raw, "unexpected APT output bytes")
    listed, suggestions, noted, installed, configured = set(), set(), set(), set(), set()
    names = set(rows)
    require(names == set(paths) and len(names) == 7, "unexpected reviewed APT plan input set")
    section, summary = None, False
    seen_headings = set()
    actions = []
    for line in raw.decode("utf-8").splitlines():
        if not line:
            continue
        if line in ("Reading package lists...", "Building dependency tree...", "Reading state information...",
                    "Suggested packages:", "The following NEW packages will be installed:"):
            require(line not in seen_headings and not summary, "unexpected APT heading")
            seen_headings.add(line)
            section = {"Suggested packages:": suggestions,
                       "The following NEW packages will be installed:": listed}.get(line)
            continue
        if section is not None and line.startswith("  "):
            allowed = names if section is listed else SUGGESTS
            entries = line.split()
            require(entries and len(entries) == len(set(entries)) and
                    set(entries) <= allowed - section, "unexpected APT summary package")
            section.update(entries)
            continue
        section = None
        if SUMMARY.fullmatch(line):
            require(not summary and listed == names, "APT summary differs")
            summary = True
            continue
        if line.startswith("Note, selecting ") and not summary:
            matches = [name for name in names if line == f"Note, selecting '{name}' instead of '{paths[name]}'"]
            require(len(matches) == 1 and matches[0] not in noted, "APT selected an unexpected local file")
            noted.add(matches[0])
            continue
        match = ACTION.fullmatch(line)
        require(summary and match is not None, "unexpected APT action or diagnostics")
        action, name, qualifier, version, displayed_arch = match.groups()
        require(name in names and (qualifier in (None, arch)) and version == rows[name]["version"],
                "unexpected APT package or version")
        expected_arch = rows[name]["architecture"]
        require(displayed_arch in (expected_arch, arch) if expected_arch == "all" else displayed_arch == expected_arch,
                "unexpected APT operation architecture")
        if action == "Inst":
            require(name not in installed, "duplicate APT install")
            installed.add(name)
        else:
            require(name in installed and name not in configured, "unexpected APT configuration")
            configured.add(name)
        actions.append({"action": action, "package": name, "architecture": expected_arch, "version": version})
    require(summary and installed == configured == names and len(actions) == 14, "incomplete seven-package APT plan")
    return actions


def current_boot():
    raw = BOOT.read_text(encoding="ascii")
    require(len(raw) == 37 and raw[-1] == "\n" and uuid.UUID(raw[:-1]).int and str(uuid.UUID(raw[:-1])) == raw[:-1],
            "invalid guest boot UUID")
    return raw[:-1]


def guest_command(args, **kwargs):
    return subprocess.run(args, env=ENV, timeout=10, check=True, capture_output=True, **kwargs)


def guard_probe(arch, boot):
    require(sys.platform == "linux" and os.getuid() == os.geteuid() > 0 and os.geteuid() == 65534 and
            os.environ.get(OPT_IN) == "1" and os.uname().machine == MACHINE[arch] and current_boot() == boot,
            "unexpected unprivileged guest identity")
    os_release = Path("/usr/lib/os-release")
    trusted_path(os_release, stat.S_ISREG)
    distro = os_release.read_text(encoding="utf-8").splitlines()
    require("ID=ubuntu" in distro and 'VERSION_ID="24.04"' in distro, "Ubuntu Noble guest required")
    for command in (APT, "/usr/bin/dpkg", "/usr/bin/systemd-detect-virt"):
        attrs = trusted_path(Path(command), stat.S_ISREG)
        require(attrs.st_mode & 0o111 and not attrs.st_mode & 0o6000, "untrusted guest executable")
    virt = guest_command(["/usr/bin/systemd-detect-virt", "--vm"])
    dpkg = guest_command(["/usr/bin/dpkg", "--print-architecture"])
    require(not virt.stderr and virt.stdout in (b"kvm\n", b"qemu\n") and not dpkg.stderr and
            dpkg.stdout == f"{arch}\n".encode(), "unexpected native guest architecture")
    trusted_path(SCRATCH, stat.S_ISDIR, scratch=True)
    return virt.stdout.decode("ascii").strip()


def readonly_mount(mountinfo):
    require(0 < len(mountinfo) <= (256 << 10) and b"\x00" not in mountinfo, "invalid mount evidence")
    matches = []
    for line in mountinfo.splitlines():
        fields = line.split()
        if len(fields) > 9 and fields[4] == MOUNT.as_posix().encode("ascii") and b"-" in fields[6:]:
            index = fields.index(b"-", 6)
            matches.append((set(fields[5].split(b",")), fields[index+1:index+3]))
    return (len(matches) == 1 and {b"ro", b"nosuid", b"nodev", b"noexec"} <= matches[0][0] and
            b"rw" not in matches[0][0] and matches[0][1] == [b"tmpfs", b"noble-apt-inputs"])


def mounted_state(names):
    root = trusted_path(MOUNT, stat.S_ISDIR)
    with Path("/proc/self/mountinfo").open("rb") as source:
        witness = source.read((256 << 10) + 1)
    require(os.statvfs(MOUNT).f_flag & os.ST_RDONLY and readonly_mount(witness),
            "read-only qualification mount required")
    require(set(path.name for path in MOUNT.iterdir()) == set(names), "unexpected mounted input")
    records = {}
    for name in names:
        observed = trusted_path(MOUNT / name, stat.S_ISREG)
        require(observed.st_dev == root.st_dev and observed.st_nlink == 1 and
                0 < observed.st_size <= MAX_DEB, "unexpected fixture archive member")
        records[name] = stamp(observed)
    return stamp(root), records


def read_status():
    first = stamp(trusted_path(STATUS, stat.S_ISREG))
    raw = read_bounded(STATUS, MAX_STATUS)
    require(stamp(trusted_path(STATUS, stat.S_ISREG)) == first, "native dpkg status changed during capture")
    return first, raw


def simulate(work, arch, rows, status, *, parser=parse_plan, allow_downgrade=False):
    import resource

    for directory in ("config", "sources", "preferences", "cache", "cache/archives", "lists", "log", "packages"):
        (work / directory).mkdir()
    files = {}
    for name, row in rows.items():
        filename = row["basename"]
        content = signed_bytes(MOUNT / filename, row)
        path = work / "packages" / filename
        path.write_bytes(content)
        (work / "cache/archives" / filename).write_bytes(content)
        files[name] = path
    shadow = work / "dpkg-status"
    shadow.write_bytes(status)
    config = work / "simulation.conf"
    config.write_text(f'Dir::Etc::parts "{work / "config"}";\nDir::Etc::main "/dev/null";\n', encoding="utf-8")
    options = {
        "APT::Architecture": arch, "APT::Architectures::": arch, "APT::Get::Show-User-Simulation-Note": "false",
        "Dir::State": work, "Dir::State::status": shadow, "Dir::State::extended_states": work / "extended_states",
        "Dir::State::lists": work / "lists", "Dir::Cache": work / "cache", "Dir::Log": work / "log",
        "Dir::Cache::archives": work / "cache/archives", "Dir::Cache::pkgcache": "", "Dir::Cache::srcpkgcache": "",
        "Dir::Etc::sourcelist": "/dev/null", "Dir::Etc::sourceparts": work / "sources",
        "Dir::Etc::preferences": "/dev/null", "Dir::Etc::preferencesparts": work / "preferences",
        "Dir::Etc::netrc": "/dev/null", "Dir::Etc::netrcparts": work / "config",
    }
    args = [APT, "--simulate", "--assume-no", "--no-download", "--no-remove",
            "--no-install-recommends", "--no-install-suggests"]
    if allow_downgrade:
        args.append("--allow-downgrades")
    for name, value in options.items():
        args.extend(("-o", f"{name}={value}"))
    args.extend(("install", *files.values()))
    env = {**ENV, "HOME": str(work), "TMPDIR": str(work), "APT_CONFIG": str(config)}
    version = subprocess.run([APT, "--version"], cwd=work, env=env, stdin=subprocess.DEVNULL,
                             capture_output=True, check=True, timeout=5)
    require(not version.stderr and 0 < len(version.stdout) <= (8 << 10), "unexpected native APT identity size")
    apt = version.stdout.decode("ascii").splitlines()[0]
    require(re.fullmatch(rf"apt {VERSION} \({arch}\)", apt), "unexpected native APT identity")

    def bound_plan():
        resource.setrlimit(resource.RLIMIT_FSIZE, (MAX_OUTPUT + 1, MAX_OUTPUT + 1))

    with tempfile.TemporaryFile(dir=work) as stdout, tempfile.TemporaryFile(dir=work) as stderr:
        result = subprocess.run(args, cwd=work, env=env, stdin=subprocess.DEVNULL, stdout=stdout, stderr=stderr,
                                timeout=40, preexec_fn=bound_plan)
        stdout.seek(0)
        stderr.seek(0)
        raw = stdout.read(MAX_OUTPUT + 1)
        require(result.returncode == 0 and not stderr.read(1), "native APT refused the isolated setup plan")
    actions = parser(raw, arch, rows, files)
    require(read_bounded(shadow, MAX_STATUS) == status, "APT simulation changed the copied dpkg status")
    return apt, digest(raw), actions


def probe(arch, boot, daemon_sha):
    virt = guard_probe(arch, boot)
    trusted_path(MOUNT / STOCK_RECEIPT, stat.S_ISREG)
    rows = pinned_rows(read_bounded(MOUNT / STOCK_RECEIPT, MAX_OUTPUT), arch, daemon_sha)
    names = (STOCK_RECEIPT, *(row["basename"] for row in rows.values()))
    mounted = mounted_state(names)
    status_stamp, raw = read_status()
    parse_status(raw, arch, set(rows))
    with tempfile.TemporaryDirectory(dir=SCRATCH, prefix="noble-stock-apt-plan-") as directory:
        apt, plan_sha, actions = simulate(Path(directory), arch, rows, raw)
    after_stamp, after = read_status()
    require(current_boot() == boot and mounted_state(names) == mounted and
            (status_stamp, raw) == (after_stamp, after), "native guest boot, mounted input or dpkg status changed")
    return {"scope": SCOPE, "architecture": arch, "boot_id": boot, "hypervisor": virt, "snapshot": SNAPSHOT,
            "daemon_manifest_sha256": daemon_sha, "stock_receipt_sha256": STOCK_PINS[arch],
            "dpkg_status_sha256": digest(raw), "dpkg_status_after_sha256": digest(after),
            "simulated_only": True, "apt": apt, "native_plan_output_sha256": plan_sha,
            "actions_sha256": digest(json.dumps(actions, separators=(",", ":"), sort_keys=True).encode()),
            "actions": actions, "inputs": [{"package": name, "sha256": row["sha256"], "pocket": row["pocket"]}
                       for name, row in sorted(rows.items())]}


def publish_and_probe(staged, arch, boot, daemon_sha):
    """Run under the authenticated guest's private network and mount namespaces."""
    require(os.geteuid() == 0 and current_boot() == boot and
            not os.path.samefile("/proc/self/ns/mnt", "/proc/1/ns/mnt") and
            not os.path.samefile("/proc/self/ns/net", "/proc/1/ns/net"), "private guest namespaces required")
    receipt = read_bounded(staged / STOCK_RECEIPT, MAX_OUTPUT)
    rows = pinned_rows(receipt, arch, daemon_sha)
    trusted_path(MOUNT.parent, stat.S_ISDIR)
    MOUNT.mkdir(mode=0o755)
    try:
        guest_command(["/usr/bin/mount", "-t", "tmpfs", "-o", "size=16m,mode=0755,nosuid,nodev,noexec",
                       "noble-apt-inputs", str(MOUNT)])
        try:
            archives = {STOCK_RECEIPT: receipt}
            for name, source in fixture_sources(staged, rows).items():
                row = rows[name]
                archives[row["basename"]] = signed_bytes(source, row)
            for name, content in archives.items():
                destination = MOUNT / name
                with destination.open("xb") as stream:
                    stream.write(content)
                destination.chmod(0o444)
            guest_command(["/usr/bin/mount", "-o", "remount,ro,nosuid,nodev,noexec", str(MOUNT)])
            script = read_bounded(Path(__file__), MAX_OUTPUT)
            command = ["/usr/bin/setpriv", "--reuid=65534", "--regid=65534", "--clear-groups",
                       "--bounding-set=-all", "--inh-caps=-all", "--ambient-caps=-all", "--no-new-privs",
                       "/usr/bin/python3", "-I", "-B", "-", arch, boot, daemon_sha]
            child = subprocess.run(command, env={**ENV, OPT_IN: "1"}, input=script, cwd="/", timeout=60,
                                   check=True, capture_output=True)
            require(not child.stderr and 0 < len(child.stdout) <= MAX_OUTPUT and
                    current_boot() == boot, "unexpected unprivileged guest witness")
            return json.loads(child.stdout)
        finally:
            guest_command(["/usr/bin/umount", str(MOUNT)])
    finally:
        MOUNT.rmdir()


if __name__ == "__main__":
    if len(sys.argv) != 4:
        sys.exit("Noble APT setup plan is a guarded guest action")
    try:
        print(json.dumps(probe(*sys.argv[1:]), sort_keys=True))
    except (KeyError, OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(f"Noble APT setup preflight unavailable: {error}")
