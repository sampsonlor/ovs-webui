import stat
import unittest
from types import SimpleNamespace
from unittest.mock import Mock, patch

import sysfs_vport_master_probe as probe


def symlink(inode, filesystem=10):
    return SimpleNamespace(st_mode=stat.S_IFLNK, st_ino=inode, st_dev=filesystem)


class MasterLinkIdentityTest(unittest.TestCase):
    def test_requires_a_symlink_and_positive_node_identity(self):
        self.assertEqual(probe.identity(symlink(20)), (10, 20))
        for invalid in (symlink(0), SimpleNamespace(st_mode=stat.S_IFDIR, st_ino=20, st_dev=10)):
            with self.assertRaisesRegex(probe.link.ProbeError, "MASTER_LINK_NOT_A_SYMLINK"):
                probe.identity(invalid)

    def test_requires_liveness_of_the_original_handle_and_distinct_node_on_same_mount(self):
        with patch.object(probe.os, "fstat", return_value=symlink(20)):
            probe.verify_replacement(99, (10, 20), (10, 21))
            for unproven in ((10, 20), (11, 21)):
                with self.assertRaisesRegex(probe.link.ProbeError, "MASTER_LINK_IDENTITY_DID_NOT_CHANGE"):
                    probe.verify_replacement(99, (10, 20), unproven)
        with patch.object(probe.os, "fstat", return_value=symlink(21)):
            with self.assertRaisesRegex(probe.link.ProbeError, "ORIGINAL_MASTER_DESCRIPTOR_CHANGED"):
                probe.verify_replacement(99, (10, 20), (10, 21))

    def test_refuses_to_change_mount_propagation_if_unshare_did_not_isolate(self):
        for namespaces in (((8, 2), (8, 1), (8, 2)), ((8, 2), (8, 1), (8, 1))):
            with patch.object(probe, "mount_namespace", side_effect=namespaces), \
                 patch.object(probe.os, "unshare", create=True), \
                 patch.object(probe.os, "CLONE_NEWNS", 0x20000, create=True), \
                 patch.object(probe.link, "run") as mount:
                with self.assertRaisesRegex(probe.link.ProbeError, "MOUNT_NAMESPACE_NOT_ISOLATED"):
                    with probe.private_sysfs():
                        self.fail("must withhold before the mount")
                mount.assert_not_called()

    def test_mounts_read_only_sysfs_at_a_temporary_path_in_the_new_namespace(self):
        with patch.object(probe, "mount_namespace", side_effect=((8, 2), (8, 1), (8, 3))), \
             patch.object(probe.os, "unshare", create=True), \
             patch.object(probe.os, "CLONE_NEWNS", 0x20000, create=True), \
             patch.object(probe.link, "run") as mount:
            with probe.private_sysfs() as sysfs:
                directory = str(sysfs.parent.parent)
                self.assertNotEqual(directory, "/sys")
                self.assertEqual(mount.call_args_list[0].args, ("mount", "-n", "--make-rprivate", "/"))
                self.assertEqual(mount.call_args_list[1].args,
                                 ("mount", "-n", "-t", "sysfs", "-o", "ro,nosuid,nodev,noexec",
                                  "sysfs", directory))
            self.assertEqual(mount.call_args_list[2].args, ("umount", "-n", "--", directory))

    def test_master_loss_only_accepts_an_actual_missing_path(self):
        with patch.object(probe, "master_link", side_effect=FileNotFoundError):
            probe.require_absent(Mock())
        with patch.object(probe, "master_link", side_effect=PermissionError):
            with self.assertRaises(PermissionError):
                probe.require_absent(Mock())


if __name__ == "__main__":
    unittest.main()
