"""Constrained Phase 1 guide commands for the guarded Noble package guest.

This module has no CLI. Call it from the existing disposable package harness
after its root, fixture, installed package, and filesystem checks have passed.
"""

from datetime import datetime, timedelta, timezone
import hashlib
import http.client
import json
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
TLS_GUIDE = "SECRETSTORE_TLS_v0.1.md"
GUIDES = (OPERATOR_GUIDE, BACKUP_GUIDE)
MAX_GUIDE = 128 * 1024
INITIALIZATION_PHASE = "prior-package-manual-initialization"
FRESH_INITIALIZATION_PHASE = "candidate-package-fresh-initialization"
FRESH_TOKEN_PHASE = "candidate-package-fresh-scoped-token"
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


UUID7 = UUID4.replace("-4[", "-7[")
TOKEN_ROUTE = "/api/v1/tokens"
REVOCATION_ROUTE = TOKEN_ROUTE + "/{token_id}/revocations"
TOKEN_SCOPES = ["state.read", "inventory.read"]
TOKEN_STEPS = {
    "reauthenticate": 200,
    "issue": 201,
    "bearer_inventory": 200,
    "bearer_candidate_denied": 403,
    "issue_receipt": 200,
    "revoke": 202,
    "revocation_receipt": 200,
    "revoked_bearer_denied": 401,
    "session_retained": 200,
}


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
        FRESH_INITIALIZATION_PHASE: (INIT, 0),
        PREPARATION_PHASE: ((ISOLATION, CREATE_WITH_OPTIONS, VERIFY, *STAGING), "verified"),
    }[phase]
    for command in commands:
        report_step(report, command, result)
    require(observed == report, f"incomplete or noncanonical evidence for {phase}")
    return report


def initialize_from_guide(raw, package, password_input, run, milestone, *, phase=INITIALIZATION_PHASE):
    """Use the packaged canonical defaults and ephemeral bootstrap stdin."""
    commands = block(source(raw), "--init-auth-key", INIT)
    require(phase in {INITIALIZATION_PHASE, FRESH_INITIALIZATION_PHASE}, "invalid guide initialization phase")
    report = evidence(hashlib.sha256(raw).hexdigest(), package, phase)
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


def post_example(text, route):
    marker = f"<!-- example POST {route} -->"
    matches = re.findall(r"^" + re.escape(marker) + r"\n```json\n(.*?)^``` *$", text, re.M | re.S)
    require(len(matches) == text.count(marker) == 1, f"expected one reviewed guide example for {route}")
    try:
        value = json.loads(matches[0])
    except ValueError:
        raise RuntimeError(f"invalid guide JSON for {route}") from None
    require(isinstance(value, dict), f"invalid guide JSON object for {route}")
    return value


def fresh_token_examples(raw):
    text = source(raw)
    issuance = post_example(text, TOKEN_ROUTE)
    revocation = post_example(text, REVOCATION_ROUTE)
    require(set(issuance) == {"request_id", "name", "scopes", "expires_at"} and
            isinstance(issuance["name"], str) and re.fullmatch(r"synthetic-[a-z0-9-]{1,64}", issuance["name"]) and
            issuance["scopes"] == TOKEN_SCOPES and isinstance(issuance["expires_at"], str) and
            re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z", issuance["expires_at"]),
            "guide token issuance fields changed")
    require(set(revocation) == {"request_id"} and
            all(isinstance(command["request_id"], str) and re.fullmatch(UUID7, command["request_id"])
                for command in (issuance, revocation)) and issuance["request_id"] != revocation["request_id"],
            "guide token request identities changed")
    recovery = re.findall(r"^GET (/api/v1/requests/)" + UUID7 + r"(\?domain=management&epoch=)" + UUID4 + "$", text, re.M)
    require(len(recovery) == 1, "expected one reviewed management receipt example")
    return issuance, revocation, recovery[0]


def accept_fresh_token_evidence(sha256, package, observed):
    require(isinstance(observed, dict), "invalid scoped token evidence")
    ids = observed.get("identities")
    fields = {"issue_request_id": UUID7, "revoke_request_id": UUID7, "token_id": UUID4, "revocation_job_id": UUID4}
    require(isinstance(ids, dict) and set(ids) == set(fields) and
            all(isinstance(ids[key], str) and re.fullmatch(pattern, ids[key]) for key, pattern in fields.items()) and
            len(set(ids.values())) == len(ids), "invalid scoped token evidence identities")
    expected = evidence(sha256, package, FRESH_TOKEN_PHASE)
    expected["steps"] = [{"step": step, "http_status": status} for step, status in TOKEN_STEPS.items()]
    expected.update({"scopes": TOKEN_SCOPES, "identities": ids})
    require(observed == expected, "incomplete or noncanonical scoped token evidence")
    return observed


def exercise_fresh_token(raw, package, api, *, credentials, observed_port, request_id):
    """Replay the reviewed token commands on the already discovered fixture."""
    issuance, revocation, (receipt_prefix, receipt_query) = fresh_token_examples(raw)
    issuance["request_id"], revocation["request_id"] = request_id(), request_id()
    issuance["expires_at"] = (datetime.now(timezone.utc) + timedelta(hours=1)).isoformat()
    cookie, password, session = credentials
    epoch = session["request_epochs"]["management"]
    require(re.fullmatch(UUID4, epoch), "invalid management request epoch")
    report = evidence(hashlib.sha256(raw).hexdigest(), package, FRESH_TOKEN_PHASE)

    def request(step, path, **options):
        try:
            status, body, _ = api(path, timeout=20, **options)
        except (OSError, TypeError, ValueError, http.client.HTTPException):
            raise RuntimeError(f"scoped token {step} transport or response failed") from None
        require(status == TOKEN_STEPS[step] and isinstance(body, dict), f"scoped token {step} returned unexpected HTTP {status}")
        report["steps"].append({"step": step, "http_status": status})
        return body

    elevated = request("reauthenticate", "/api/v1/session/reauthentication", method="POST", body={"password": password},
                       cookie=cookie, csrf=session["csrf_token"])
    csrf = elevated["csrf_token"]
    require(elevated["request_epochs"]["management"] == epoch, "scoped token reauthentication changed the management epoch")

    def command(step, path, body):
        return request(step, path, method="POST", body=body, cookie=cookie, csrf=csrf,
                       extra={"Idempotency-Key": body["request_id"], "X-OVS-Request-Epoch": epoch})

    token = command("issue", TOKEN_ROUTE, issuance)
    token_id, bearer = token.get("id", ""), token.get("secret")
    require(isinstance(token_id, str) and re.fullmatch(UUID4, token_id) and isinstance(bearer, str) and
            bearer and token.get("secret_available") is True and
            sorted(token.get("scopes", [])) == sorted(TOKEN_SCOPES), "scoped token issuance differs from the guide")
    inventory = "/api/v1/ports?limit=20"
    page = request("bearer_inventory", inventory, bearer=bearer)
    visible = [port for port in page["items"] if port["name"] == observed_port["name"]]
    require(len(visible) == 1 and all(visible[0][key] == observed_port[key]
            for key in ("management_id", "ovs_uuid", "instance_generation")) and
            visible[0]["source"]["provider_id"] == "ovsdb" and visible[0]["source"]["freshness"] == "fresh" and
            observed_port["vlan"]["native"] is not None and visible[0]["vlan"]["native"] is None,
            "scoped bearer inventory identity or VLAN redaction differs")
    request("bearer_candidate_denied", "/api/v1/candidate", bearer=bearer)

    def check_receipt(response, body):
        require(response.get("request_id") == body["request_id"] and response.get("request_domain") == "management" and
                response.get("request_epoch") == epoch and response.get("resource_ref") == {"kind": "token", "id": token_id} and
                bearer not in json.dumps(response), "scoped token recovery did not preserve its redacted receipt")

    def recover(step, body):
        reply = request(step, receipt_prefix + body["request_id"] + receipt_query + epoch, cookie=cookie)
        check_receipt(reply, body)
        return reply

    recover("issue_receipt", issuance)
    accepted = command("revoke", REVOCATION_ROUTE.replace("{token_id}", token_id), revocation)
    check_receipt(accepted, revocation)
    revoked = recover("revocation_receipt", revocation)
    job_id = accepted.get("job_id", "")
    require(isinstance(job_id, str) and re.fullmatch(UUID4, job_id) and
            revoked.get("job_ref") == {"kind": "job", "id": job_id}, "scoped token revocation Job differs")
    request("revoked_bearer_denied", inventory, bearer=bearer)
    active = request("session_retained", "/api/v1/session", cookie=cookie)
    require(active["principal_id"] == session["principal_id"], "scoped token revocation changed the Local session")
    report.update({"scopes": issuance["scopes"], "identities": {"issue_request_id": issuance["request_id"],
                   "revoke_request_id": revocation["request_id"], "token_id": token_id, "revocation_job_id": job_id}})
    return accept_fresh_token_evidence(report["guide_sha256"], package, report)


def verify_fresh_inventory(inventory, pages, native, expected_root):
    """Compare the API hierarchy with the isolated OVSDB rows, retaining no raw response."""
    generation = inventory.get("instance_generation", "")
    require(re.fullmatch(UUID4, generation or "") and inventory.get("reconciliation_state") == "confirmed" and
            inventory.get("availability") == "complete" and inventory["source"].get("provider_id") == "ovsdb" and
            inventory["source"].get("freshness") == "fresh" and
            inventory["continuity_evidence"].get("root_uuid") == expected_root,
            "fresh inventory does not describe the current native OVS root")
    bindings = {}
    for table, page in pages.items():
        require(page.get("instance_generation") == generation and not page.get("next_cursor") and
                page.get("truncated") is False, f"{table} inventory page is incomplete")
        rows = {row["name"]: row for row in page["items"]}
        require(len(rows) == len(page["items"]) and set(rows) == set(native[table]), f"{table} inventory names differ")
        bindings[table] = rows
        for name, row in rows.items():
            require(row["ovs_uuid"] == native[table][name] and row["instance_generation"] == generation and
                    re.fullmatch(UUID4, row["management_id"]) and row["source"]["provider_id"] == "ovsdb" and
                    row["source"]["freshness"] == "fresh", f"{table} native identity or freshness differs")
    bridge, = bindings["Bridge"].values()
    ports, interfaces = bindings["Port"], bindings["Interface"]
    bridge_ref = {"kind": "bridge", "id": bridge["management_id"]}
    require(sorted(ref["id"] for ref in bridge["port_refs"] if ref["kind"] == "port") ==
            sorted(port["management_id"] for port in ports.values()) and len(bridge["port_refs"]) == len(ports),
            "fresh bridge does not contain the native port set")
    for name, port in ports.items():
        interface = interfaces[name]
        require(port["bridge_ref"] == bridge_ref and
                port["interface_refs"] == [{"kind": "interface", "id": interface["management_id"]}] and
                interface["port_ref"] == {"kind": "port", "id": port["management_id"]},
                "fresh port and interface relationships differ")
    return {"instance_generation": generation, "ovsdb_root": expected_root,
            "source": "ovsdb", "freshness": "fresh", "bridges": 1, "ports": len(ports), "interfaces": len(interfaces)}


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
