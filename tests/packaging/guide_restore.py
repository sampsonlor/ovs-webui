"""The documented retained-OVS restore sequence for the guarded Noble package guest."""

import hashlib
import re
from pathlib import PurePosixPath

from guide_rehearsal import (
    ACCOUNT, BACKUP_GUIDE, INITIALIZATION_PHASE, MGRD, OPERATOR_GUIDE, PREPARATION_PHASE, TLS_GUIDE, UUID4, WEBD,
    accept_evidence, block, evidence, report_step, require, source,
)


PHASE = "candidate-package-guided-retained-ovs-restoration"
MANAGED_PHASE = "candidate-package-guided-managed-tls-retained-ovs-restoration"
TLS_PHASE = "candidate-package-guided-managed-tls-custody"
WEB_OWNER = ("sudo", "-u", ACCOUNT, WEBD, "--database", "/var/lib/ovs-webui/web/web.db",
             "--public-origin", "$public_origin")
BOOTSTRAP_TLS = (*WEB_OWNER, "--bootstrap-tls")
PUBLIC_CERT = (*WEB_OWNER, "--print-tls-certificate")
ROTATE_SESSION = (*WEB_OWNER, "--rotate-secret-key", "session")
TLS_COMMAND_STAGES = (
    (BOOTSTRAP_TLS, "managed-tls-bootstrap-started"),
    (PUBLIC_CERT, "managed-tls-public-certificate-started"),
    (ROTATE_SESSION, "managed-tls-session-rotation-started"),
)
TLS_COMMANDS = tuple(template for template, _ in TLS_COMMAND_STAGES)
TLS_PROOF = {"prior_managed_certificate_verified": True, "restored_managed_certificate_verified": True,
             "owner_keys_unchanged": True, "web_owner_keys_inaccessible_while_held": True,
             "local_admin_role_authority_retained": True, "management_epoch_rotated": True}
SOURCE = (
    "--restore-stage-root", "$stage_root", "--restore-destination-root", "$destination_root",
    "--restore-manager-sha256", "$manager_sha256", "--restore-web-sha256", "$web_sha256",
)
PREPARE = (MGRD, "--prepare-fresh-restore-stage", "$stage_id", *SOURCE,
           "--restore-manager-auth-key", "$manager_auth_key", "--restore-web-session-key", "$web_session_key",
           "--restore-public-origin", "$public_origin")
MANAGED_PREPARE = (MGRD, "--prepare-fresh-restore-stage", "$stage_id", *SOURCE,
                   "--restore-manager-auth-key", "$manager_auth_key", "--restore-web-session-keys", "$web_session_keys",
                   "--restore-web-tls-keys", "$web_tls_keys", "--restore-public-origin", "$public_origin")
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


def restore_commands(managed_tls):
    return {**COMMANDS, "prepare": (MANAGED_PREPARE, "offline-prepared")} if managed_tls else COMMANDS


def validate_commands(raw, managed_tls=False):
    text = source(raw)
    if managed_tls:
        block(text, '--restore-web-tls-keys "$web_tls_keys"', (MANAGED_PREPARE,))
    else:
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


def initialize_managed_tls(raw, package, origin, run, *, progress=None):
    text = source(raw)
    block(text, "--bootstrap-tls", (BOOTSTRAP_TLS, PUBLIC_CERT))
    block(text, "--rotate-secret-key session", (ROTATE_SESSION,))
    require(origin == "https://127.0.0.1:18443", "guided TLS requires the exact disposable guest origin")
    report = evidence(hashlib.sha256(raw).hexdigest(), package, TLS_PHASE)
    certificate = None
    for template, stage in TLS_COMMAND_STAGES:
        if progress is not None:
            progress(stage)
        argv = [origin if arg == "$public_origin" else arg for arg in template[3:]]
        reply = run("runuser", *template[1:3], "--", *argv, check=False)
        require(reply.returncode == 0, f"guided TLS owner command failed: {template[-1]}")
        if template == PUBLIC_CERT:
            certificate = reply.stdout
            require(len(certificate) <= 8192 and re.fullmatch(
                rb"-----BEGIN CERTIFICATE-----\n(?:[A-Za-z0-9+/=]+\n)+-----END CERTIFICATE-----\n", certificate
            ), "guided TLS console returned an invalid public certificate")
        report_step(report, template, "verified")
    return report, certificate


def accept_managed_tls(sha256, package, observed):
    expected = evidence(sha256, package, TLS_PHASE)
    for template in TLS_COMMANDS:
        report_step(expected, template, "verified")
    fingerprint = observed.get("certificate_sha256", "")
    require(re.fullmatch(r"[0-9a-f]{64}", fingerprint), "managed TLS fingerprint evidence is missing")
    expected.update(certificate_sha256=fingerprint, post_restart=TLS_PROOF)
    require(observed == expected, "guided managed TLS transcript differs")
    return expected


def accept_restoration(sha256, package, observed, managed_tls=False):
    expected = evidence(sha256, package, MANAGED_PHASE if managed_tls else PHASE)
    for template, status in restore_commands(managed_tls).values():
        report_step(expected, template, status)
    expected["post_restart"] = {"old_sessions_and_tokens_rejected": True, "local_login": True,
                                "fresh_retained_ovs_inventory": True, "forwarding": True}
    require(observed == expected, "guided restoration transcript differs")
    return expected


def managed_guide_inputs(report, static, head, guide_directory):
    lifecycle = report["lifecycle"]
    prior, candidate = lifecycle["prior"], lifecycle["candidate"]
    require(candidate["commit"] == head and {"prior": prior, "candidate": candidate} ==
            {slot: static["lifecycle"][slot] for slot in ("prior", "candidate")},
            "managed guide and static pilots did not use the same exact package pair")
    require((lifecycle["host"]["distribution"], lifecycle["host"]["release"], lifecycle["host"]["arch"], lifecycle["format"]) ==
            ("ubuntu", "24.04", "amd64", "deb") and "operator_guide_fresh_install" not in report and
            all(report[field] == static[field] for field in ("image_sha256", "ubuntu_ovs_debs_sha256")),
            "managed guide did not use the exact Noble amd64 package fixture inputs")

    def boots(pilot):
        lifecycle = pilot["lifecycle"]
        restoration = pilot["restore_install"]
        return {lifecycle["boot_id_before"], lifecycle["boot_id_after"],
                restoration["before_boot_id"], restoration["after_boot_id"]}

    managed_boots = boots(report)
    static_boots = boots(static) | {static["operator_guide_fresh_install"]["boot_id"]}
    require(len(managed_boots) == 4 and len(static_boots) == 5 and
            all(re.fullmatch(UUID4, boot) for boot in managed_boots | static_boots) and managed_boots.isdisjoint(static_boots),
            "managed guide did not run in a separate four-boot guest")
    archived = {name: (guide_directory / name).read_bytes() for name in (OPERATOR_GUIDE, BACKUP_GUIDE, TLS_GUIDE)}
    digests = {name: hashlib.sha256(raw).hexdigest() for name, raw in archived.items()}
    preparation = report["operator_guide_preparation"]
    accept_evidence(INITIALIZATION_PHASE, digests[OPERATOR_GUIDE], prior, preparation["initialization"])
    accept_evidence(PREPARATION_PHASE, digests[BACKUP_GUIDE], candidate, preparation["sealed_restore"])
    accept_restoration(digests[BACKUP_GUIDE], candidate, report["operator_guide_restoration"], managed_tls=True)
    accept_managed_tls(digests[TLS_GUIDE], candidate, report["operator_guide_managed_tls"])
    return archived


class Replay:
    def __init__(self, raw, completed=(), *, managed_tls=False):
        validate_commands(raw, managed_tls)
        self.managed_tls = managed_tls
        self.commands = restore_commands(managed_tls)
        require(tuple(completed) in ((), PRE_REBOOT), "guided restore does not resume after the exact reviewed prefix")
        self.digest = hashlib.sha256(raw).hexdigest()
        self.completed = list(completed)

    def run(self, step, values, run_action, *, timeout=120):
        require(len(self.completed) < len(ORDER) and ORDER[len(self.completed)] == step,
                f"guided restore step is out of order: {step}")
        template, status = self.commands[step]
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
        report = evidence(self.digest, package, MANAGED_PHASE if self.managed_tls else PHASE)
        for step in self.completed:
            report_step(report, *self.commands[step])
        report["post_restart"] = {"old_sessions_and_tokens_rejected": True, "local_login": True,
                                  "fresh_retained_ovs_inventory": True, "forwarding": True}
        return report
