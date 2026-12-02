import errno
import hashlib
import os
from pathlib import Path
import stat
from types import SimpleNamespace
import tempfile
import unittest
from unittest.mock import patch

import noble_stock_transition as transition
import noble_stock_writer_fence as fence


BOOT = "9f6f378b-21cf-43c5-9d08-438e1f9b5fa8"
PINS = {"recovery_sha256":"1"*64, "prior_sha256":"2"*64, "candidate_sha256":"3"*64, "status_sha256":"4"*64}


def witness():
    return {
        "scope":fence.SCOPE,"status":"verified-private-fixture","boot_id":BOOT,"overlay_sha256":"a"*64,
        "verified_reverse_recovery_sha256":PINS["recovery_sha256"],"canonical_published":False,
        "production_writer_fence_proven":False,"trusted_privileged_actors":fence.TRUSTED_PRIVILEGED_ACTORS,
        "filesystem":{"filesystem":"ext4","uuid":fence.FS_UUID,"bytes":fence.DEVICE_BYTES,
                      "outer_pid1_mount_visible":False,"linux_device":"252:48"},
        "unprivileged_denials":{"uid":65534,"caps":0,"read_sha256":PINS["candidate_sha256"],"write":"EACCES",
                               "rename":"EACCES","name_resolution_refused":"ELOOP"},
        "lease_conflicts":{"existing_fd":"EAGAIN","existing_mapping":"EAGAIN","competing_nonblocking_open":"EAGAIN",
                           "lease_break_observed":True,"publication_refused_after_conflict":True},
        "privileged_rename":{"same_content_replacement":True,"write_lease_remained":True,"name_identity_refused":True,
                             "supervised_peer_uid":0},
        "drift_refusals":{"same_inode_content_drift_refused":True,"replacement_parent_refused":True},
        "fixture_publication":{"no_replace_with_occupied_destination":"EEXIST","old_candidate_inode":100,"new_recovered_inode":101,
                               "candidate_old_fd_sha256":PINS["candidate_sha256"],"published_fixture_sha256":PINS["prior_sha256"],
                               "file_and_parent_fsynced":True},
    }


class PrivateFenceTests(unittest.TestCase):
    def test_fresh_blank_backing_volume_has_exact_device_serial_and_refuses_reuse(self):
        with tempfile.TemporaryDirectory() as folder, patch.object(fence, "DEVICE_BYTES", 8192):
            work = Path(folder)
            argv = fence.host_volume(work)
            self.assertEqual((work / fence.DISK).read_bytes(), bytes(8192))
            self.assertIn("serial=" + fence.SERIAL, argv[-1])
            self.assertNotIn("readonly", " ".join(argv))
            with self.assertRaises(FileExistsError):
                fence.host_volume(work)

    def test_nonzero_or_wrong_capacity_never_qualifies(self):
        with tempfile.TemporaryDirectory() as folder, patch.object(fence, "DEVICE_BYTES", 2<<20):
            path = Path(folder) / "volume"
            with path.open("wb") as stream:
                stream.truncate(fence.DEVICE_BYTES)
            with path.open("rb") as stream:
                fence.confirm_blank_fd(stream.fileno())
            with path.open("r+b") as stream:
                stream.seek(1234)
                stream.write(b"x")
            with path.open("rb") as stream, self.assertRaisesRegex(ValueError, "not blank"):
                fence.confirm_blank_fd(stream.fileno())
            with path.open("wb") as stream:
                stream.truncate(fence.DEVICE_BYTES+1)
            with path.open("rb") as stream, self.assertRaisesRegex(ValueError, "larger capacity"):
                fence.confirm_blank_fd(stream.fileno())

    def test_refuses_to_format_when_device_identity_or_blank_check_fails(self):
        with (patch.object(fence, "blank_device", side_effect=ValueError("serial differs")),
              patch.object(fence.install, "command") as native):
            with self.assertRaisesRegex(ValueError, "serial differs"):
                with fence.ext4_volume(Path("/unused")):
                    self.fail("unexpected mount")
            native.assert_not_called()

    def test_only_mountinfo_for_exact_device_counts_and_bounds_apply(self):
        normal = b"12 4 252:16 / / rw,relatime - ext4 /dev/vda rw\n"
        fixture = b"20 12 252:48 / /mnt/ovs-db-writer-fence rw,nosuid,nodev,noexec,relatime - ext4 /dev/vdd rw\n"
        rows = fence.mount_rows(normal+fixture,"252:48")
        self.assertEqual(len(rows),1)
        self.assertEqual((rows[0][3],rows[0][4]), (b"ext4", b"/dev/vdd"))
        self.assertEqual(len(fence.mount_rows(normal+fixture+fixture,"252:48")),2)
        with self.assertRaisesRegex(ValueError, "unexpected guest mountinfo"):
            fence.mount_rows(b"\0","252:48")

    def test_leaf_syntax_no_external_aliases(self):
        self.assertEqual(fence.safe_leaf("live.db"),b"live.db")
        for bad in ("../live.db","/var/lib/openvswitch/conf.db","live.db\0", "dir/live.db","root"):
            with self.assertRaisesRegex(ValueError, "bounded fixture name"):
                fence.safe_leaf(bad)

    def test_same_length_different_inode_and_mode_change_fail_the_name_gate(self):
        match = SimpleNamespace(st_dev=44,st_ino=17,st_uid=0,st_gid=0,st_mode=stat.S_IFREG|0o444,st_nlink=1,
                                st_size=16,st_mtime_ns=400,st_ctime_ns=800)
        planned = fence.stamp_leaf(match)
        with patch.object(fence.os,"fstat",return_value=match), patch.object(fence.os,"stat",return_value=match):
            self.assertTrue(fence.leaf_still_named(2,"live.db",3,planned))
        for fields in ({"st_ino":18},{"st_ctime_ns":801},{"st_mode":stat.S_IFREG|0o666},{"st_nlink":2}):
            different = SimpleNamespace(**{**vars(match),**fields})
            with patch.object(fence.os,"fstat",return_value=match), patch.object(fence.os,"stat",return_value=different):
                self.assertFalse(fence.leaf_still_named(2,"live.db",3,planned))

    def test_unprivileged_and_privileged_control_peers_have_separate_fixed_credentials(self):
        ordinary = fence.peer_args("unprivileged")
        trusted = fence.peer_args("supervised-rename")
        self.assertIn("--reuid=65534",ordinary)
        self.assertNotIn("--reuid=65534",trusted)
        for argv in (ordinary,trusted):
            self.assertIn("--no-new-privs",argv)
            self.assertIn("--clear-groups",argv)
            self.assertIn("--bounding-set=-all",argv)

    def test_no_restore_validity_means_no_guest_writer_action(self):
        with patch.object(transition,"call_guest") as call:
            evidence = fence.from_verified_reverse(Path("/unused"),None,"a"*32,{},{"status":"dispatch-unknown"})
            self.assertEqual(evidence["status"],"reverse-prerequisite-not-verified")
            call.assert_not_called()

    def test_same_bytes_new_candidate_inode_refuses_to_prepare_the_disk(self):
        old = {"inode":42,"sha256":PINS["candidate_sha256"]}
        intent = fence.transition.json_bytes({"candidate_stamp":old})
        proof = {"scope":"isolated-native-noble-stock-reverse-recovery","status":"verified","boot_id":BOOT,
                 "canonical_published":False,"transaction":{"after_status_sha256":PINS["status_sha256"]},
                 "restored":{"fresh_file_sha256":PINS["prior_sha256"],"fresh_file_inode":43},
                 "prior_database_sha256":PINS["prior_sha256"],"candidate_database_sha256":PINS["candidate_sha256"],
                 "forward_intent_sha256":fence.apt.digest(intent)}
        raw = fence.transition.json_bytes(proof)
        pins = {**PINS,"recovery_sha256":fence.apt.digest(raw)}
        with (patch.object(transition.media,"private_directory"), patch.object(transition,"fence_status"),
              patch.object(transition,"confirm_closed_native_db"), patch.object(fence,"read_regular",side_effect=[raw,intent]),
              patch.object(fence.apt,"read_status",return_value=(None,b"status")),
              patch.object(fence.apt,"digest",side_effect=lambda value: PINS["status_sha256"] if value==b"status" else hashlib.sha256(value).hexdigest()),
              patch.object(transition,"observed_db",return_value={**old,"inode":49}),
              patch.object(fence.apt,"read_bounded") as read_payload):
            with self.assertRaisesRegex(ValueError,"source inode changed"):
                fence.recovery_sources({"boot_id":BOOT},pins)
            read_payload.assert_not_called()

    def test_guest_guard_occurs_before_writer_fence_device_inspection(self):
        with (patch.object(transition,"guard",side_effect=ValueError("bad guest")),
              patch.object(fence,"blank_device") as native):
            with self.assertRaisesRegex(ValueError,"bad guest"):
                transition.guest_phase("verify-writer-fence","nonce",{}, {})
            native.assert_not_called()

    def test_report_refuses_production_claim_or_falsified_lease_case(self):
        identity = {"boot_id":BOOT,"overlay_sha256":"a"*64}
        evidence = witness()
        self.assertIs(fence.check_report(evidence,identity,PINS),evidence)
        with self.assertRaisesRegex(ValueError,"scope"):
            fence.check_report({**evidence,"production_writer_fence_proven":True},identity,PINS)
        evidence["privileged_rename"]["write_lease_remained"] = False
        with self.assertRaisesRegex(ValueError,"trusted peer"):
            fence.check_report(evidence,identity,PINS)

    def test_expected_os_refusal_is_not_substitutable_for_unexpected_io_error(self):
        def fail(code):
            raise OSError(code,"injected")
        self.assertEqual(fence.error_number(lambda: fail(errno.EEXIST),{errno.EEXIST},"no-replace"),"EEXIST")
        with self.assertRaisesRegex(ValueError,"unexpected error"):
            fence.error_number(lambda: fail(errno.EIO),{errno.EEXIST},"no-replace")


if __name__ == "__main__":
    unittest.main()
