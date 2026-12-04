"""Forward installed stock Noble transition inside the disposable native QEMU harness."""

import argparse
from contextlib import contextmanager
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import stat
import subprocess
import sys
import tempfile
from types import SimpleNamespace

import noble_apt_candidate as apt
import noble_ovs_boot_rehearsal as boot
import noble_ovs_daemon_rehearsal as daemon
import noble_stock_candidate_install as install
import noble_stock_transition_admission as admission
import noble_stock_transition_planner as planner
import qemu_lifecycle as qemu
import qemu_readonly_inputs as media
import ubuntu_qemu_pilot as noble
from noble_ovs_conversion_rehearsal import (
    MAX_DB, MAX_MEMBER, json_bytes, read_regular, recover_sealed, run_tool, schema_identity,
    stage_inputs, stage_tool_libraries, transaction, write_new,
)
from noble_ovs_transition_inputs import NATIVE_MACHINE, require_native_host


SCOPE = "isolated-native-noble-stock-forward-transition"
OPT_IN = "OVS_WEBUI_CI_NOBLE_STOCK_TRANSITION"
ROOT = boot.ROOT
STATE = ROOT / "sx"
LABEL = ROOT / "stock-transition-admission.json"
RECEIPT = ROOT / "artifacts/signed/candidate" / apt.STOCK_RECEIPT
MANIFEST = ROOT / "artifacts/signed/manifest.json"
TIMER_UNITS = ("apt-daily.timer", "apt-daily-upgrade.timer")
JOBS = ("apt-daily.service", "apt-daily-upgrade.service")
UNITS = (*planner.SERVICE_UNITS, *TIMER_UNITS, *JOBS)
UNIT_ROOT = Path("/etc/systemd/system")
SYSTEMCTL = "/usr/bin/systemctl"
FIXTURE_SCRIPTS = ("noble_stock_candidate_install.py", "noble_stock_transition_admission.py",
                   "noble_stock_transition_planner.py", "noble_stock_transition.py")
REVERSE_PHASES = ("plan-rollback", "rollback")
GUARDED_PHASES = ("plan-prior", "install-prior", "plan-upgrade", "upgrade", "verify-reboot", *REVERSE_PHASES,
                  "verify-writer-fence", "admit-async-upgrade", "observe-async-upgrade")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def progress(label):
    print("package fixture stage: " + label, file=sys.stderr, flush=True)


def archive_paths(mode, rows):
    if mode == "upgrade":
        return apt.fixture_sources(RECEIPT.parent, rows)
    return {name: (RECEIPT.parent.parent / "prior" / (name + ".deb")) if name in apt.OVS else
            apt.fixture_sources(RECEIPT.parent, {name: row})[name] for name, row in rows.items()}


def signed_rows(identity, mode):
    arch, daemon_sha = identity["architecture"], identity["input_manifest_sha256"]
    return planner.role_rows(apt.read_bounded(RECEIPT, apt.MAX_OUTPUT), arch, daemon_sha, mode)


def guard(nonce, identity):
    boot.in_guest(RECEIPT.parent, nonce, identity)
    require(not os.path.samefile("/proc/self/ns/mnt", "/proc/1/ns/mnt"), "stock transition requires private mount namespace")
    attr = LABEL.lstat()
    require(stat.S_ISREG(attr.st_mode) and attr.st_uid == 0 and not attr.st_mode & 0o077, "stock transition marker is not private")
    label = boot.load_json(read_regular(LABEL, 1024))
    expected = dict(identity)
    expected.pop("boot_id")
    require(label == {"scope": SCOPE, "nonce": nonce, **expected}, "stock transition overlay purpose differs")
    require(apt.current_boot() == identity["boot_id"], "stock transition boot changed")


@contextmanager
def readonly_assets(identity, mode):
    rows = signed_rows(identity, mode)
    sources = archive_paths(mode, rows)
    assets = {row["basename"]: apt.signed_bytes(sources[name], row) for name, row in rows.items()}
    assets[apt.STOCK_RECEIPT] = apt.read_bounded(RECEIPT, apt.MAX_OUTPUT)
    for path in (Path(apt.__file__), Path(planner.__file__)):
        assets[path.name] = apt.read_bounded(path, apt.MAX_OUTPUT)
    require(sum(map(len, assets.values())) < 16 << 20, "stock transition media exceeds guest mount bound")
    mount = apt.MOUNT
    apt.trusted_path(mount.parent, stat.S_ISDIR)
    mount.mkdir(mode=0o755)
    try:
        apt.guest_command(["/usr/bin/mount", "-t", "tmpfs", "-o", "size=16m,mode=0755,nosuid,nodev,noexec",
                           "noble-apt-inputs", str(mount)])
        try:
            for basename, raw in assets.items():
                write_new(mount / basename, raw, 0o444)
            apt.guest_command(["/usr/bin/mount", "-o", "remount,ro,nosuid,nodev,noexec", str(mount)])
            apt.mounted_state(assets)
            yield rows, mount / Path(planner.__file__).name
        finally:
            apt.guest_command(["/usr/bin/umount", str(mount)])
    finally:
        mount.rmdir()


def simulate_guest(identity, mode):
    with readonly_assets(identity, mode) as (rows, script):
        command = ["/usr/bin/setpriv", "--reuid=65534", "--regid=65534", "--clear-groups",
                   "--bounding-set=-all", "--inh-caps=-all", "--ambient-caps=-all", "--no-new-privs",
                   "/usr/bin/python3", "-E", "-s", "-B", str(script), identity["architecture"], mode,
                   identity["boot_id"], identity["overlay_sha256"], identity["input_manifest_sha256"]]
        result = subprocess.run(command, env={**apt.ENV, apt.OPT_IN: "1"}, cwd="/", timeout=65, check=True,
                                capture_output=True, stdin=subprocess.DEVNULL)
        require(not result.stderr and 0 < len(result.stdout) <= apt.MAX_OUTPUT, "unprivileged native APT plan refused")
        report = boot.load_json(result.stdout)
        check_plan(report, identity, rows, mode)
        return report


def check_plan(plan, identity, rows, mode):
    arch = identity["architecture"]
    require((plan["scope"], plan["architecture"], plan["direction"], plan["snapshot"], plan["boot_id"],
             plan["overlay_sha256"], plan["daemon_manifest_sha256"], plan["stock_receipt_sha256"]) ==
            (planner.PLAN_SCOPE, arch, mode, apt.SNAPSHOT, identity["boot_id"], identity["overlay_sha256"],
             identity["input_manifest_sha256"], apt.STOCK_PINS[arch]), "APT plan is not bound to signed guest identity")
    require(plan["input_sha256"] == {name: row["sha256"] for name, row in rows.items()} and
            plan["apt"] == f"apt 2.8.3 ({arch})" and
            all(apt.SHA.fullmatch(plan[key]) for key in ("dpkg_status_sha256", "native_output_sha256")) and
            plan["actions_sha256"] == apt.digest(admission.canonical(plan["actions"])), "APT evidence or signed inputs differ")
    expected = dict.fromkeys(rows, "Inst")
    order = []
    require(len(plan["actions"]) == 2 * len(rows), "APT plan contains incomplete actions")
    for event in plan["actions"]:
        name, action = event["package"], event["action"]
        require(name in rows and action == expected[name] and event == {
            "action": action, "package": name, "architecture": rows[name]["architecture"], "version": rows[name]["version"],
        }, "APT plan contains an unapproved package transition")
        expected[name] = "Conf" if action == "Inst" else "done"
        if action == "Inst":
            order.append(name)
    require(set(expected.values()) == {"done"}, "APT plan omits a package")
    return order


def no_jobs(work):
    active = install.command([SYSTEMCTL, "--system", "list-jobs", "--no-legend", "--plain"], work)
    for line in active.decode("ascii").splitlines():
        fields = line.split()
        require(not fields or len(fields) >= 2 and fields[1] not in UNITS, "guest package or OVS unit job is active")


def fence_status(work):
    no_jobs(work)
    policy = apt.trusted_path(install.POLICY, stat.S_ISREG)
    require(policy.st_mode & 0o777 == 0o755 and apt.read_bounded(install.POLICY, 128) == install.POLICY_BYTES,
            "guest autostart policy changed")
    for unit in UNITS:
        link = UNIT_ROOT / unit
        meta = link.lstat()
        require(stat.S_ISLNK(meta.st_mode) and meta.st_uid == 0 and os.readlink(link) == "/dev/null",
                "persistent stock unit mask changed")
        observed = install.command([SYSTEMCTL, "--system", "show", "--property=LoadState,ActiveState", unit], work)
        require(set(observed.decode("ascii").splitlines()) == {"LoadState=masked", "ActiveState=inactive"},
                "vendor OVS or package maintenance escaped the persistent mask")
    require(not os.path.lexists("/run/openvswitch/db.sock"), "native service database peer exists")
    return sorted(UNITS)


def create_fences(work):
    install.pristine_service_paths()
    apt.trusted_path(UNIT_ROOT, stat.S_ISDIR)
    require(all(not os.path.lexists(UNIT_ROOT / unit) for unit in UNITS), "pre-existing persistent stock unit override")
    no_jobs(work)
    for unit in JOBS:
        status = install.command([SYSTEMCTL, "--system", "show", "--property=ActiveState", unit], work)
        require(status == b"ActiveState=inactive\n", "package maintenance process is already active")
    install.command([SYSTEMCTL, "--system", "stop", *TIMER_UNITS], work)
    no_jobs(work)
    write_new(install.POLICY, install.POLICY_BYTES, 0o755)
    for unit in UNITS:
        (UNIT_ROOT / unit).symlink_to("/dev/null")
    install.command([SYSTEMCTL, "--system", "daemon-reload"], work)
    return fence_status(work)


def confirm_closed_native_db():
    link = Path("/etc/openvswitch/conf.db")
    require(link.is_symlink() and os.readlink(link) == "/var/lib/openvswitch/conf.db" and not link.exists()
            and not os.path.lexists("/run/openvswitch/db.sock"), "canonical stock OVSDB path unexpectedly used")


def dispatch(work, identity, mode, approved, *, fresh=False, before_effect=None):
    rows = signed_rows(identity, mode)
    fresh_plan = simulate_guest(identity, mode)
    order = check_plan(fresh_plan, identity, rows, mode)
    require(set(approved) == {"dpkg_status_sha256", "actions_sha256"} and all(
        approved[key] == fresh_plan[key] for key in approved), "live APT plan or dpkg state changed since host approval")
    stamp, before = apt.read_status()
    require(apt.digest(before) == fresh_plan["dpkg_status_sha256"], "live dpkg state changed after planning")
    if fresh:
        apt.parse_status(before, identity["architecture"], set(rows))
    else:
        order = admission.admitted_actions(identity=admission_identity(identity), direction=mode, status=before,
                                           plan=fresh_plan, expected_actions_sha256=approved["actions_sha256"])
    require(not install.command(["/usr/bin/dpkg", "--audit"], work), "dpkg has unfinished package state")
    paths = {}
    for name, source in archive_paths(mode, rows).items():
        row = rows[name]
        path = work / row["basename"]
        write_new(path, apt.signed_bytes(source, row), 0o400)
        paths[name] = path
    if fresh:
        create_fences(work)
    fence_status(work)
    for name, path in paths.items():
        apt.signed_bytes(path, rows[name])
    require(apt.current_boot() == identity["boot_id"] and apt.read_status() == (stamp, before),
            "source dpkg bytes or boot changed immediately before native dispatch")
    if before_effect is not None:
        before_effect(fresh_plan)
        require(apt.current_boot() == identity["boot_id"] and apt.read_status() == (stamp, before),
                "source dpkg bytes or boot changed after dispatch checkpoint")
    if mode != "rollback":
        progress("stock-forward-dpkg-dispatch-admitted")
    flags = ["--force-downgrade"] if mode == "rollback" else []
    install.command(["/usr/bin/dpkg", *flags, "--install", "--", *[str(paths[name]) for name in order]], work, timeout=180)
    after_stamp, after = apt.read_status()
    arch = identity["architecture"]
    if fresh:
        install.require_exact_additions(install.inventory(before, arch), install.inventory(after, arch), rows)
    else:
        admission.verify_dpkg_delta(before, after, arch=arch, direction=mode)
    install.dpkg_identity(work, rows)
    fence_status(work)
    confirm_closed_native_db()
    require(apt.read_status() == (after_stamp, after), "dpkg is unstable after stock change")
    return {"before_status_sha256": apt.digest(before), "after_status_sha256": apt.digest(after),
            "actions_sha256": approved["actions_sha256"], "archive_sha256s": fresh_plan["input_sha256"],
            "order": list(order), "execution": "local-dpkg-under-admitted-apt-plan"}


def admission_identity(identity):
    return admission.GuestIdentity(identity["architecture"], identity["machine_id"],
                                      identity["overlay_sha256"], identity["boot_id"])


def observed_db(path):
    before = path.lstat()
    require(stat.S_ISREG(before.st_mode) and before.st_uid == before.st_gid == 0 and
            before.st_nlink == 1 and not before.st_mode & 0o022, "database observation is outside the private fixture")
    raw = apt.read_bounded(path, MAX_DB)
    require(apt.stamp(path.lstat()) == apt.stamp(before), "fixed database changed during observation")
    return {"inode": before.st_ino, "mode": before.st_mode, "uid": before.st_uid, "gid": before.st_gid,
            "links": before.st_nlink, "size": len(raw), "ctime_ns": before.st_ctime_ns, "mtime_ns": before.st_mtime_ns,
            "sha256": apt.digest(raw)}


def installed_slot(identity, role, work):
    arch = identity["architecture"]
    raw = read_regular(MANIFEST, apt.MAX_OUTPUT)
    require(apt.digest(raw) == identity["input_manifest_sha256"], "signed installed tool manifest changed")
    manifest = boot.load_json(raw)
    require((manifest["architecture"], manifest["snapshot"]) == (arch, apt.SNAPSHOT), "installed tool input differs")
    source = manifest["slots"][role]["packages"]
    runtime = {}
    for name, (pathname, package) in install.EXECUTABLES.items():
        path = Path(pathname)
        install.owner(work, path, package, arch)
        expected = source[package]["payload"]["bin/" + name]
        raw = apt.read_bounded(path, MAX_MEMBER)
        require((len(raw), apt.digest(raw)) == (expected["size"], expected["sha256"]),
                "native installed OVS executable differs from signed archive")
        runtime[name] = {"path": path, "sha256": expected["sha256"]}
    require(Path("/usr/sbin/ovs-vswitchd").resolve(strict=True) == runtime["ovs-vswitchd"]["path"],
            "native ovs-vswitchd alternatives target differs")
    schema = install.SCHEMA
    install.owner(work, schema, "openvswitch-switch", arch)
    info = schema_identity(read_regular(schema, MAX_MEMBER), role)
    binary_version = "3.3.0" if role == "prior" else "3.3.9"
    for name in daemon.DAEMON_NAMES:
        lines = daemon.native_command(work, work, runtime, name, "--version").splitlines()
        require(lines and lines[0] == f"{name} (Open vSwitch) {binary_version}", "installed OVS daemon version differs")
    return {"tool": runtime["ovsdb-tool"]["path"], "runtime": runtime, "identity": info, "schema": schema}


def seal_prior(identity, dispatch_report):
    db_path = STATE / "prior.db"
    seal = STATE / "seal"
    slot = installed_slot(identity, "prior", STATE)
    marker = secrets.token_hex(16)
    run_tool(STATE, slot["tool"], "create", db_path, slot["schema"])
    phase = daemon.observe_pair(STATE, slot, db_path, "prior", marker, seed=True, prefix_capacity=3)
    daemon.database_schema(STATE, slot, db_path)
    before = observed_db(db_path)
    durable = {"database_sha256": before["sha256"], "schema_sha256": slot["identity"]["sha256"], "marker": marker}
    seal.mkdir(mode=0o700)
    write_new(seal / "old.db", apt.read_bounded(db_path, MAX_DB), 0o400)
    write_new(seal / "schema", read_regular(slot["schema"], MAX_MEMBER), 0o400)
    write_new(seal / "manifest.json", json_bytes(durable), 0o400)
    saved = observed_db(seal / "old.db")
    require(saved["inode"] != before["inode"] and saved["sha256"] == before["sha256"] and
            observed_db(db_path) == before, "prior seal is not an independent exact database file")
    evidence = {"identity": identity, "seal": durable, "sealed_stamp": saved, "source_stamp": before,
                "dpkg_status_sha256": dispatch_report["after_status_sha256"], "phase": phase}
    raw = json_bytes(evidence)
    write_new(STATE / "prior.json", raw, 0o400)
    for path in (seal / "old.db", seal / "schema", seal / "manifest.json", STATE / "prior.json", seal, STATE, ROOT):
        boot.fsync_path(path)
    progress("stock-forward-prior-sealed")
    return {"prior_witness_sha256": apt.digest(raw), "prior_database_sha256": durable["database_sha256"],
            "dpkg_status_sha256": evidence["dpkg_status_sha256"], "runtime": boot.public_phase(identity["boot_id"], phase),
            "transaction": dispatch_report}


def read_prior(identity, expected_witness, expected_bytes):
    raw = read_regular(STATE / "prior.json", apt.MAX_OUTPUT)
    require(apt.digest(raw) == expected_witness, "host-admitted prior witness changed")
    prior = boot.load_json(raw)
    initial = prior["identity"]
    require(all(identity[key] == initial[key] for key in identity if key != "boot_id") and
            prior["seal"]["database_sha256"] == expected_bytes, "prior witness belongs to a different stock overlay")
    require(observed_db(STATE / "seal/old.db") == prior["sealed_stamp"] and
            observed_db(STATE / "prior.db") == prior["source_stamp"],
            "sealed prior or original database drifted")
    return prior


def convert_candidate(identity, baseline, dispatch_report):
    prior = read_prior(identity, baseline["prior_witness_sha256"], baseline["prior_database_sha256"])
    target = STATE / "candidate.db"
    candidate = installed_slot(identity, "candidate", STATE)
    recover_sealed(STATE / "seal", prior["seal"], target)
    require(observed_db(target)["inode"] not in (prior["source_stamp"]["inode"], prior["sealed_stamp"]["inode"]),
            "candidate conversion file is not independent of the prior bytes")
    run_tool(STATE, candidate["tool"], "convert", target, candidate["schema"])
    daemon.database_schema(STATE, candidate, target)
    [flow] = prior["phase"]["rows"]["Flow_Table"]

    def invoke(*args):
        return run_tool(STATE, candidate["tool"], *args)

    result = transaction(invoke, "transact", target, [{
        "op": "update", "table": "Flow_Table", "where": [["_uuid", "==", flow["_uuid"]]],
        "row": {"prefixes": ["set", list(daemon.PREFIXES)]},
    }])
    require(result == [{"count": 1}], "candidate-only fourth prefix updates the wrong row")
    phase = daemon.observe_pair(STATE, candidate, target, "candidate", prior["seal"]["marker"], prefix_capacity=4)
    require({key: value for key, value in prior["phase"]["rows"].items() if key != "Flow_Table"} ==
            {key: value for key, value in phase["rows"].items() if key != "Flow_Table"} and
            [item["_uuid"] for item in phase["rows"]["Flow_Table"]] == [flow["_uuid"]],
            "candidate conversion changed prior row identities or base rows")
    candidate_stamp = observed_db(target)
    require(candidate_stamp["sha256"] != baseline["prior_database_sha256"] and
            apt.digest(apt.read_status()[1]) == dispatch_report["after_status_sha256"],
            "candidate database or installed status proof differs")
    read_prior(identity, baseline["prior_witness_sha256"], baseline["prior_database_sha256"])
    fence_status(STATE)
    confirm_closed_native_db()
    witness = {"identity": identity, "prior_witness_sha256": baseline["prior_witness_sha256"],
               "prior_database_sha256": baseline["prior_database_sha256"], "candidate_stamp": candidate_stamp,
               "candidate_status_sha256": dispatch_report["after_status_sha256"],
               "candidate_runtime": boot.public_phase(identity["boot_id"], phase)}
    raw = json_bytes(witness)
    write_new(STATE / "intent.json", raw, 0o400)
    for path in (target, STATE / "intent.json", STATE, ROOT):
        boot.fsync_path(path)
    progress("stock-forward-candidate-converted")
    return {"intent_sha256": apt.digest(raw), "prior_database_sha256": baseline["prior_database_sha256"],
            "candidate_database_sha256": candidate_stamp["sha256"], "candidate_runtime": witness["candidate_runtime"],
            "transaction": dispatch_report}


def verify_reboot(identity, pins):
    media.private_directory(STATE)
    require(set(pins) == {"intent_sha256", "prior_database_sha256"}, "unexpected post-reboot witness approval")
    raw = read_regular(STATE / "intent.json", apt.MAX_OUTPUT)
    require(apt.digest(raw) == pins["intent_sha256"], "transition intent changed across reboot")
    intent = boot.load_json(raw)
    boot.require_changed_boot(intent["identity"], identity)
    require(intent["prior_database_sha256"] == pins["prior_database_sha256"], "independent prior seal hash differs")
    masked = fence_status(STATE)
    confirm_closed_native_db()
    target = STATE / "candidate.db"
    require(observed_db(target) == intent["candidate_stamp"] and
            apt.digest(apt.read_status()[1]) == intent["candidate_status_sha256"], "closed candidate or installed dpkg drifted")
    prior = read_prior(identity, intent["prior_witness_sha256"], pins["prior_database_sha256"])
    staged = STATE / "sealed-check"
    staged.mkdir(mode=0o700)
    tool = stage_inputs(MANIFEST.parent, identity["input_manifest_sha256"], staged, identity["architecture"])["prior"]
    stage_tool_libraries(staged, identity["architecture"], source=ROOT / "artifacts/libraries")
    recovered = staged / "fresh-prior.db"
    recover_sealed(STATE / "seal", prior["seal"], recovered)
    daemon.database_schema(staged, tool, recovered)
    before = observed_db(STATE / "seal/old.db")
    fresh = observed_db(recovered)
    require(fresh["sha256"] == before["sha256"] == pins["prior_database_sha256"] and
            fresh["inode"] != before["inode"] and observed_db(target) == intent["candidate_stamp"] and
            apt.digest(apt.read_status()[1]) == intent["candidate_status_sha256"] and fence_status(STATE) == masked,
            "independent prior copy or fenced candidate changed during reboot verification")
    return {"boot_id": identity["boot_id"], "boot_id_before": intent["identity"]["boot_id"],
            "candidate_database_sha256": intent["candidate_stamp"]["sha256"],
            "candidate_status_sha256": intent["candidate_status_sha256"], "masked_inactive": masked,
            "fresh_prior_copy_sha256": fresh["sha256"], "prior_schema": tool["identity"]["version"],
            "installed_tuple": "candidate", "canonical_published": False}


def async_upgrade(phase, identity, args):
    import noble_stock_dispatch_recovery as journal

    media.private_directory(STATE)
    storage = STATE / "dispatch-recovery"
    fence_status(STATE)
    confirm_closed_native_db()
    stamp, live = apt.read_status()
    if phase == "admit-async-upgrade":
        require(set(args) == {"plan", "baseline"}, "unexpected async admission inputs")
        prior = read_prior(identity, args["baseline"]["prior_witness_sha256"], args["baseline"]["prior_database_sha256"])
        plan = simulate_guest(identity, "upgrade")
        candidate, previous = signed_rows(identity, "upgrade"), signed_rows(identity, "rollback")
        check_plan(plan, identity, candidate, "upgrade")
        require(prior["identity"] == identity and plan_pin(plan) == args["plan"] and
                apt.digest(live) == prior["dpkg_status_sha256"] and apt.read_status() == (stamp, live),
                "fresh async admission does not match the native baseline")
        for role, rows in (("upgrade", candidate), ("rollback", previous)):
            for name, path in archive_paths(role, rows).items():
                apt.signed_bytes(path, rows[name])
        package_sha = journal.archive_set(identity["architecture"], {"setup-prior": previous, "upgrade": candidate})
        approval = journal.prepare(storage, identity, args["plan"], args["baseline"], package_sha, live)
        return {"admission_sha256": approval, "archive_set_sha256": package_sha, "status": "prepared"}

    require(set(args) == {"admission_sha256"} and apt.SHA.fullmatch(args["admission_sha256"]),
            "unexpected async observation inputs")

    def verify_candidate(doc, candidate):
        raw = read_regular(STATE / "intent.json", apt.MAX_OUTPUT)
        intent = boot.load_json(raw)
        require(apt.digest(raw) == candidate["intent_sha256"] and intent["identity"] == doc["context"] and
                intent["candidate_runtime"] == candidate["candidate_runtime"] and
                intent["candidate_status_sha256"] == apt.digest(live) and
                candidate["candidate_database_sha256"] == intent["candidate_stamp"]["sha256"] and
                candidate["prior_database_sha256"] == doc["baseline"]["prior_database_sha256"] and
                candidate["transaction"]["archive_sha256s"] == {
                    name: row["sha256"] for name, row in signed_rows(identity, "upgrade").items()
                }, "candidate witness does not match the original transition")
        read_prior(identity, doc["baseline"]["prior_witness_sha256"], doc["baseline"]["prior_database_sha256"])
        target = STATE / "candidate.db"
        require(observed_db(target) == intent["candidate_stamp"], "private candidate changed during dispatch interruption")
        slot = installed_slot(identity, "candidate", STATE)
        install.dpkg_identity(STATE, signed_rows(identity, "upgrade"))
        daemon.database_schema(STATE, slot, target)
        require(observed_db(target) == intent["candidate_stamp"], "private candidate changed during observation")

    report = journal.observe(storage, args["admission_sha256"], identity, live, verify_candidate)
    require(apt.read_status() == (stamp, live) and apt.current_boot() == identity["boot_id"],
            "stock package state or boot changed during async observation")
    fence_status(STATE)
    confirm_closed_native_db()
    return report


def guest_phase(phase, nonce, identity, args):
    require(phase in GUARDED_PHASES, "unknown stock guest phase")
    guard(nonce, identity)
    if phase in REVERSE_PHASES:
        from noble_stock_reverse import guest_reverse

        return guest_reverse(phase, identity, args)
    if phase == "verify-writer-fence":
        from noble_stock_writer_fence import guest_fence

        return guest_fence(identity, args)
    if phase == "plan-prior":
        install.pristine_service_paths()
        return simulate_guest(identity, "setup-prior")
    if phase == "plan-upgrade":
        media.private_directory(STATE)
        fence_status(STATE)
        return simulate_guest(identity, "upgrade")
    if phase in ("admit-async-upgrade", "observe-async-upgrade"):
        return async_upgrade(phase, identity, args)
    if phase == "verify-reboot":
        return verify_reboot(identity, args)
    if phase == "install-prior":
        STATE.mkdir(mode=0o700)
        with tempfile.TemporaryDirectory(dir=ROOT, prefix="sx-debs-") as path:
            report = dispatch(Path(path), identity, "setup-prior", args, fresh=True)
        require(fence_status(STATE) and apt.current_boot() == identity["boot_id"], "prior daemon admission fence changed")
        return seal_prior(identity, report)
    media.private_directory(STATE)
    approved = args.pop("admission_sha256", None)
    require(set(args) == {"plan", "baseline"}, "unexpected upgrade approval arguments")
    storage = STATE / "dispatch-recovery"
    require(approved is not None or not os.path.lexists(storage), "durable async admission requires its exact token")
    before_effect = None
    if approved is not None:
        import noble_stock_dispatch_recovery as journal

        require(apt.SHA.fullmatch(approved), "unexpected async dispatch approval")
        doc = journal.admission(storage, approved, identity, dispatch=True)
        require(args == {"plan": doc["plan"], "baseline": doc["baseline"]}, "async dispatch differs from admission")
        if os.path.lexists(storage / "dispatch.json"):
            os._exit(journal.DUPLICATE)
        attempt = None

        def before_effect(plan):
            nonlocal attempt
            require(plan_pin(plan) == doc["plan"], "async dispatch plan changed")
            try:
                attempt = journal.claim(storage, approved, plan["actions_sha256"])
            except FileExistsError:
                os._exit(journal.DUPLICATE)

    prior = read_prior(identity, args["baseline"]["prior_witness_sha256"], args["baseline"]["prior_database_sha256"])
    require(prior["identity"] == identity and args["plan"]["dpkg_status_sha256"] == prior["dpkg_status_sha256"],
            "installed prior baseline changed before native upgrade")
    with tempfile.TemporaryDirectory(dir=ROOT, prefix="sx-debs-") as path:
        report = dispatch(Path(path), identity, "upgrade", args["plan"], before_effect=before_effect)
    candidate = convert_candidate(identity, args["baseline"], report)
    require(apt.current_boot() == identity["boot_id"], "guest boot changed after candidate conversion")
    if approved is not None:
        require(attempt is not None, "durable dispatch was not recorded")
        journal.completion(storage, approved, attempt, candidate)
        os._exit(journal.LOST_REPLY)
    return candidate


def build_host_media(work, args):
    signed, arch = args.inputs, args.arch
    daemon_sha = args.manifest_sha256
    receipt = apt.read_bounded(signed / apt.STOCK_RECEIPT, apt.MAX_OUTPUT)
    layout = {"manifest": ("artifacts/signed/manifest.json", apt.MAX_OUTPUT)}
    inputs = {"manifest": (signed / "manifest.json", daemon_sha)}
    rows = {mode: planner.role_rows(receipt, arch, daemon_sha, mode) for mode in planner.MODES}
    for mode, role in planner.MODES.items():
        if mode == "rollback":
            continue  # The prior tuple already occupies these fixed media paths.
        for name in apt.OVS:
            if role == "candidate" and name == "python3-openvswitch":
                continue  # candidate input helper adds this package.
            row = rows[mode][name]
            filename = name + ".deb"
            key = role + "-" + name
            layout[key] = (f"artifacts/signed/{role}/{filename}", row["size"])
            inputs[key] = (signed / role / filename, row["sha256"])
    for name, row in boot.tool_libraries(arch, True).items():
        layout[name] = ("artifacts/libraries/" + name + ".deb", row["size"])
        inputs[name] = (args.libraries / (name + ".deb"), row["sha256"])
    extra_scripts = ("noble_stock_reverse.py",) if getattr(args, "reverse_recovery", False) else ()
    if getattr(args, "writer_fence", False):
        extra_scripts += ("noble_stock_writer_fence.py",)
    if getattr(args, "dispatch_recovery", False):
        extra_scripts += ("noble_stock_dispatch_recovery.py",)
    for filename in (*boot.SCRIPTS, *FIXTURE_SCRIPTS, *extra_scripts):
        path = (Path(__file__) if filename == Path(__file__).name else
                Path(__file__).with_name(filename) if filename in (*FIXTURE_SCRIPTS, *extra_scripts) else
                Path(boot.__file__).with_name(filename))
        layout[filename] = ("launcher/tests/packaging/" + filename, 1 << 20)
        inputs[filename] = (path, apt.digest(read_regular(path, 1 << 20)))
    apt.add_inputs(work, arch, signed, daemon_sha, layout, inputs)
    return layout, media.build_validated(work, layout, inputs), rows


LABEL_SCRIPT = r"""
context = json.loads(STOCK_TRANSITION_AUTHORITY)
assert context["machine_id"] == machine and context["boot_id"] == boot and os.geteuid() == 0
del context["boot_id"]
with (root / "stock-transition-admission.json").open("x", encoding="ascii") as ticket:
    json.dump({"scope": "isolated-native-noble-stock-forward-transition", "nonce": nonce, **context},
              ticket, separators=(",", ":"), sort_keys=True)
"""


def call_guest(work, endpoint, nonce, identity, phase, payload=None, *, exit_code=None):
    args = ["/usr/bin/unshare", "--net", "--mount", "--propagation", "private", "--",
            "/usr/bin/python3", "-E", "-s", "-B", str(ROOT / "launcher/tests/packaging" / Path(__file__).name),
            "guest", phase, nonce, json.dumps(identity, separators=(",", ":")),
            json.dumps(payload or {}, separators=(",", ":"))]
    try:
        result = qemu.guest(work, endpoint, args, action="stock-noble-transition", timeout=325, check=exit_code is None)
    except RuntimeError:
        print(f"Stock guest phase failed: {phase}", file=sys.stderr, flush=True)
        raise
    if exit_code is not None:
        if result.returncode != exit_code or result.stdout:
            print(f"Stock guest phase failed: {phase} (unexpected exit or output)", file=sys.stderr, flush=True)
            raise ValueError("unexpected async stock dispatch exit")
        return None
    require(0 < len(result.stdout) <= apt.MAX_OUTPUT, "native stock transition result size differs")
    return boot.load_json(result.stdout)


def plan_pin(plan):
    return {name: plan[name] for name in ("dpkg_status_sha256", "actions_sha256")}


def forward_on_boot(work, endpoint, nonce, identity, rows, *, dispatch_recovery=False):
    prior_plan = call_guest(work, endpoint, nonce, identity, "plan-prior")
    check_plan(prior_plan, identity, rows["setup-prior"], "setup-prior")
    prior = call_guest(work, endpoint, nonce, identity, "install-prior", plan_pin(prior_plan))
    require(prior["transaction"]["before_status_sha256"] == prior_plan["dpkg_status_sha256"] and
            prior["transaction"]["actions_sha256"] == prior_plan["actions_sha256"] and
            prior["transaction"]["archive_sha256s"] == prior_plan["input_sha256"] and
            prior["transaction"]["after_status_sha256"] == prior["dpkg_status_sha256"] and
            prior["runtime"]["schema"] == "8.5.0" and prior["runtime"]["boot_id"] == identity["boot_id"] and
            prior["runtime"]["forwarding"]["after"] > prior["runtime"]["forwarding"]["before"] and
            all(apt.SHA.fullmatch(prior[key]) for key in ("prior_witness_sha256", "prior_database_sha256", "dpkg_status_sha256")),
            "host could not verify installed prior baseline")
    candidate_plan = call_guest(work, endpoint, nonce, identity, "plan-upgrade")
    check_plan(candidate_plan, identity, rows["upgrade"], "upgrade")
    require(candidate_plan["dpkg_status_sha256"] == prior["dpkg_status_sha256"], "native upgrade plan has a different prior inventory")
    baseline = {key: prior[key] for key in ("prior_witness_sha256", "prior_database_sha256")}
    approval = {"plan": plan_pin(candidate_plan), "baseline": baseline}
    recovery = {}
    if dispatch_recovery:
        import noble_stock_dispatch_recovery as journal

        admitted = call_guest(work, endpoint, nonce, identity, "admit-async-upgrade", approval)
        require(admitted["status"] == "prepared" and apt.SHA.fullmatch(admitted["admission_sha256"]) and
                admitted["archive_set_sha256"] == journal.archive_set(identity["architecture"], rows),
                "isolated async plan admission does not bind the six stock archives")
        token = {"admission_sha256": admitted["admission_sha256"]}
        before = call_guest(work, endpoint, nonce, identity, "observe-async-upgrade", token)
        require(before["status"] == "prepared-only" and before["dispatch_state"] == "not-started" and
                before["admission_sha256"] == token["admission_sha256"], "prepared source is not recoverable")
        call_guest(work, endpoint, nonce, identity, "upgrade", {**approval, **token}, exit_code=journal.LOST_REPLY)
        call_guest(work, endpoint, nonce, identity, "upgrade", {**approval, **token}, exit_code=journal.DUPLICATE)
        reconciled = call_guest(work, endpoint, nonce, identity, "observe-async-upgrade", token)
        require(reconciled["status"] == "candidate-observed" and reconciled["dispatch_state"] == "completed" and
                reconciled["admission_sha256"] == token["admission_sha256"] and
                reconciled["archive_set_sha256"] == admitted["archive_set_sha256"] and
                reconciled["canonical_published"] is False and reconciled["boot_id"] == identity["boot_id"],
                "interrupted upgrade could not be reconciled without executing again")
        candidate = reconciled.pop("candidate")
        recovery = {**reconciled, "prepared": before["status"], "missing_reply_exit": journal.LOST_REPLY,
                    "duplicate_exit": journal.DUPLICATE}
    else:
        candidate = call_guest(work, endpoint, nonce, identity, "upgrade", approval)
    forward = candidate["transaction"]
    first, after = prior["runtime"], candidate["candidate_runtime"]
    require(forward["before_status_sha256"] == prior["dpkg_status_sha256"] and
            forward["after_status_sha256"] != forward["before_status_sha256"] and apt.SHA.fullmatch(forward["after_status_sha256"]) and
            forward["actions_sha256"] == candidate_plan["actions_sha256"] and forward["archive_sha256s"] == candidate_plan["input_sha256"] and
            candidate["prior_database_sha256"] == prior["prior_database_sha256"] and
            apt.SHA.fullmatch(candidate["candidate_database_sha256"]) and candidate["candidate_database_sha256"] != prior["prior_database_sha256"] and
            apt.SHA.fullmatch(candidate["intent_sha256"]) and after["boot_id"] == identity["boot_id"] and after["schema"] == "8.5.1" and
            after["base_rows_sha256"] == first["base_rows_sha256"] and after["flow_table_id_sha256"] == first["flow_table_id_sha256"] and
            after["forwarding"]["after"] > after["forwarding"]["before"] and
            set(first["processes"]) == set(after["processes"]) == set(daemon.DAEMON_NAMES) and
            len({(item["pid"], item["start_ticks"]) for phase in (first, after) for item in phase["processes"].values()}) == 4,
            "host could not verify exact stock transition and independent native database witness")
    return prior_plan, prior, candidate_plan, candidate, recovery


def run_host(args):
    require(os.environ.get(OPT_IN) == "1" and os.environ.get("RUNNER_ENVIRONMENT") == "github-hosted" and
            os.environ.get("GITHUB_ACTIONS") == "true" and os.environ.get("GITHUB_REPOSITORY") == "sampsonlor/ovs-webui",
            "stock forward transition requires the opt-in hosted repository runner")
    require(not args.writer_fence or args.reverse_recovery, "writer-fence mode requires the reverse qualification")
    require_native_host(args.arch)
    require(60 <= args.boot_timeout <= 900 and apt.SHA.fullmatch(args.manifest_sha256),
            "incorrect reviewed archive digest or boot budget")
    os.umask(0o077)
    nonce = secrets.token_hex(16)
    serial = args.arch == "arm64"
    with tempfile.TemporaryDirectory(prefix="noble-stock-transition-") as directory:
        work = Path(directory).resolve()
        layout, media_rows, approved = build_host_media(work, args)
        medium = work / media.MEDIA_FILE
        medium.chmod(0o400)
        media_sha = noble.digest(medium)
        image = noble.prepare_image(work, args.arch, "ubuntu")
        image.chmod(0o400)
        base_sha = noble.digest(image)
        qemu.copy_verified(image, work / "base.raw", base_sha, qemu.MAX_DISK, sparse=True)
        (work / "base.raw").chmod(0o400)
        if serial:
            from qemu_serial_ssh import HOST_KEY_PORT

            port = HOST_KEY_PORT
            (work / "serial-ssh-proxy.py").write_bytes(Path(boot.__file__).with_name("qemu_serial_ssh.py").read_bytes())
            boot.stage_arm_firmware(work)
        else:
            with socket.socket() as listener:
                listener.bind(("127.0.0.1", 0))
                port = listener.getsockname()[1]
        qemu.command(["qemu-img", "create", "-f", "qcow2", "-F", "raw", "-b", "base.raw", "overlay.qcow2"], work)
        overlay = work / "overlay.qcow2"
        original = overlay.lstat()
        overlay_sha = boot.overlay_identity(overlay, original, nonce)
        qemu.make_seed(work, nonce, port, package_network=True, loopback_banner=serial, serial_ssh=serial)
        vm_args = qemu.qemu_arguments(args.arch, port, serial, distribution="ubuntu", serial_ssh=serial) + media.qemu_args()
        if args.writer_fence:
            from noble_stock_writer_fence import host_volume

            vm_args.extend(host_volume(work))
        probe = SimpleNamespace(arch=args.arch, distribution="ubuntu", release="24.04", guest_python="/usr/bin/python3",
                                boot_timeout=args.boot_timeout, manifest_sha256=args.manifest_sha256)
        with qemu.launched(vm_args, work) as vm:
            port = qemu.SerialEndpoint(port, vm.pid) if serial else port
            with qemu.boot_endpoint(work, port) as endpoint:
                guest = qemu.wait_guest(vm, work, endpoint, probe, nonce)
                before = boot.boot_identity(probe, guest, overlay_sha)
                preparation = qemu.GUEST_PREPARE + "\nSTOCK_TRANSITION_AUTHORITY = " + repr(json.dumps(before)) + LABEL_SCRIPT
                qemu.guest(work, endpoint, [probe.guest_python, "-I", "-B", "-c", preparation,
                                           nonce, guest["machine_id"], guest["boot_id"]], action="prepare")
                boot.load_guest_inputs(work, endpoint, probe.guest_python, nonce, guest, layout, media_rows)
                prior_plan, prior, upgrade_plan, candidate, recovery = forward_on_boot(
                    work, endpoint, nonce, before, approved, dispatch_recovery=args.dispatch_recovery)
                reboot = qemu.guest(work, endpoint, ["/usr/bin/systemctl", "--no-block", "reboot"],
                                    action="reboot", timeout=30, check=False)
                require(reboot.returncode in (0, 255), "guarded stock fixture did not accept reboot")
            with qemu.boot_endpoint(work, port, control_path=qemu.SERIAL_AFTER_BOOT) as endpoint:
                next_guest = qemu.wait_guest(vm, work, endpoint, probe, nonce, guest, require_package_fixture=False)
                after = boot.boot_identity(probe, next_guest, boot.overlay_identity(overlay, original, nonce))
                boot.require_changed_boot(before, after)
                restored = call_guest(work, endpoint, nonce, after, "verify-reboot",
                                      {"intent_sha256": candidate["intent_sha256"],
                                       "prior_database_sha256": prior["prior_database_sha256"]})
                require(restored["boot_id"] == after["boot_id"] and restored["boot_id_before"] == before["boot_id"] and
                        restored["candidate_database_sha256"] == candidate["candidate_database_sha256"] and
                        restored["candidate_status_sha256"] == candidate["transaction"]["after_status_sha256"] and
                        restored["fresh_prior_copy_sha256"] == prior["prior_database_sha256"] and
                        restored["prior_schema"] == "8.5.0" and restored["installed_tuple"] == "candidate" and
                        restored["masked_inactive"] == sorted(UNITS) and restored["canonical_published"] is False,
                        "second boot does not preserve exact installed state, fencing and old database bytes")
                extra = {}
                if args.dispatch_recovery:
                    reload = call_guest(work, endpoint, nonce, after, "observe-async-upgrade",
                                        {"admission_sha256": recovery["admission_sha256"]})
                    require(reload.pop("candidate") == candidate and reload["status"] == "candidate-observed" and
                            reload["boot_id"] == after["boot_id"] and all(
                                reload[key] == recovery[key] for key in ("admission_sha256", "archive_set_sha256",
                                                                        "dispatch_sha256", "completion_sha256")),
                            "async dispatch reconciliation changed across the reboot")
                    extra["dispatch_recovery"] = {**recovery, "reopened_boot_id": after["boot_id"]}
                if args.reverse_recovery:
                    from noble_stock_reverse import run_reverse

                    extra["reverse"] = run_reverse(work, endpoint, nonce, after, approved["rollback"], prior, candidate)
                if args.writer_fence:
                    from noble_stock_writer_fence import from_verified_reverse

                    extra["writer_fence"] = from_verified_reverse(work, endpoint, nonce, after, extra["reverse"])
                qemu.require_qemu_running(vm, work, "stock native forward/reverse reboot witness")
                require(boot.overlay_identity(overlay, original, nonce) == overlay_sha and
                        noble.digest(medium) == media_sha, "stock transition input media or overlay changed")
        return {"scope": SCOPE, "architecture": args.arch, "boot_ids": {"before": before["boot_id"], "after": after["boot_id"]},
                "stock_receipt_sha256": apt.STOCK_PINS[args.arch], "daemon_manifest_sha256": args.manifest_sha256,
                "overlay_sha256": overlay_sha, "base_raw_sha256": base_sha, "input_media_sha256": media_sha,
                "cloud_image_sha256": noble.IMAGE_SHA256[args.arch], "media_members": len(media_rows),
                "prior_plan": prior_plan, "prior": prior, "upgrade_plan": upgrade_plan, "candidate": candidate,
                "post_reboot": restored, **extra}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    actions = parser.add_subparsers(dest="action", required=True)
    host = actions.add_parser("run")
    host.add_argument("--arch", required=True, choices=NATIVE_MACHINE)
    host.add_argument("--inputs", required=True, type=Path)
    host.add_argument("--libraries", required=True, type=Path)
    host.add_argument("--manifest-sha256", required=True)
    host.add_argument("--boot-timeout", type=int, default=450)
    host.add_argument("--reverse-recovery", action="store_true", help="run the guarded reverse fixture on the second boot")
    host.add_argument("--writer-fence", action="store_true", help="exercise only a newly attached private ext4 test volume")
    host.add_argument("--dispatch-recovery", action="store_true", help="reconcile a lost reply inside the native fixture")
    guest = actions.add_parser("guest")
    guest.add_argument("phase", choices=GUARDED_PHASES)
    guest.add_argument("nonce")
    guest.add_argument("identity")
    guest.add_argument("approval")
    args = parser.parse_args()
    if args.action == "guest":
        require(len(args.identity) < 512 and len(args.approval) < 1024, "unexpected authenticated approval payload size")
        report = guest_phase(args.phase, args.nonce, boot.load_json(args.identity), boot.load_json(args.approval))
    else:
        signal.signal(signal.SIGTERM, lambda *_: sys.exit("native stock forward fixture interrupted"))
        report = run_host(args)
    sys.stdout.buffer.write(json_bytes(report))
    if args.action == "run" and args.reverse_recovery and report["reverse"]["status"] != "verified":
        sys.exit("Native stock reverse/recovery qualification did not pass")
    if args.action == "run" and args.writer_fence and report["writer_fence"]["status"] != "verified-private-fixture":
        sys.exit("Native private ext4 writer-fence qualification did not pass")


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, KeyError, TypeError, subprocess.SubprocessError) as error:
        reason = str(error) if type(error) is ValueError or str(error).startswith("guest action stock-noble-transition failed (") else type(error).__name__
        sys.exit(f"Native stock transition unavailable: {reason}")
