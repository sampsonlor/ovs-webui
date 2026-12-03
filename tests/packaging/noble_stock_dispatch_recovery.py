"""Durable one-attempt journal for the isolated Noble forward fixture."""

import os
import stat

import noble_apt_candidate as apt
import noble_ovs_boot_rehearsal as boot
import noble_stock_transition_admission as native
import qemu_readonly_inputs as media
from noble_ovs_conversion_rehearsal import json_bytes, write_new


SCOPE = "isolated-native-noble-stock-dispatch-recovery"
LOST_REPLY = 79
DUPLICATE = 80


def archive_set(arch, rows):
    """Use the same role-ordered material digest as Manager preflight."""
    values = ["ovs-webui.noble-stock-archive-set.v1", arch]
    for role in ("setup-prior", "upgrade"):
        selected = [rows[role][name] for name in apt.OVS]
        versions = {item["version"] for item in selected}
        native.require(len(versions) == 1 and all(item["architecture"] == arch for item in selected),
                       "archive set does not describe one native tuple")
        values.append(versions.pop())
        values.extend(f"{name}.deb={row['sha256']}" for name, row in zip(apt.OVS, selected, strict=True))
    return apt.digest(("\n".join(values) + "\n").encode("ascii"))


def save(path, document):
    raw = json_bytes(document)
    write_new(path, raw, 0o400)
    boot.fsync_path(path.parent)
    return apt.digest(raw)


def read(path, limit=apt.MAX_OUTPUT):
    apt.trusted_path(path, stat.S_IFREG)
    return apt.read_bounded(path, limit)


def prepare(journal, context, actions, baseline, package_sha, source_status):
    """Receipt is written last, once the before-state is durable."""
    native.require(apt.digest(source_status) == actions["dpkg_status_sha256"], "prepared dpkg state differs")
    journal.mkdir(mode=0o700)
    media.private_directory(journal)
    boot.fsync_path(journal.parent)
    write_new(journal / "before.status", source_status, 0o400)
    return save(journal / "admission.json",
                {"scope": SCOPE, "context": context, "plan": actions, "baseline": baseline,
                 "archive_set_sha256": package_sha})


def admission(journal, approved, context, *, dispatch=False):
    media.private_directory(journal)
    raw = read(journal / "admission.json")
    doc = boot.load_json(raw)
    native.require(apt.digest(raw) == approved and doc["scope"] == SCOPE and
                   all(context[key] == doc["context"][key] for key in context if dispatch or key != "boot_id"),
                   "durable admission is not bound to this fixture plan")
    return doc


def claim(journal, approved, actions):
    """The exclusive intent entry is synced before the existing dpkg call."""
    return save(journal / "dispatch.json", {"admission_sha256": approved, "actions_sha256": actions})


def completion(journal, approved, attempt, candidate):
    return save(journal / "candidate.json",
                {"admission_sha256": approved, "dispatch_sha256": attempt, "candidate": candidate})


def observe(journal, approved, context, live_status, verify_candidate):
    """Read-only recovery. Missing acknowledgement gives no new dispatch authority."""
    doc = admission(journal, approved, context)
    held = {"scope": SCOPE, "admission_sha256": approved, "archive_set_sha256": doc["archive_set_sha256"],
            "boot_id": context["boot_id"], "dispatch_state": "unknown", "canonical_published": False}
    actual_sha = apt.digest(live_status)
    if not os.path.lexists(journal / "dispatch.json"):
        if (not os.path.lexists(journal / "candidate.json") and
                actual_sha == doc["plan"]["dpkg_status_sha256"]):
            return {**held, "status": "prepared-only", "dispatch_state": "not-started"}
        return {**held, "status": "evidence-conflict"}
    attempt = read(journal / "dispatch.json")
    attempt_sha = apt.digest(attempt)
    native.require(boot.load_json(attempt) == {"admission_sha256": approved,
                                             "actions_sha256": doc["plan"]["actions_sha256"]},
                   "dispatch intent binding differs")
    held["dispatch_sha256"] = attempt_sha
    if not os.path.lexists(journal / "candidate.json"):
        return {**held, "status": "outcome-unknown"}
    candidate_record = read(journal / "candidate.json")
    done = boot.load_json(candidate_record)
    candidate = done["candidate"]
    native.require(done["admission_sha256"] == approved and done["dispatch_sha256"] == attempt_sha and
                   actual_sha == candidate["transaction"]["after_status_sha256"] and
                   doc["plan"]["dpkg_status_sha256"] == candidate["transaction"]["before_status_sha256"] and
                   doc["plan"]["actions_sha256"] == candidate["transaction"]["actions_sha256"],
                   "completion record does not bind the actual candidate package state")
    before = read(journal / "before.status", apt.MAX_STATUS)
    native.require(apt.digest(before) == doc["plan"]["dpkg_status_sha256"], "durable prior dpkg status differs")
    native.verify_dpkg_delta(before, live_status, arch=context["architecture"], direction="upgrade")
    verify_candidate(doc, candidate)
    return {**held, "status": "candidate-observed", "dispatch_state": "completed",
            "completion_sha256": apt.digest(candidate_record), "candidate": candidate}
