"""Opt-in reverse package test and fresh private database recovery on the second Noble boot."""

import os
from pathlib import Path
import subprocess
import tempfile

import noble_apt_candidate as apt
import noble_ovs_boot_rehearsal as boot
import noble_ovs_daemon_rehearsal as daemon
import noble_stock_transition as forward
from noble_ovs_conversion_rehearsal import MAX_DB, json_bytes, read_regular, recover_sealed, write_new


SCOPE = "isolated-native-noble-stock-reverse-recovery"
PLAN_REFUSED = "stock-reverse-plan-refused"
ADMISSION_REFUSED = "stock-reverse-admission-refused"
DISPATCH_RECORDED = "stock-reverse-dispatch-recorded"
PACKAGES_VERIFIED = "stock-reverse-packages-verified"
AFTER_DISPATCH = "stock-reverse-post-dispatch-failure"
CHECKPOINT_UNKNOWN = "stock-reverse-checkpoint-uncertain"
RECOVERED = "stock-reverse-private-recovery-verified"
EXPECTED_FAILURES = (KeyError, OSError, RuntimeError, TypeError, ValueError, subprocess.SubprocessError)


def state_paths():
    return {
        "intent": forward.STATE / "intent.json",
        "dispatch": forward.STATE / "reverse-dispatch.json",
        "packages": forward.STATE / "reverse-package-state.json",
        "recovery": forward.STATE / "reverse-recovery.json",
        "candidate": forward.STATE / "candidate.db",
        "outputs": forward.STATE / "restored",
    }


def check_unchanged_target(paths, intent):
    forward.fence_status(forward.STATE)
    forward.confirm_closed_native_db()
    forward.require(forward.observed_db(paths["candidate"]) == intent["candidate_stamp"],
                    "candidate database target moved or drifted")


def verify_start(identity, pins, paths):
    forward.media.private_directory(forward.STATE)
    forward.require(set(pins) == {"intent_sha256", "prior_database_sha256", "candidate_status_sha256"},
                    "unexpected host reverse pins")
    for path in (paths["dispatch"], paths["packages"], paths["recovery"], paths["outputs"]):
        forward.require(not os.path.lexists(path), "existing reverse checkpoint requires reconciliation")
    raw = read_regular(paths["intent"], apt.MAX_OUTPUT)
    forward.require(apt.digest(raw) == pins["intent_sha256"], "host-admitted forward intent changed")
    intent = boot.load_json(raw)
    boot.require_changed_boot(intent["identity"], identity)
    forward.require(intent["prior_database_sha256"] == pins["prior_database_sha256"] and
                    intent["candidate_status_sha256"] == pins["candidate_status_sha256"],
                    "reverse source receipt differs from the host forward evidence")
    check_unchanged_target(paths, intent)
    forward.require(apt.digest(apt.read_status()[1]) == pins["candidate_status_sha256"],
                    "candidate installed dpkg bytes changed before reverse admission")
    prior = forward.read_prior(identity, intent["prior_witness_sha256"], pins["prior_database_sha256"])
    return intent, prior


def record(path, value):
    raw = json_bytes(value)
    write_new(path, raw, 0o400)
    boot.fsync_path(path)
    boot.fsync_path(path.parent)
    return apt.digest(raw)


def restore_private(identity, paths, intent, prior):
    target = paths["outputs"]
    target.mkdir(mode=0o700)
    boot.fsync_path(target.parent)
    immutable, working = target / "prior.db", target / "runtime.db"
    slot = forward.installed_slot(identity, "prior", target)
    sealed = forward.STATE / "seal"
    original = sealed / "old.db"
    original_stamp = forward.observed_db(original)

    recover_sealed(sealed, prior["seal"], immutable)
    immutable.chmod(0o400)
    boot.fsync_path(immutable)
    boot.fsync_path(target)
    anchor = forward.observed_db(immutable)
    forward.require(anchor["sha256"] == original_stamp["sha256"] == intent["prior_database_sha256"] and
                    len({anchor["inode"], original_stamp["inode"], intent["candidate_stamp"]["inode"]}) == 3,
                    "restored prior bytes or file independence differs")
    daemon.database_schema(target, slot, immutable)
    recover_sealed(sealed, prior["seal"], working)
    forward.require(forward.observed_db(working)["inode"] not in (anchor["inode"], original_stamp["inode"],
                                                                  intent["candidate_stamp"]["inode"]),
                    "private recovered runtime copy is not independent")
    phase = daemon.observe_pair(target, slot, working, "recovered", prior["seal"]["marker"], prefix_capacity=3)
    forward.require(phase["rows"] == prior["phase"]["rows"] and forward.observed_db(immutable) == anchor and
                    forward.observed_db(original) == original_stamp, "restored prior database or rows changed")
    return {"fresh_file_sha256": anchor["sha256"], "fresh_file_inode": anchor["inode"],
            "isolated_runtime": boot.public_phase(identity["boot_id"], phase)}


def guest_reverse(phase, identity, args):
    paths = state_paths()
    if phase == "plan-rollback":
        try:
            verify_start(identity, args, paths)
            plan = forward.simulate_guest(identity, "rollback")
            forward.require(plan["dpkg_status_sha256"] == args["candidate_status_sha256"],
                            "reverse resolver did not observe the admitted candidate inventory")
            return plan
        except EXPECTED_FAILURES:
            forward.progress(PLAN_REFUSED)
            raise

    dispatched = False
    try:
        forward.require(phase == "rollback" and set(args) == {"pins", "plan"}, "unexpected reverse dispatch arguments")
        intent, prior = verify_start(identity, args["pins"], paths)
        forward.require(args["plan"]["dpkg_status_sha256"] == args["pins"]["candidate_status_sha256"],
                        "reverse approval does not match the candidate dpkg snapshot")

        def before_dispatch(plan):
            nonlocal dispatched
            check_unchanged_target(paths, intent)
            forward.read_prior(identity, intent["prior_witness_sha256"], intent["prior_database_sha256"])
            value = {"scope": SCOPE, "identity": identity, "starting_pins": args["pins"], "approved_plan": forward.plan_pin(plan),
                     "signed_archives": plan["input_sha256"], "state": "dispatch-recorded"}
            evidence["dispatch_sha256"] = record(paths["dispatch"], value)
            dispatched = True
            forward.progress(DISPATCH_RECORDED)

        evidence = {}
        with tempfile.TemporaryDirectory(dir=forward.ROOT, prefix="sx-reverse-debs-") as work:
            report = forward.dispatch(Path(work), identity, "rollback", args["plan"], before_effect=before_dispatch)
        check_unchanged_target(paths, intent)
        forward.require(report["before_status_sha256"] == intent["candidate_status_sha256"] and
                        report["after_status_sha256"] != report["before_status_sha256"],
                        "reverse package result does not bind both installed snapshots")
        evidence["package_state_sha256"] = record(paths["packages"], {"dispatch_sha256": evidence["dispatch_sha256"],
                                                                     "transaction": report})
        forward.progress(PACKAGES_VERIFIED)
        restored = restore_private(identity, paths, intent, prior)
        check_unchanged_target(paths, intent)
        forward.require(apt.current_boot() == identity["boot_id"] and apt.digest(apt.read_status()[1]) == report["after_status_sha256"],
                        "restored runtime no longer binds the admitted prior package state")
        forward.read_prior(identity, intent["prior_witness_sha256"], intent["prior_database_sha256"])
        result = {"scope": SCOPE, "status": "verified", "boot_id": identity["boot_id"],
                  "candidate_database_sha256": intent["candidate_stamp"]["sha256"],
                  "candidate_status_sha256": intent["candidate_status_sha256"],
                  "prior_database_sha256": intent["prior_database_sha256"],
                  "forward_intent_sha256": args["pins"]["intent_sha256"],
                  "transaction": report, "restored": restored, "canonical_published": False, **evidence}
        result["recovery_sha256"] = record(paths["recovery"], result)
        forward.progress(RECOVERED)
        return result
    except EXPECTED_FAILURES:
        if dispatched:
            forward.progress(AFTER_DISPATCH)
        elif os.path.lexists(paths["dispatch"]):
            forward.progress(CHECKPOINT_UNKNOWN)
        else:
            forward.progress(ADMISSION_REFUSED)
        raise


def failure(phase, state):
    return {"scope": SCOPE, "status": phase, "dispatch_state": state}


def dispatch_failure(error):
    details = str(error)
    if f"last stage: {ADMISSION_REFUSED}" in details:
        return failure("admission-refused", "not-started")
    if any(f"last stage: {label}" in details for label in (DISPATCH_RECORDED, PACKAGES_VERIFIED, AFTER_DISPATCH, RECOVERED)):
        return failure("post-dispatch-failure", "checkpoint-recorded")
    return failure("dispatch-unknown", "may-have-mutated")


def verify_result(result, identity, pins, plan, prior, candidate):
    report = result["transaction"]
    restored = result["restored"]
    runtime = restored["isolated_runtime"]
    old = prior["runtime"]
    forward.require((result["scope"], result["status"], result["boot_id"], result["canonical_published"]) ==
                    (SCOPE, "verified", identity["boot_id"], False) and
                    result["forward_intent_sha256"] == pins["intent_sha256"] and
                    report["actions_sha256"] == plan["actions_sha256"] and
                    report["archive_sha256s"] == plan["input_sha256"] and
                    report["before_status_sha256"] == result["candidate_status_sha256"] == pins["candidate_status_sha256"] and
                    report["after_status_sha256"] != report["before_status_sha256"] and
                    restored["fresh_file_sha256"] == result["prior_database_sha256"] == pins["prior_database_sha256"] and
                    result["candidate_database_sha256"] == candidate["candidate_database_sha256"] and
                    runtime["schema"] == "8.5.0" and runtime["boot_id"] == identity["boot_id"] and
                    runtime["rows_sha256"] == old["rows_sha256"] and set(runtime["processes"]) == set(daemon.DAEMON_NAMES) and
                    runtime["forwarding"]["after"] > runtime["forwarding"]["before"] and
                    all(apt.SHA.fullmatch(result[key]) for key in ("dispatch_sha256", "package_state_sha256", "recovery_sha256")),
                    "native reverse/recovery evidence differs")


def run_reverse(work, endpoint, nonce, identity, rows, prior, candidate):
    pins = {"intent_sha256": candidate["intent_sha256"], "prior_database_sha256": prior["prior_database_sha256"],
            "candidate_status_sha256": candidate["transaction"]["after_status_sha256"]}
    try:
        plan = forward.call_guest(work, endpoint, nonce, identity, "plan-rollback", pins)
        forward.check_plan(plan, identity, rows, "rollback")
        forward.require(plan["dpkg_status_sha256"] == pins["candidate_status_sha256"], "reverse plan has stale candidate status")
    except EXPECTED_FAILURES:
        return failure("plan-refused", "not-started")
    try:
        result = forward.call_guest(work, endpoint, nonce, identity, "rollback", {"pins": pins, "plan": forward.plan_pin(plan)})
    except EXPECTED_FAILURES as error:
        return {**dispatch_failure(error), "admitted_plan": plan}
    try:
        verify_result(result, identity, pins, plan, prior, candidate)
    except EXPECTED_FAILURES:
        return {**failure("post-dispatch-failure", "guest-reported-write"), "admitted_plan": plan}
    return {**result, "admitted_plan": plan}
