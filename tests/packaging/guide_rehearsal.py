"""Constrained Phase 1 guide commands for the guarded Noble package guest.

This module has no CLI. Call it from the existing disposable package harness
after its root, fixture, installed package, and filesystem checks have passed.
"""

import hashlib
import re
import shlex
import subprocess
from pathlib import PurePosixPath


MGRD = "/usr/libexec/ovs-mgrd"
WEBD = "/usr/libexec/ovs-webd"
ACCOUNT = "ovs-webui-web"
PACKAGE_GUEST_ROOT = PurePosixPath("/var/lib/ovs-webui-package-ci")
OPERATOR_GUIDE = "PHASE1_OPERATOR_GUIDE_v0.1.md"
BACKUP_GUIDE = "MANAGEMENT_BACKUP_v0.1.md"
GUIDES = (OPERATOR_GUIDE, BACKUP_GUIDE)
MAX_GUIDE = 128 * 1024
INITIALIZATION_PHASE = "prior-package-manual-initialization"
PREPARATION_PHASE = "candidate-package-sealed-restore-preparation"
BOOTSTRAP = ("sudo", MGRD, "--bootstrap-admin", "admin", "<", "/secure/one-time-password-input")
INIT = (
    ("sudo", MGRD, "--init-database"),
    ("sudo", MGRD, "--init-auth-key"),
    ("sudo", "-u", ACCOUNT, WEBD, "--init-database"),
    ("sudo", "-u", ACCOUNT, WEBD, "--init-session-key"),
    BOOTSTRAP,
)
ISOLATION = (MGRD, "--check-offline-restore-isolation")
CREATE = (MGRD, "--create-offline-backup-pair")
CREATE_WITH_OPTIONS = (*CREATE, "--backup-pair-root", "$backup_root", "--webd-uid", "$webd_uid", "--webd-gid", "$webd_gid")
VERIFY = (MGRD, "--verify-offline-backup-pair", "<id>", "--backup-pair-root", "<directory>")
STAGING = (
    (MGRD, "--stage-offline-restore-pair", "$backup_id", "--backup-pair-root", "$backup_root",
     "--restore-stage-root", "$stage_root"),
    (MGRD, "--verify-offline-restore-stage", "$stage_id", "--restore-stage-root", "$stage_root"),
)
UUID4 = r"[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}"
FENCE = re.compile(r"^[ ]{0,3}```sh *\n(.*?)^[ ]{0,3}``` *$", re.M | re.S)


def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def source(raw):
    require(0 < len(raw) <= MAX_GUIDE, "invalid operator guide size")
    return raw.decode("utf-8").replace("\r\n", "\n")


def block(text, flag, expected):
    matches = [body for body in FENCE.findall(text) if flag in body]
    require(len(matches) == 1, f"expected one reviewed guide fence for {flag}")
    command_lines = re.sub(r"\\\n[ \t]*", " ", matches[0]).splitlines()
    commands = tuple(tuple(shlex.split(line)) for line in command_lines if line.strip())
    require(commands == expected, f"guide fence changed for {flag}")
    return commands


def inline(text, expected):
    require(text.count("`" + " ".join(expected) + "`") == 1, f"guide example changed for {expected[1]}")
    return expected


def evidence(sha256, package, phase):
    keys = ("version", "sha256", "commit")
    patterns = (r"[0-9][0-9A-Za-z.+:~-]{0,95}", r"[0-9a-f]{64}", r"[0-9a-f]{40}")
    require(re.fullmatch(r"[0-9a-f]{64}", sha256), "invalid operator guide digest")
    for key, pattern in zip(keys, patterns):
        require(re.fullmatch(pattern, package.get(key, "")), f"invalid reviewed package {key}")
    return {
        "phase": phase,
        "guide_sha256": sha256,
        "package": {key: package[key] for key in keys},
        "steps": [],
    }


def report_step(report, template, result):
    report["steps"].append({"guide_argv": list(template), "result": result})


def accept_evidence(phase, sha256, package, observed):
    report = evidence(sha256, package, phase)
    commands, result = {
        INITIALIZATION_PHASE: (INIT, 0),
        PREPARATION_PHASE: ((ISOLATION, CREATE_WITH_OPTIONS, VERIFY, *STAGING), "verified"),
    }[phase]
    for command in commands:
        report_step(report, command, result)
    require(observed == report, f"incomplete or noncanonical evidence for {phase}")
    return report


def initialize_from_guide(raw, package, password_input, run, milestone):
    """Use the packaged canonical defaults and ephemeral bootstrap stdin."""
    commands = block(source(raw), "--init-auth-key", INIT)
    report = evidence(hashlib.sha256(raw).hexdigest(), package, INITIALIZATION_PHASE)
    milestones = {
        "--init-auth-key": "prior-app-manager-data-initialized",
        "--init-session-key": "prior-app-web-data-initialized",
        "--bootstrap-admin": "prior-app-admin-initialized",
    }
    for command in commands:
        if command == BOOTSTRAP:
            result = run(*command[1:4], input_data=password_input, check=False)
        elif command[1] == "-u":
            result = run("runuser", *command[1:3], "--", *command[3:], check=False)
        else:
            result = run(*command[1:], check=False)
        report_step(report, command, result.returncode)
        if result.returncode != 0:
            return report
        for flag, name in milestones.items():
            if flag in command:
                milestone(name)
    return report


def fixture_root(path, state, name):
    path, state = PurePosixPath(path), PurePosixPath(state)
    require(state.parent == PACKAGE_GUEST_ROOT and re.fullmatch(r"[0-9a-f]{32}", state.name) and
            path == state / name, "guide replay requires the exact private guest directory")
    return str(path)


def execute_preparation(raw, package, state, archive, sealed, uid, gid, run_action):
    """Verify the isolation gate, backup pair, and sealed stage; stop there."""
    text = source(raw)
    isolation, = block(text, ISOLATION[1], (ISOLATION,))
    create = inline(text, CREATE)
    verify = inline(text, VERIFY)
    stage, verify_stage = block(text, "--stage-offline-restore-pair", STAGING)
    for flag in ("--webd-uid", "--webd-gid", "--backup-pair-root"):
        require(f"`{flag}`" in text, f"missing documented required option {flag}")
    report = evidence(hashlib.sha256(raw).hexdigest(), package, PREPARATION_PHASE)
    archive = fixture_root(archive, state, "restore-backup")
    sealed = fixture_root(sealed, state, "restore-sealed")
    require(all(type(owner) is int and 0 < owner < (1 << 32) - 1 for owner in (uid, gid)),
            "invalid installed web owner")
    values = {"$backup_root": archive, "$stage_root": sealed, "<directory>": archive}

    def execute(command, options=()):
        try:
            return run_action(*(values.get(arg, arg) for arg in command[1:]), *options)
        except (OSError, RuntimeError, ValueError, subprocess.TimeoutExpired):
            raise RuntimeError(f"guide step failed for {command[1]}") from None

    def verified(command, condition):
        require(condition, f"unexpected guide result for {command[1]}")
        report_step(report, command, "verified")

    verified(isolation, execute(isolation) == {"status": "isolated", "pending_install": False})
    options = ("--backup-pair-root", archive, "--webd-uid", uid, "--webd-gid", gid)
    pair = execute(create, options)
    backup_id = pair.get("id", "")
    verified(CREATE_WITH_OPTIONS, re.fullmatch(UUID4, backup_id))
    values["$backup_id"] = values["<id>"] = backup_id
    verified(verify, execute(verify).get("pair") == pair)
    result = execute(stage)
    stage_id = result.get("id", "")
    verified(stage, re.fullmatch(UUID4, stage_id) and result.get("state") == "sealed" and
             result.get("backup_pair") == pair)
    values["$stage_id"] = stage_id
    verified(verify_stage, execute(verify_stage) == result)
    return result, report
