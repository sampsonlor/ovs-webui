import hashlib
from pathlib import Path
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import guide_rehearsal as rehearsal
import guide_restore as restore
import lifecycle_vm as lifecycle
import qemu_lifecycle as qemu


DOCS = Path(__file__).resolve().parents[2] / "docs" / "implementation"
TLS_GUIDE = (DOCS / restore.TLS_GUIDE).read_bytes()
BACKUP_GUIDE = (DOCS / rehearsal.BACKUP_GUIDE).read_bytes()
PACKAGE = {"version": "0.1.1", "commit": "a" * 40, "sha256": "b" * 64}
ORIGIN = "https://127.0.0.1:18443"
CERTIFICATE = b"-----BEGIN CERTIFICATE-----\nZml4dHVyZQ==\n-----END CERTIFICATE-----\n"
STAGE = "10000000-0000-4000-8000-000000000004"
VALUES = {
    "$stage_id": STAGE,
    "$stage_root": "/private/sealed",
    "$destination_root": "/private/restored",
    "$manager_sha256": "a" * 64,
    "$web_sha256": "b" * 64,
    "$manager_auth_key": "/private/manager/auth.key",
    "$web_session_keys": "/private/web/session-keys",
    "$web_tls_keys": "/private/web/tls-keys",
    "$public_origin": ORIGIN,
}


class ManagedGuideTest(unittest.TestCase):
    def test_console_sequence_runs_as_exact_web_owner(self):
        calls = []

        def run(*argv, check):
            self.assertFalse(check)
            calls.append(argv)
            return SimpleNamespace(returncode=0, stdout=CERTIFICATE if argv[-1] == "--print-tls-certificate" else b"")

        stages = []
        report, certificate = restore.initialize_managed_tls(TLS_GUIDE, PACKAGE, ORIGIN, run, progress=stages.append)
        self.assertEqual(stages, [
            "managed-tls-bootstrap-started", "managed-tls-public-certificate-started",
            "managed-tls-session-rotation-started",
        ])
        self.assertEqual(certificate, CERTIFICATE)
        self.assertEqual([call[:4] for call in calls], [("runuser", "-u", rehearsal.ACCOUNT, "--")] * 3)
        self.assertEqual([call[9:] for call in calls], [
            ("--bootstrap-tls",), ("--print-tls-certificate",), ("--rotate-secret-key", "session"),
        ])
        self.assertTrue(all(call[4] == rehearsal.WEBD and call[8] == ORIGIN for call in calls))
        self.assertNotIn(ORIGIN, str(report))
        complete = {**report, "certificate_sha256": "c" * 64, "post_restart": restore.TLS_PROOF}
        digest = hashlib.sha256(TLS_GUIDE).hexdigest()
        self.assertEqual(restore.accept_managed_tls(digest, PACKAGE, complete), complete)
        with self.assertRaisesRegex(RuntimeError, "transcript differs"):
            restore.accept_managed_tls(digest, PACKAGE, {**complete, "key_sha256": "d" * 64})

    def test_host_exposes_only_exact_managed_stages_for_restore_preparation(self):
        log = (b"package fixture stage: managed-tls-bootstrap-started\n"
               b"package fixture stage: managed-tls-prior-session-started\n"
               b"package fixture stage: managed-tls-private-guest-output\n"
               b"package fixture stage: managed-tls-units-stopped private-guest-output\n"
               b"RuntimeError: private-guest-output\n")
        self.assertEqual(
            qemu.guest_failure("prepare-restore-isolation", log),
            "guest action prepare-restore-isolation failed (last stage: managed-tls-prior-session-started)",
        )
        self.assertEqual(qemu.guest_failure("exercise", log),
                         "guest action exercise failed (last stage: unreported)")

    def test_drift_different_origin_and_non_certificate_stay_closed(self):
        for guide, origin in (
            (TLS_GUIDE.replace(b"--rotate-secret-key session", b"--rotate-secret-key tls"), ORIGIN),
            (TLS_GUIDE, "https://example.invalid"),
        ):
            with self.assertRaises(RuntimeError):
                restore.initialize_managed_tls(guide, PACKAGE, origin, self.fail)
        with self.assertRaisesRegex(RuntimeError, "invalid public certificate"):
            restore.initialize_managed_tls(TLS_GUIDE, PACKAGE, ORIGIN,
                                           lambda *_, **__: SimpleNamespace(returncode=0, stdout=b"private"))

    def test_managed_restore_reads_exact_versioned_key_flags(self):
        commands = []

        def prepare(*argv, timeout):
            commands.extend(argv)
            return {"state": "offline-prepared"}

        replay = restore.Replay(BACKUP_GUIDE, managed_tls=True)
        replay.run("prepare", VALUES, prepare)
        self.assertEqual(commands[-8:], [
            "--restore-manager-auth-key", VALUES["$manager_auth_key"],
            "--restore-web-session-keys", VALUES["$web_session_keys"],
            "--restore-web-tls-keys", VALUES["$web_tls_keys"],
            "--restore-public-origin", ORIGIN,
        ])
        drift = BACKUP_GUIDE.replace(b'--restore-web-tls-keys "$web_tls_keys"', b'--restore-insecure "$web_tls_keys"')
        self.assertFalse(restore.Replay(drift).managed_tls)
        with self.assertRaisesRegex(RuntimeError, "reviewed guide fence"):
            restore.Replay(drift, managed_tls=True)

    def test_manager_key_custody_matches_the_packaged_state_directory(self):
        web_group = 491
        owner_identity = [0, web_group, 0o600, "example"]
        manager_key = lifecycle.DATABASES / "manager/auth.key"
        with (patch.object(Path, "lstat", return_value=SimpleNamespace(st_size=32, st_nlink=1)),
              patch.object(lifecycle, "file_identity", return_value=owner_identity) as identity,
              patch.object(lifecycle, "run", return_value=SimpleNamespace(returncode=1)) as run):
            self.assertEqual(lifecycle.managed_manager_key_state(web_group), owner_identity)
            run.assert_called_once_with("runuser", "-u", rehearsal.ACCOUNT, "--", "/usr/bin/test", "-r",
                                        manager_key, check=False)
            run.return_value = SimpleNamespace(returncode=0)
            with self.assertRaisesRegex(RuntimeError, "could access"):
                lifecycle.managed_manager_key_state(web_group)
            run.return_value = SimpleNamespace(returncode=1)
            for owner, group, mode in ((0, 0, 0o600), (0, web_group, 0o640), (501, web_group, 0o600)):
                identity.return_value = [owner, group, mode, "example"]
                with self.assertRaisesRegex(RuntimeError, "custody changed"):
                    lifecycle.managed_manager_key_state(web_group)

    def test_peer_verification_requires_the_exact_console_certificate(self):
        trust = Path("/private/disposable-console-cert.pem")
        with patch.object(lifecycle.ssl, "create_default_context") as default_context, patch.object(lifecycle.socket, "create_connection"):
            context = default_context.return_value
            connection = context.wrap_socket.return_value.__enter__.return_value
            connection.version.return_value = "TLSv1.3"
            connection.getpeercert.return_value = b"synthetic DER"
            lifecycle.verify_managed_peer(trust, hashlib.sha256(b"synthetic DER").hexdigest())
            default_context.assert_called_once_with(cafile=str(trust))
            self.assertEqual(context.wrap_socket.call_args.kwargs, {"server_hostname": "127.0.0.1"})
            with self.assertRaisesRegex(RuntimeError, "exact verified identity"):
                lifecycle.verify_managed_peer(trust, "0" * 64)

    def test_guest_binds_the_approved_tls_guide_to_its_exact_digest(self):
        digest = hashlib.sha256(TLS_GUIDE).hexdigest()
        with patch.object(lifecycle, "SCRIPT_DIR", DOCS), patch.object(lifecycle, "private_file", return_value=True):
            self.assertEqual(lifecycle.reviewed_guide(restore.TLS_GUIDE, digest), TLS_GUIDE)
            with self.assertRaisesRegex(RuntimeError, "guide bytes changed"):
                lifecycle.reviewed_guide(restore.TLS_GUIDE, "0" * 64)
            with self.assertRaisesRegex(RuntimeError, "invalid guide identity"):
                lifecycle.reviewed_guide("UNREVIEWED.md", digest)

    def test_admin_role_authority_is_retained_under_a_new_management_epoch(self):
        role = "10000000-0000-4000-8000-000000000009"
        user = {"id": STAGE, "username": "admin", "disabled": False, "role_ids": [role]}
        caps = ["inventory.read", "access.tls.manage", "access.roles.manage", "access.users.manage"]
        previous_epoch = "10000000-0000-4000-8000-000000000010"
        current_epoch = "10000000-0000-4000-8000-000000000011"
        session = {"principal_id": STAGE, "effective_capabilities": caps, "request_epochs": {"management": previous_epoch}}
        with patch.object(lifecycle, "api", return_value=(200, user, {})) as api:
            previous = lifecycle.managed_admin_authority("synthetic-cookie", STAGE, session, "explicit-trust.pem")
            api.assert_called_once_with(f"/api/v1/users/{STAGE}", cookie="synthetic-cookie", trusted_cert="explicit-trust.pem")
            lifecycle.verify_renewed_admin(previous, {**previous, "epoch": current_epoch})
            for altered in (previous, {**previous, "epoch": current_epoch, "roles": []},
                            {**previous, "epoch": current_epoch, "capabilities": []}):
                with self.assertRaisesRegex(RuntimeError, "roles, effective capabilities or management epoch"):
                    lifecycle.verify_renewed_admin(previous, altered)
            api.return_value = (200, {**user, "disabled": True}, {})
            with self.assertRaisesRegex(RuntimeError, "administrator authority"):
                lifecycle.managed_admin_authority("synthetic-cookie", STAGE, session, "explicit-trust.pem")

    def test_artifact_requires_exact_guides_and_independent_four_boots(self):
        candidate = PACKAGE
        prior = {"version": "0.1.0", "commit": "c" * 40, "sha256": "d" * 64}
        sha = lambda raw: hashlib.sha256(raw).hexdigest()
        boot = lambda number: f"10000000-0000-4000-8000-{number:012x}"
        operator = (DOCS / rehearsal.OPERATOR_GUIDE).read_bytes()
        before = rehearsal.evidence(sha(operator), prior, rehearsal.INITIALIZATION_PHASE)
        for template in rehearsal.INIT:
            rehearsal.report_step(before, template, 0)
        prepared = rehearsal.evidence(sha(BACKUP_GUIDE), candidate, rehearsal.PREPARATION_PHASE)
        for template in (rehearsal.ISOLATION, rehearsal.CREATE_WITH_OPTIONS, rehearsal.VERIFY, *rehearsal.STAGING):
            rehearsal.report_step(prepared, template, "verified")
        replay = restore.Replay(BACKUP_GUIDE, managed_tls=True)
        replay.completed = list(restore.ORDER)
        tls = rehearsal.evidence(sha(TLS_GUIDE), candidate, restore.TLS_PHASE)
        for template in restore.TLS_COMMANDS:
            rehearsal.report_step(tls, template, "verified")
        tls.update(certificate_sha256="e" * 64, post_restart=restore.TLS_PROOF)
        lifecycle_report = {"prior": prior, "candidate": candidate, "boot_id_before": boot(1), "boot_id_after": boot(2),
                            "host": {"distribution": "ubuntu", "release": "24.04", "arch": "amd64"}, "format": "deb"}
        report = {"lifecycle": lifecycle_report, "restore_install": {"before_boot_id": boot(3), "after_boot_id": boot(4)},
                  "image_sha256": "1" * 64, "ubuntu_ovs_debs_sha256": "2" * 64,
                  "operator_guide_preparation": {"initialization": before, "sealed_restore": prepared},
                  "operator_guide_restoration": replay.finish(candidate), "operator_guide_managed_tls": tls}
        static = {"lifecycle": {**lifecycle_report, "boot_id_before": boot(5), "boot_id_after": boot(6)},
                  "restore_install": {"before_boot_id": boot(7), "after_boot_id": boot(8)},
                  "operator_guide_fresh_install": {"boot_id": boot(9)}, "image_sha256": report["image_sha256"],
                  "ubuntu_ovs_debs_sha256": report["ubuntu_ovs_debs_sha256"]}
        self.assertEqual(restore.managed_guide_inputs(report, static, candidate["commit"], DOCS),
                         {rehearsal.OPERATOR_GUIDE: operator, rehearsal.BACKUP_GUIDE: BACKUP_GUIDE, restore.TLS_GUIDE: TLS_GUIDE})
        with self.assertRaisesRegex(RuntimeError, "same exact package pair"):
            restore.managed_guide_inputs(report, static, prior["commit"], DOCS)
        with self.assertRaisesRegex(RuntimeError, "separate four-boot guest"):
            restore.managed_guide_inputs(report, {**static, "operator_guide_fresh_install": {"boot_id": boot(4)}}, candidate["commit"], DOCS)
        with self.assertRaisesRegex(RuntimeError, "managed TLS transcript differs"):
            other = {**tls, "post_restart": {**restore.TLS_PROOF, "local_admin_role_authority_retained": False}}
            restore.managed_guide_inputs({**report, "operator_guide_managed_tls": other}, static, candidate["commit"], DOCS)

    def test_host_only_accepts_managed_tls_for_guided_noble_amd64(self):
        fixture = dict(distribution="ubuntu", release="24.04", arch="amd64", format="deb",
                       virtio_serial_ssh=False, readonly_inputs=False, verify_restore_isolation=True,
                       verify_restore_install=True, operator_guide_rehearsal=True, operator_guide_managed_tls=True)
        with patch.object(qemu, "guide_input", side_effect=lambda name: DOCS / name):
            self.assertEqual(qemu.reviewed_guide_digests(SimpleNamespace(**fixture))[restore.TLS_GUIDE],
                             hashlib.sha256(TLS_GUIDE).hexdigest())
            for change in ({"arch": "arm64"}, {"operator_guide_rehearsal": False}, {"operator_guide_fresh_install": True}):
                with self.assertRaises(RuntimeError):
                    qemu.reviewed_guide_digests(SimpleNamespace(**{**fixture, **change}))


if __name__ == "__main__":
    unittest.main()
