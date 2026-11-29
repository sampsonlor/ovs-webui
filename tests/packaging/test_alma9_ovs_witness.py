from dataclasses import replace
import unittest

import alma9_ovs_witness as fixture


FIRST = "f2ac2f4d-6c58-4e74-aca0-cd04aa9b4ea8"
AFTER = "cf48a135-0bbf-4a39-a883-4e09b8d8e8b0"
DIGESTS = {"ovsdb-server": "a" * 64, "ovs-vswitchd": "b" * 64}


def file(path, kind, label, inode, mode=0o700):
    return fixture.FileWitness(path=path, kind=kind, selinux_type=label, identity=(1, inode), uid=0, gid=0, mode=mode)


def boot(arch, boot_id):
    guest, private = (4, 1001), (4, 1002)
    processes = {}
    for number, (name, binding) in enumerate(fixture.DAEMONS.items(), 20):
        binary = file("/usr/sbin/" + name, "file", "openvswitch_exec_t", number, mode=0o755)
        identity = fixture.ProcessIdentity(pid=number, start_ticks=500, executable_id=binary.identity, netns=private,
                                           selinux_type="openvswitch_t", binding=binding)
        processes[name] = fixture.ProcessWitness(before=identity, after=identity, executable=binary, sha256=DIGESTS[name])
    return fixture.BootWitness(
        architecture=arch, native_machine=fixture.assets.NATIVE_ARCH[arch], distribution="almalinux", release="9.9",
        image_sha256=fixture.assets.IMAGE_SHA256[arch], fixture_nonce="a" * 32, machine_id="b" * 32, boot_id=boot_id,
        hostname="ovs-webui-package-ci-aaaaaaaa", userspace_enforcement="Enforcing", kernel_enforcement=1,
        ovs_package="3.3.4-107.el9", ovs_rpm_sha256=fixture.assets.OVS_SHA256[arch], policy_rpm_sha256=fixture.assets.POLICY_SHA256,
        guest_netns=guest, fixture_netns=private, runtime_fstype="tmpfs",
        state_directory=file(fixture.STATE, "directory", "openvswitch_rw_t", 1),
        runtime_directory=file(fixture.RUN, "directory", "openvswitch_var_run_t", 2),
        database=file(fixture.DATABASE, "file", "openvswitch_rw_t", 3, mode=0o600),
        sockets=tuple(file(path, "socket", "openvswitch_var_run_t", number) for number, path in enumerate(fixture.SOCKETS, 4)),
        processes=processes, configuration_sha256="f" * 64, forwarding_boot_id=boot_id,
    )


class AlmaOVSWitnessTests(unittest.TestCase):
    def test_both_exact_platforms_and_boots_pass_even_if_inode_numbers_are_reused(self):
        for arch in ("amd64", "arm64"):
            with self.subTest(arch=arch):
                before, after = boot(arch, FIRST), boot(arch, AFTER)
                self.assertEqual(before.sockets, after.sockets)
                got = fixture.verify_reboot(before, after, DIGESTS)
                self.assertEqual(got, {
                    "scope": fixture.SCOPE, "architecture": arch, "image_sha256": fixture.assets.IMAGE_SHA256[arch],
                    "boot_id_before": FIRST, "boot_id_after": AFTER, "selinux": "Enforcing", "ovs_package": "3.3.4-107.el9",
                    "ovs_rpm_sha256": fixture.assets.OVS_SHA256[arch], "policy_rpm_sha256": fixture.assets.POLICY_SHA256,
                    "ovs_configuration_sha256": "f" * 64, "private_namespace_verified": True, "recreated_runtime_verified": True,
                })

    def test_requires_both_native_enforcement_signals_and_exact_approved_source(self):
        witness = boot("amd64", FIRST)
        for change, error in [
            ({"userspace_enforcement": "Permissive"}, "Enforcing"),
            ({"kernel_enforcement": 0}, "Enforcing"),
            ({"kernel_enforcement": True}, "Enforcing"),
            ({"native_machine": "aarch64"}, "image or OVS packages"),
            ({"image_sha256": "0" * 64}, "image or OVS packages"),
            ({"ovs_package": "3.5.0-16.el9"}, "image or OVS packages"),
            ({"ovs_rpm_sha256": fixture.assets.OVS_SHA256["arm64"]}, "image or OVS packages"),
            ({"policy_rpm_sha256": "e" * 64}, "image or OVS packages"),
        ]:
            with self.subTest(change=change), self.assertRaisesRegex(ValueError, error):
                fixture.verify_boot(replace(witness, **change), DIGESTS)
        with self.assertRaisesRegex(ValueError, "daemon digests unavailable"):
            fixture.verify_boot(witness, {"ovs-vswitchd": DIGESTS["ovs-vswitchd"]})

    def test_rejects_process_races_wrong_path_labels_binding_and_namespaces(self):
        witness = boot("amd64", FIRST)
        process = witness.processes["ovs-vswitchd"]
        for altered in [
            replace(process, after=replace(process.after, start_ticks=501)),
            replace(process, after=replace(process.after, binding="unix:/run/openvswitch/db.sock")),
            replace(process, executable=replace(process.executable, path="/tmp/ovs-vswitchd")),
            replace(process, executable=replace(process.executable, selinux_type="bin_t")),
            replace(process, executable=replace(process.executable, mode=0o644)),
            replace(process, sha256=DIGESTS["ovsdb-server"]),
            replace(process, before=replace(process.before, selinux_type="unconfined_service_t"),
                    after=replace(process.after, selinux_type="unconfined_service_t")),
            replace(process, before=replace(process.before, netns=witness.guest_netns),
                    after=replace(process.after, netns=witness.guest_netns)),
            replace(process, before=replace(process.before, executable_id=(1, 111)),
                    after=replace(process.after, executable_id=(1, 111))),
        ]:
            with self.subTest(process=altered), self.assertRaisesRegex(ValueError, "unverified.*ovs-vswitchd"):
                fixture.verify_boot(replace(witness, processes={**witness.processes, "ovs-vswitchd": altered}), DIGESTS)
        with self.assertRaisesRegex(ValueError, "namespace is not private"):
            fixture.verify_boot(replace(witness, fixture_netns=witness.guest_netns), DIGESTS)

    def test_rejects_same_boot_foreign_guest_stale_forwarding_and_wrong_private_file_boundaries(self):
        before, after = boot("arm64", FIRST), boot("arm64", AFTER)
        for bad, error in [
            (before, "differs across reboot"),
            (replace(after, machine_id="e" * 32), "differs across reboot"),
            (replace(after, configuration_sha256="e" * 64), "differs across reboot"),
            (replace(after, forwarding_boot_id=FIRST), "boot-bound"),
            (replace(after, runtime_fstype="xfs"), "boot-bound"),
            (replace(after, state_directory=replace(after.state_directory, mode=0o750)), "directory or label"),
            (replace(after, database=replace(after.database, selinux_type="var_lib_t")), "file or label"),
            (replace(after, sockets=after.sockets[:-1]), "private socket set"),
            (replace(after, sockets=(*after.sockets[:-1], after.sockets[0])), "private socket set"),
            (replace(after, sockets=(*after.sockets[:-1], replace(after.sockets[-1], identity=after.sockets[0].identity))),
             "private socket set"),
            (replace(after, sockets=(replace(after.sockets[0], selinux_type="var_run_t"), *after.sockets[1:])), "socket or label"),
            (replace(after, sockets=(replace(after.sockets[0], kind="file"), *after.sockets[1:])), "socket or label"),
        ]:
            with self.subTest(error=error), self.assertRaisesRegex(ValueError, error):
                fixture.verify_reboot(before, bad, DIGESTS)
