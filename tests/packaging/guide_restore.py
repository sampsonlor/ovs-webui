"""The documented retained-OVS restore sequence for the guarded Noble package guest."""

import hashlib
import re
from pathlib import PurePosixPath

from guide_rehearsal import MGRD, UUID4, block, evidence, report_step, require, source


PHASE = "candidate-package-guided-retained-ovs-restoration"
SOURCE = (
    "--restore-stage-root", "$stage_root", "--restore-destination-root", "$destination_root",
    "--restore-manager-sha256", "$manager_sha256", "--restore-web-sha256", "$web_sha256",
)
PREPARE = (MGRD, "--prepare-fresh-restore-stage", "$stage_id", *SOURCE,
           "--restore-manager-auth-key", "$manager_auth_key", "--restore-web-session-key", "$web_session_key",
           "--restore-public-origin", "$public_origin")
VERIFY_STAGE = (MGRD, "--verify-fresh-restore-stage", "$stage_id", *SOURCE)
CUSTODY = tuple((MGRD, "--offline-restore-custody", action, "--restore-custody-id", "$restore_id")
                for action in ("hold", "verify", "release"))
REVIEW = (MGRD, "--offline-restore-install", "review", "--restore-custody-id", "$restore_id", *VERIFY_STAGE[1:])
INSTALL, VERIFY_INSTALL = ((MGRD, "--offline-restore-install", action, "--restore-custody-id", "$restore_id",
                            "--restore-install-review-sha256", "$review_sha256") for action in ("install", "verify"))
OVS_ENDPOINT = ("--ovsdb-socket", "$ovsdb_socket", "--ovsdb-file", "$ovsdb_file")
OVS_REVIEW = (MGRD, "--review-offline-restore-ovsdb")
OVS_ACCEPT = (MGRD, "--accept-offline-restore-ovsdb", "$ovs_review_sha256", "--reconciliation-reason", "$review_reason")

COMMANDS = {
    "prepare": (PREPARE, "offline-prepared"),
    "verify-source": (VERIFY_STAGE, "offline-prepared"),
    "hold": (CUSTODY[0], "held"),
    "verify-held": (CUSTODY[1], "held"),
    "review": (REVIEW, "reviewed"),
    "verify-pending": (VERIFY_INSTALL, "installing"),
    "install": (INSTALL, "installed"),
    "verify-installed": (VERIFY_INSTALL, "installed"),
    "ovs-review": ((*OVS_REVIEW, *OVS_ENDPOINT), "review-required"),
    "ovs-accept": ((*OVS_ACCEPT, *OVS_ENDPOINT), "reconciled"),
}
ORDER = tuple(COMMANDS)
PRE_REBOOT = ORDER[:5]


def validate_commands(raw):
    text = source(raw)
    block(text, '--restore-web-session-key "$web_session_key"', (PREPARE,))
    block(text, f"{MGRD} --verify-fresh-restore-stage", (VERIFY_STAGE,))
    generator = ("restore_id=$(cat", "/proc/sys/kernel/random/uuid)")
    block(text, "--offline-restore-custody hold", (generator, *CUSTODY))
    block(text, "--offline-restore-install review", (REVIEW,))
    block(text, "--offline-restore-install install", (INSTALL,))
    block(text, "--offline-restore-install verify", (VERIFY_INSTALL,))
    block(text, '--accept-offline-restore-ovsdb "$ovs_review_sha256"', (OVS_REVIEW, OVS_ACCEPT))
    for flag in OVS_ENDPOINT[::2]:
        require(f"`{flag}`" in text, "reviewed OVS endpoint options are missing from the restore guide")


def accept_restoration(sha256, package, observed):
    expected = evidence(sha256, package, PHASE)
    for template, status in COMMANDS.values():
        report_step(expected, template, status)
    expected["post_restart"] = {"old_sessions_and_tokens_rejected": True, "local_login": True,
                                "fresh_retained_ovs_inventory": True, "forwarding": True}
    require(observed == expected, "guided restoration transcript differs")
    return expected


class Replay:
    def __init__(self, raw, completed=()):
        validate_commands(raw)
        require(tuple(completed) in ((), PRE_REBOOT), "guided restore does not resume after the exact reviewed prefix")
        self.digest = hashlib.sha256(raw).hexdigest()
        self.completed = list(completed)

    def run(self, step, values, run_action, *, timeout=120):
        require(len(self.completed) < len(ORDER) and ORDER[len(self.completed)] == step,
                f"guided restore step is out of order: {step}")
        template, status = COMMANDS[step]
        argv = [values[arg] if arg.startswith("$") else arg for arg in template[1:]]
        for arg, resolved in zip(template[1:], argv):
            if not arg.startswith("$"):
                continue
            if arg.endswith("_id"):
                require(re.fullmatch(UUID4, resolved), "guided restore requires exact UUIDv4 identity")
            elif arg.endswith("_sha256"):
                require(re.fullmatch(r"[0-9a-f]{64}", resolved), "guided restore requires exact SHA-256")
            elif arg not in {"$public_origin", "$review_reason"}:
                path = PurePosixPath(resolved)
                require(path.is_absolute() and ".." not in path.parts, "guided restore requires an absolute reviewed path")
        receipt = run_action(*argv, timeout=timeout)
        field = "state" if step in {"prepare", "verify-source"} else "status"
        require(receipt.get(field) == status, f"guided restore did not verify step {step}")
        if step in {"hold", "verify-held", "review", "verify-pending", "install", "verify-installed"}:
            require(receipt.get("id") == values["$restore_id"], "guided restore custody operation differs")
        if step in {"verify-pending", "install", "verify-installed"}:
            require(receipt.get("review_sha256") == values["$review_sha256"], "guided restore review digest differs")
        self.completed.append(step)
        return receipt

    def finish(self, package):
        require(tuple(self.completed) == ORDER, "guided restoration did not complete all reviewed commands")
        report = evidence(self.digest, package, PHASE)
        for step in self.completed:
            report_step(report, *COMMANDS[step])
        report["post_restart"] = {"old_sessions_and_tokens_rejected": True, "local_login": True,
                                  "fresh_retained_ovs_inventory": True, "forwarding": True}
        return report
