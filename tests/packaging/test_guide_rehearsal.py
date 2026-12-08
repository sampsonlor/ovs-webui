from datetime import datetime, timedelta, timezone
import base64
import hashlib
import io
import json
import unittest
import zipfile
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import guide_rehearsal as rehearsal
import lifecycle_vm as installed
import qemu_lifecycle as launcher


DOCS = Path("docs/implementation")
PACKAGE = {"version": "0.1.0-ci.4", "sha256": "1" * 64, "commit": "2" * 40}
OPERATOR = (DOCS / "PHASE1_OPERATOR_GUIDE_v0.1.md").read_bytes()
BACKUP = (DOCS / "MANAGEMENT_BACKUP_v0.1.md").read_bytes()
STATE = "/var/lib/ovs-webui-package-ci/" + "3" * 32
ARCHIVE = STATE + "/restore-backup"
SEALED = STATE + "/restore-sealed"
PAIR = {"id": "00000000-0000-4000-8000-000000000004", "metadata": "private-pair-metadata"}
STAGE = {"id": "00000000-0000-4000-8000-000000000005", "state": "sealed", "backup_pair": PAIR}


ISSUE_REQUEST_ID = "01900a00-0000-7000-8000-000000000040"
REVOKE_REQUEST_ID = "01900a00-0000-7000-8000-000000000041"
TOKEN_ID = "00000000-0000-4000-8000-000000000042"
JOB_ID = "00000000-0000-4000-8000-000000000043"
CORRELATION_ID = "00000000-0000-4000-8000-000000000044"
ABOUT_PROOF = {"version": PACKAGE["version"], "source_revision": PACKAGE["commit"], "authority": "matched-ipc-build",
               "authenticated_status": 200, "anonymous_status": 401, "public_runtime_omits_build": True}


def expected_scoped_token(sha256):
    return {
        "phase": rehearsal.FRESH_TOKEN_PHASE, "guide_sha256": sha256, "package": PACKAGE,
        "steps": [{"step": step, "http_status": code} for step, code in rehearsal.TOKEN_STEPS.items()],
        "scopes": ["state.read", "inventory.read"],
        "identities": {"issue_request_id": ISSUE_REQUEST_ID, "revoke_request_id": REVOKE_REQUEST_ID,
                       "token_id": TOKEN_ID, "revocation_job_id": JOB_ID, "revocation_correlation_id": CORRELATION_ID},
    }


def expected_support(checksum, archive=None):
    artifact = {"id": JOB_ID, "sha256": hashlib.sha256(archive).hexdigest() if archive else "3" * 64,
                "bytes": len(archive) if archive else 1024, "parts": 1, "sections": ["runtime", "events"]}
    steps = {**rehearsal.SUPPORT_STEPS, "part-0": 200}
    return {"phase": rehearsal.FRESH_SUPPORT_PHASE, "guide_sha256": checksum, "package": PACKAGE,
            "artifact": artifact, "steps": [{"step": step, "http_status": status} for step, status in steps.items()]}


class GuideRehearsalTest(unittest.TestCase):
    def test_canonical_initialization_passes_secret_only_as_bootstrap_stdin(self):
        calls, milestones = [], []

        def run(*args, **kwargs):
            calls.append((args, kwargs))
            return SimpleNamespace(returncode=0, stdout="private-output")

        report = rehearsal.initialize_from_guide(OPERATOR, PACKAGE, b"fixture-only-password\n", run, milestones.append)
        self.assertEqual([args for args, _ in calls], [
            (rehearsal.MGRD, "--init-database"),
            (rehearsal.MGRD, "--init-auth-key"),
            ("runuser", "-u", rehearsal.ACCOUNT, "--", rehearsal.WEBD, "--init-database"),
            ("runuser", "-u", rehearsal.ACCOUNT, "--", rehearsal.WEBD, "--init-session-key"),
            (rehearsal.MGRD, "--bootstrap-admin", "admin"),
        ])
        self.assertTrue(all("input_data" not in kwargs for _, kwargs in calls[:-1]))
        self.assertEqual(calls[-1][1]["input_data"], b"fixture-only-password\n")
        self.assertEqual(milestones, [
            "prior-app-manager-data-initialized", "prior-app-web-data-initialized", "prior-app-admin-initialized",
        ])
        self.assertEqual(report["phase"], "prior-package-manual-initialization")
        self.assertEqual(report["package"], PACKAGE)
        self.assertEqual(report["guide_sha256"], hashlib.sha256(OPERATOR).hexdigest())
        self.assertEqual(len(report["steps"]), 5)
        self.assertNotIn("fixture-only-password", json.dumps(report))
        self.assertNotIn("private-output", json.dumps(report))

    def test_rejects_any_unknown_bootstrap_line_before_running_anything(self):
        calls = []
        changed = OPERATOR.replace(b" --init-auth-key", b" --init-auth-key; unexpected")
        self.assertNotEqual(changed, OPERATOR)
        with self.assertRaisesRegex(RuntimeError, "guide fence changed"):
            rehearsal.initialize_from_guide(changed, PACKAGE, b"password", calls.append, calls.append)
        self.assertEqual(calls, [])

    def test_rehearsal_stops_at_first_failed_initialization_step(self):
        calls, milestones = [], []

        def run(*args, **_kwargs):
            calls.append(args)
            return SimpleNamespace(returncode=1 if len(calls) == 2 else 0)

        report = rehearsal.initialize_from_guide(OPERATOR, PACKAGE, b"password", run, milestones.append)
        self.assertEqual([item["result"] for item in report["steps"]], [0, 1])
        self.assertEqual(len(calls), 2)
        self.assertEqual(milestones, [])

    def test_recovers_only_to_a_verified_sealed_stage_for_the_same_pair(self):
        calls = []
        results = iter(({"status": "isolated", "pending_install": False},
                        PAIR, {"pair": PAIR, "keys": ["private-key-metadata"]}, STAGE, STAGE))

        def run(*args):
            calls.append(args)
            return next(results)

        stage, report = rehearsal.execute_preparation(BACKUP, PACKAGE, STATE, ARCHIVE, SEALED, 901, 902, run)
        self.assertEqual(calls, [
            ("--check-offline-restore-isolation",),
            ("--create-offline-backup-pair", "--backup-pair-root", ARCHIVE, "--webd-uid", 901, "--webd-gid", 902),
            ("--verify-offline-backup-pair", PAIR["id"], "--backup-pair-root", ARCHIVE),
            ("--stage-offline-restore-pair", PAIR["id"], "--backup-pair-root", ARCHIVE, "--restore-stage-root", SEALED),
            ("--verify-offline-restore-stage", STAGE["id"], "--restore-stage-root", SEALED),
        ])
        self.assertIs(stage, STAGE)
        self.assertEqual(report["phase"], "candidate-package-sealed-restore-preparation")
        self.assertEqual([item["result"] for item in report["steps"]], ["verified"] * 5)
        for value in (STATE, PAIR["id"], STAGE["id"], "private-pair-metadata", "private-key-metadata"):
            self.assertNotIn(value, json.dumps(report))

    def test_pending_install_and_mismatched_backup_stop_without_staging(self):
        for results, failed_flag in (
            ([{"status": "isolated", "pending_install": True}], "--check-offline-restore-isolation"),
            ([{"status": "isolated", "pending_install": False}, PAIR, {"pair": {}}], "--verify-offline-backup-pair"),
        ):
            replies = iter(results)
            with self.subTest(failed_flag=failed_flag), self.assertRaisesRegex(RuntimeError, failed_flag):
                rehearsal.execute_preparation(
                    BACKUP, PACKAGE, STATE, ARCHIVE, SEALED, 901, 902, lambda *_args: next(replies),
                )

    def test_changed_guide_and_outside_staging_root_never_start_a_command(self):
        calls = []
        for doc, sealed, failure in (
            (BACKUP.replace(b'"$stage_root"', b'"/outside"'), SEALED, "guide fence changed"),
            (BACKUP, "/outside", "exact private guest"),
        ):
            with self.subTest(failure=failure), self.assertRaisesRegex(RuntimeError, failure):
                rehearsal.execute_preparation(doc, PACKAGE, STATE, ARCHIVE, sealed, 901, 902, calls.append)
        self.assertEqual(calls, [])

    def test_host_transfers_only_the_opted_in_guides_and_pins_guest_bootstrap(self):
        args = SimpleNamespace(
            operator_guide_rehearsal=True, distribution="ubuntu", release="24.04", arch="amd64", format="deb",
            virtio_serial_ssh=False, readonly_inputs=False, verify_restore_isolation=True, verify_restore_install=True,
            verify_post_upgrade_recovery=False, guest_python="python3", prior_sha256="3" * 64, candidate_sha256="4" * 64,
        )
        digests = launcher.reviewed_guide_digests(args)
        self.assertEqual(digests, {
            rehearsal.OPERATOR_GUIDE: hashlib.sha256(OPERATOR).hexdigest(),
            rehearsal.BACKUP_GUIDE: hashlib.sha256(BACKUP).hexdigest(),
        })
        proof = {"machine_id": "disposable-machine", "boot_id": "disposable-boot"}
        complete = SimpleNamespace(stdout=b'{"boot_id_before":"disposable-boot"}', returncode=0)
        with patch.object(launcher, "guest", return_value=complete) as guest, patch.object(launcher, "upload") as upload:
            launcher.exercise(Path("work"), 15500, args, "5" * 32, proof, guide_digests=digests)
        docs = {call.args[3].name: call.args[-1] for call in upload.call_args_list if call.args[3].suffix == ".md"}
        self.assertEqual(docs, digests)
        exercise = next(call.args[2] for call in guest.call_args_list if call.kwargs.get("action") == "exercise")
        self.assertEqual(exercise[-2:], ["--operator-guide-sha256", digests[rehearsal.OPERATOR_GUIDE]])
        args.arch = "arm64"
        with self.assertRaisesRegex(RuntimeError, "Noble amd64 DEB"):
            launcher.reviewed_guide_digests(args)

    def test_host_rejects_wrong_package_or_extra_guest_evidence(self):
        runner = lambda *_args, **_options: SimpleNamespace(returncode=0)
        report = rehearsal.initialize_from_guide(OPERATOR, PACKAGE, b"password", runner, lambda _phase: None)
        sha256 = report["guide_sha256"]
        phase = rehearsal.INITIALIZATION_PHASE
        self.assertEqual(rehearsal.accept_evidence(phase, sha256, PACKAGE, report), report)
        for changed in (
            {**report, "phase": rehearsal.PREPARATION_PHASE},
            {**report, "package": {**PACKAGE, "sha256": "a" * 64}},
            {**report, "steps": report["steps"][:-1]},
            {**report, "extra": "private output"},
        ):
            with self.assertRaisesRegex(RuntimeError, "incomplete or noncanonical"):
                rehearsal.accept_evidence(phase, sha256, PACKAGE, changed)

    def test_fresh_inventory_requires_exact_native_generation_and_parent_relationships(self):
        def identity(number):
            return f"00000000-0000-4000-8000-{number:012d}"

        root, generation = identity(8), identity(9)
        source = {"provider_id": "ovsdb", "freshness": "fresh"}
        inventory = {"instance_generation": generation, "reconciliation_state": "confirmed", "availability": "complete",
                     "source": source, "continuity_evidence": {"root_uuid": root}}
        bridge_ref, port_ref, iface_ref = ({"kind": kind, "id": identity(number)} for number, kind in
                                          ((1, "bridge"), (2, "port"), (3, "interface")))
        rows = {
            "Bridge": {"name": "ci-pkg", "ovs_uuid": identity(4), "management_id": bridge_ref["id"], "port_refs": [port_ref]},
            "Port": {"name": "ci-pkg-in", "ovs_uuid": identity(5), "management_id": port_ref["id"],
                     "bridge_ref": bridge_ref, "interface_refs": [iface_ref]},
            "Interface": {"name": "ci-pkg-in", "ovs_uuid": identity(6), "management_id": iface_ref["id"], "port_ref": port_ref},
        }
        native = {table: {row["name"]: row["ovs_uuid"]} for table, row in rows.items()}
        pages = {table: {"items": [{**row, "instance_generation": generation, "source": source}],
                         "instance_generation": generation, "next_cursor": None, "truncated": False}
                 for table, row in rows.items()}
        self.assertEqual(rehearsal.verify_fresh_inventory(inventory, pages, native, root)["ovsdb_root"], root)
        for replacement, reason in (
            ({"instance_generation": identity(10)}, "incomplete"),
            ({"items": [{**pages["Port"]["items"][0], "ovs_uuid": identity(10)}]}, "identity"),
            ({"items": [{**pages["Port"]["items"][0], "interface_refs": []}]}, "relationships"),
        ):
            changed = {**pages, "Port": {**pages["Port"], **replacement}}
            with self.assertRaisesRegex(RuntimeError, reason):
                rehearsal.verify_fresh_inventory(inventory, changed, native, root)


    def test_clean_package_token_uses_reviewed_examples_and_retains_only_sanitized_evidence(self):
        epoch = STAGE["id"]
        password, cookie, csrf, elevated_csrf, bearer = (
            "private-password", "private-cookie", "private-csrf", "private-elevated-csrf", "private-bearer",
        )
        session = {"principal_id": "fixture-admin", "csrf_token": csrf, "request_epochs": {"management": epoch}}
        scope = ["state.read", "inventory.read"]
        port = {"name": "ci-pkg-in", "management_id": PAIR["id"], "ovs_uuid": TOKEN_ID,
                "instance_generation": epoch, "source": {"provider_id": "ovsdb", "freshness": "fresh"},
                "vlan": {"native": {"mode": "system"}}}
        visible = {**port, "source": {**port["source"], "observed_at": "next-observation"}, "vlan": {"native": None}}
        initial_receipt = {"request_id": ISSUE_REQUEST_ID, "request_domain": "management", "request_epoch": epoch,
                           "resource_ref": {"kind": "token", "id": TOKEN_ID}}
        revoked = {**initial_receipt, "request_id": REVOKE_REQUEST_ID, "correlation_id": CORRELATION_ID}
        evidence = {"job_id": JOB_ID, "correlation_id": CORRELATION_ID, "object_refs": [initial_receipt["resource_ref"]]}
        canned = [
            (200, {**session, "csrf_token": elevated_csrf}),
            (201, {"id": TOKEN_ID, "secret": bearer, "secret_available": True, "scopes": scope}),
            (200, {"items": [visible]}), (403, {}),
            (200, initial_receipt), (202, {**revoked, "job_id": JOB_ID}),
            (200, {**revoked, "job_ref": {"kind": "job", "id": JOB_ID}}),
            (200, {"id": JOB_ID, "correlation_id": CORRELATION_ID, "resource_ref": initial_receipt["resource_ref"],
                   "operation": "revokeToken", "state": "succeeded"}),
            (200, {"items": [{**evidence, "code": "revokeToken", "result": "success"}]}),
            (200, {"items": [{**evidence, "code": "job-created", "result": "succeeded"}]}),
            (401, {}), (200, session),
        ]
        modified_guide = OPERATOR.replace(b"synthetic-inventory-reader", b"synthetic-clean-package-reader")

        def run(replies):
            calls = []
            replies = iter(replies)

            def api(route, **kwargs):
                calls.append((route, kwargs))
                status, response = next(replies)
                return status, response, {"private-header": password}

            ids = iter((ISSUE_REQUEST_ID, REVOKE_REQUEST_ID))
            report = rehearsal.exercise_fresh_token(modified_guide, PACKAGE, api, credentials=(cookie, password, session),
                                                    observed_port=port, request_id=lambda: next(ids))
            return report, calls

        report, calls = run(canned)
        self.assertEqual(report, expected_scoped_token(hashlib.sha256(modified_guide).hexdigest()))
        self.assertEqual([route for route, _ in calls], [
            "/api/v1/session/reauthentication", "/api/v1/tokens", "/api/v1/ports?limit=20", "/api/v1/candidate",
            f"/api/v1/requests/{ISSUE_REQUEST_ID}?domain=management&epoch={epoch}",
            f"/api/v1/tokens/{TOKEN_ID}/revocations",
            f"/api/v1/requests/{REVOKE_REQUEST_ID}?domain=management&epoch={epoch}",
            f"/api/v1/jobs/{JOB_ID}",
            f"/api/v1/audit?job_id={JOB_ID}&correlation_id={CORRELATION_ID}&limit=20",
            f"/api/v1/events?job_id={JOB_ID}&correlation_id={CORRELATION_ID}&limit=20",
            "/api/v1/ports?limit=20", "/api/v1/session",
        ])
        issuance, revocation = calls[1][1], calls[5][1]
        self.assertEqual(issuance["body"]["name"], "synthetic-clean-package-reader")
        self.assertEqual(issuance["body"]["scopes"], scope)
        expires = datetime.fromisoformat(issuance["body"]["expires_at"])
        now = datetime.now(timezone.utc)
        self.assertTrue(now < expires <= now + timedelta(hours=1))
        self.assertEqual(revocation["body"], {"request_id": REVOKE_REQUEST_ID})
        for mutation, request_id in ((issuance, ISSUE_REQUEST_ID), (revocation, REVOKE_REQUEST_ID)):
            self.assertEqual(mutation["csrf"], elevated_csrf)
            self.assertEqual(mutation["extra"], {"Idempotency-Key": request_id, "X-OVS-Request-Epoch": epoch})
        for index in (2, 3, 10):
            self.assertEqual(calls[index][1], {"bearer": bearer, "timeout": 20})
        for secret in (password, cookie, csrf, elevated_csrf, bearer):
            self.assertNotIn(secret, json.dumps(report))

        leaked = {**initial_receipt, "unexpected": bearer}
        for replacements, failure in (
            ({2: (200, {"items": [port]})}, "VLAN redaction differs"),
            ({4: (200, leaked)}, "redacted receipt"),
            ({8: (200, {"items": [{**evidence, "correlation_id": TOKEN_ID, "code": "revokeToken", "result": "success"}]})},
             "revocation_audit did not contain exact revocation evidence"),
            ({10: (200, {})}, "revoked_bearer_denied returned unexpected HTTP 200"),
        ):
            broken = [replacements.get(i, original) for i, original in enumerate(canned)]
            with self.subTest(failure=failure), self.assertRaisesRegex(RuntimeError, failure) as error:
                run(broken)
            self.assertNotIn(bearer, str(error.exception))

    def test_clean_package_support_bundle_verifies_redacted_parts_without_retaining_responses(self):
        cookie = "private-cookie"
        session = {"csrf_token": "private-csrf", "request_epochs": {"management": STAGE["id"]}}
        runtime = {"architecture": "amd64", "platform": "linux", "authentication_ready": True, "configuration_ready": True}
        events = {"records": [{"operation": "job-created", "outcome": "succeeded", "observed_at": "2026-01-01T00:00:00Z"}]}

        def zip_fixture(records):
            contents = [json.dumps(doc).encode() for doc in (runtime, records)]
            sections = [
                {"kind": "runtime", "state": "partial", "reason": "unqualified-metadata"},
                {"kind": "events", "state": "included"},
            ]
            for section, data in zip(sections, contents):
                section.update(file=section["kind"] + ".json", bytes=len(data), sha256=hashlib.sha256(data).hexdigest())
            manifest = {"version": 1, "redaction": {"policy": "strict-summary-v1"}, "sections": sections}
            buffer = io.BytesIO()
            with zipfile.ZipFile(buffer, "w") as archive:
                archive.writestr("manifest.json", json.dumps(manifest))
                for section, data in zip(sections, contents):
                    archive.writestr(section["file"], data)
            return manifest, buffer.getvalue()

        def run(records, wrong_digest=False):
            manifest, archive = zip_fixture(records)
            report = expected_support(hashlib.sha256(OPERATOR).hexdigest(), archive)
            responses = iter([
                (202, {"job_id": JOB_ID, "correlation_id": CORRELATION_ID, "request_id": ISSUE_REQUEST_ID,
                       "request_domain": "management", "request_epoch": STAGE["id"], "resource_ref": {"kind": "artifact", "id": JOB_ID}}),
                (200, {"id": JOB_ID, "correlation_id": CORRELATION_ID, "operation": "createSupportBundle", "state": "succeeded"}),
                (200, {"id": JOB_ID, "manifest": manifest, "bytes": len(archive), "parts": 1,
                       "sha256": report["artifact"]["sha256"] if not wrong_digest else "0" * 64}),
                (401, {}),
                (200, {"id": JOB_ID, "part": 0, "data_base64": base64.b64encode(archive).decode()}),
            ])
            calls = []

            def api(path, **options):
                calls.append((path, options))
                status, body = next(responses)
                return status, body, {"ignored": cookie}

            actual = rehearsal.exercise_fresh_support(OPERATOR, PACKAGE, api, cookie=cookie, session=session,
                                                        arch="amd64", request_id=lambda: ISSUE_REQUEST_ID)
            self.assertEqual(actual, report)
            return calls, actual

        calls, report = run(events)
        self.assertEqual([path for path, _ in calls], [
            "/api/v1/support-bundles", f"/api/v1/jobs/{JOB_ID}", f"/api/v1/support-bundles/{JOB_ID}",
            f"/api/v1/support-bundles/{JOB_ID}", f"/api/v1/support-bundles/{JOB_ID}/parts?part=0",
        ])
        self.assertEqual(calls[3][1], {"timeout": 20})
        self.assertEqual(calls[0][1]["body"], {"request_id": ISSUE_REQUEST_ID, "include_kinds": ["runtime", "events"], "redact": True})
        self.assertNotIn(cookie, json.dumps(report))
        self.assertNotIn(session["csrf_token"], json.dumps(report))
        with self.assertRaisesRegex(RuntimeError, "digest differs"):
            run(events, wrong_digest=True)
        leaked = {"records": [{**events["records"][0], "correlation_id": CORRELATION_ID}]}
        with self.assertRaisesRegex(RuntimeError, "contains extra data"):
            run(leaked)

    def test_changed_guide_token_scope_or_receipt_never_reaches_transport(self):
        for doc, failure in (
            (OPERATOR.replace(b'"inventory.read"]', b'"requests.read"]'), "issuance fields changed"),
            (OPERATOR.replace(b"?domain=management&epoch=", b"?domain=invalid&epoch="), "receipt example"),
            (OPERATOR.replace(b"/api/v1/audit?job_id=", b"/api/v1/audit?object_id="), "revocation evidence"),
        ):
            with self.subTest(failure=failure), self.assertRaisesRegex(RuntimeError, failure):
                rehearsal.exercise_fresh_token(doc, PACKAGE, self.fail, credentials=(), observed_port={}, request_id=self.fail)
    def test_installed_about_uses_exact_build_and_never_emits_the_auth_cookie(self):
        response = {
            "resource_kind": "about", "state": "ready",
            "runtime_build": {"version": PACKAGE["version"], "source_revision": PACKAGE["commit"]},
            "source": {"provider_id": "ovs-webd", "authority": "matched-ipc-build",
                       "freshness": "fresh", "confidence": "proven", "observed_at": "2026-01-01T00:00:00Z"},
        }
        cookie = "test-cookie"
        with patch.object(installed, "api", side_effect=[(200, response, {}), (401, {}, {})]) as api:
            result = installed.verify_installed_about(PACKAGE, cookie, {"state": "ready"})
            self.assertEqual(result, ABOUT_PROOF)
            self.assertNotIn(cookie, json.dumps(result))
            self.assertEqual([call.args for call in api.call_args_list], [("/api/v1/about",)] * 2)
            self.assertEqual([call.kwargs for call in api.call_args_list], [{"cookie": cookie}, {}])
        for changed_about, anonymous, runtime in (
            ({**response, "runtime_build": {**response["runtime_build"], "source_revision": "a" * 40}}, {}, {}),
            ({**response, "source": {**response["source"], "authority": "spa"}}, {}, {}),
            ({**response, "source": {**response["source"], "observed_at": "unknownZ"}}, {}, {}),
            (response, {"runtime_build": {}}, {}),
            (response, {}, {"runtime_build": {}}),
        ):
            with self.subTest(about=changed_about, anonymous=anonymous, runtime=runtime), patch.object(
                installed, "api", side_effect=[(200, changed_about, {}), (401, anonymous, {})],
            ):
                with self.assertRaises(RuntimeError):
                    installed.verify_installed_about(PACKAGE, cookie, runtime)

    def test_fresh_trial_uploads_only_candidate_and_operator_guide_and_requires_candidate_phase(self):
        args = SimpleNamespace(
            operator_guide_fresh_install=True, distribution="ubuntu", release="24.04", arch="amd64", format="deb",
            virtio_serial_ssh=False, readonly_inputs=False, verify_restore_isolation=False, verify_restore_install=False,
            verify_post_upgrade_recovery=False, guest_python="python3", offline_ovs_debs=Path("ovs.json"),
            offline_ovs_debs_sha256="5" * 64, candidate_sha256=PACKAGE["sha256"],
        )
        digests = launcher.reviewed_guide_digests(args)
        self.assertEqual(digests, {rehearsal.OPERATOR_GUIDE: hashlib.sha256(OPERATOR).hexdigest()})
        host = {"distribution": "ubuntu", "release": "24.04", "arch": "amd64", "kernel": "fixture-kernel"}
        before = {**host, "machine_id": "fixture-machine", "boot_id": "fixture-boot"}
        initialized = rehearsal.initialize_from_guide(
            OPERATOR, PACKAGE, b"password", lambda *_args, **_options: SimpleNamespace(returncode=0), lambda _phase: None,
            phase=rehearsal.FRESH_INITIALIZATION_PHASE,
        )
        report = {
            "host": host, "format": "deb", "boot_id": "fixture-boot", "candidate": PACKAGE, "candidate_initialization": initialized,
            "candidate_scoped_token": expected_scoped_token(digests[rehearsal.OPERATOR_GUIDE]),
            "candidate_support_bundle": expected_support(digests[rehearsal.OPERATOR_GUIDE]),
            "candidate_about": dict(ABOUT_PROOF),
            "package_absent_before_install": True, "tls_verified": True, "healthz": 200, "readyz": 200, "runtime": 200,
            "local_login": 201, "current_session": 200, "ovs_version": "ovs-vswitchd (Open vSwitch) 3.3.0",
            "ovs_config_sha256": "6" * 64, "forwarding_samples": 3,
            "current_inventory": {"source": "ovsdb", "freshness": "fresh", "bridges": 1, "ports": 3, "interfaces": 3,
                                  "instance_generation": PAIR["id"], "ovsdb_root": STAGE["id"]},
        }
        with patch.object(launcher, "guest") as guest, patch.object(launcher, "upload") as upload:
            guest.return_value = SimpleNamespace(stdout=json.dumps(report).encode(), returncode=0)
            result = launcher.fresh_candidate_trial(Path("work"), 15500, args, "5" * 32, before, None, digests)
            self.assertEqual(result, report)
            targets = [call.args[4] for call in upload.call_args_list]
            self.assertIn(launcher.GUEST_ROOT + "/artifacts/candidate.deb", targets)
            self.assertFalse(any("/artifacts/prior." in name or rehearsal.BACKUP_GUIDE in name for name in targets))
            self.assertEqual(guest.call_args.kwargs["action"], "candidate-fresh-install")
            with patch.dict(report["candidate_scoped_token"], {"private_response": "unexpected"}):
                guest.return_value.stdout = json.dumps(report).encode()
                with self.assertRaisesRegex(RuntimeError, "noncanonical scoped token evidence"):
                    launcher.fresh_candidate_trial(Path("work"), 15500, args, "5" * 32, before, None, digests)
            for bad in (
                {"source_revision": "3" * 40}, {"version": "0.1.0"}, {"authority": "static"}, {"anonymous_status": 200},
            ):
                with self.subTest(about=bad), patch.dict(report["candidate_about"], bad):
                    guest.return_value.stdout = json.dumps(report).encode()
                    with self.assertRaisesRegex(RuntimeError, "fresh candidate About evidence differs"):
                        launcher.fresh_candidate_trial(Path("work"), 15500, args, "5" * 32, before, None, digests)
            unreported = {key: value for key, value in report.items() if key != "candidate_about"}
            guest.return_value.stdout = json.dumps(unreported).encode()
            with self.assertRaisesRegex(RuntimeError, "fresh candidate evidence does not match"):
                launcher.fresh_candidate_trial(Path("work"), 15500, args, "5" * 32, before, None, digests)
            initialized["phase"] = rehearsal.INITIALIZATION_PHASE
            guest.return_value.stdout = json.dumps(report).encode()
            with self.assertRaisesRegex(RuntimeError, "candidate-package-fresh-initialization"):
                launcher.fresh_candidate_trial(Path("work"), 15500, args, "5" * 32, before, None, digests)
