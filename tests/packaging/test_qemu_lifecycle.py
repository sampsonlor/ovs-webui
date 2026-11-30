import ast
import hashlib
import io
import json
import os
import socket
from pathlib import Path
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

import qemu_lifecycle as runner


class QEMULifecycleTests(unittest.TestCase):
    def test_restore_install_requires_four_boots_and_two_exact_reconciliations(self):
        ids = [f"00000000-0000-4000-8000-{index:012d}" for index in range(1, 10)]
        boots = [{"boot_id": identity} for identity in ids[:4]]
        retained = {"previous_generation": ids[4], "generation": ids[5], "ovsdb_root": ids[7],
                    "review_sha256": "a" * 64, "forwarding_verified": True, "wrong_review_refused": True}
        fresh = {**retained, "generation": ids[6], "ovsdb_root": ids[8], "review_sha256": "b" * 64}
        proof = {
            "before_boot_id": ids[2], "after_boot_id": ids[3], "mixed_pair_survived_reboot": True,
            "mixed_pair_abort_restored_original": True, "installed_pair_matches_review": True, "lost_advance_report_recovered": True,
            "install_retry_verified": True,
            "original_directory_metadata_restored": True, "old_browser_session_revoked": True, "old_api_token_revoked": True,
            "operator_authenticated_with_restored_pair": True, "fresh_confdb_same_names_new_identities": True,
            "retained": retained, "fresh": fresh,
        }
        self.assertEqual(runner.accept_restore_install(proof, *boots), proof)
        bad = ({"before_boot_id": ids[1]}, {"after_boot_id": ids[2]}, {"mixed_pair_abort_restored_original": 1},
               {"fresh": {**fresh, "ovsdb_root": retained["ovsdb_root"]}},
               {"fresh": {**fresh, "generation": retained["generation"]}},
               {"fresh": {**fresh, "review_sha256": retained["review_sha256"]}},
               {"fresh": {**fresh, "wrong_review_refused": False}},
               {"retained": {**retained, "forwarding_verified": False}})
        for change in bad:
            with self.subTest(change=change), self.assertRaises(RuntimeError):
                runner.accept_restore_install({**proof, **change}, *boots)

    def test_restore_custody_requires_every_reboot_and_release_observation(self):
        proof = {"ownership_survived_reboot": True, "web_access_denied_while_held": True, "original_metadata_restored": True,
                 "lease_conflict_refused_before_pending": True, "release_retry_verified": True}
        self.assertEqual(runner.accept_restore_custody(proof), proof)
        for key in proof:
            with self.subTest(missing=key), self.assertRaises(RuntimeError):
                runner.accept_restore_custody({name: value for name, value in proof.items() if name != key})
        with self.assertRaises(RuntimeError):
            runner.accept_restore_custody({**proof, "release_retry_verified": 1})

    def test_restore_isolation_requires_an_independent_boot_and_complete_witness(self):
        first, second, third = ({"boot_id": boot} for boot in ("first", "second", "third"))
        proof = {"before_boot_id": "second", "after_boot_id": "third", "persistent_masks": True,
                 "pending_marker_preserved": True, "closed_database_pair_preserved": True, "ovs_forwarding": True}
        self.assertEqual(runner.accept_restore_isolation(proof, first, second, third), proof)
        for change in ({"after_boot_id": "second"}, {"persistent_masks": False}, {"ovs_forwarding": 1}, {"unknown": True}):
            with self.subTest(change=change), self.assertRaises(RuntimeError):
                runner.accept_restore_isolation({**proof, **change}, first, second, third)
        with self.assertRaises(RuntimeError):
            runner.accept_restore_isolation({**proof, "after_boot_id": "first"}, first, second, first)

    def test_guest_readiness_timeout_distinguishes_pinned_ssh_and_authenticated_probe(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            (work / "serial.log").write_bytes(b"cloud-init v. 25.1 using datasource: DataSourceNoCloud /private/log\n")
            vm = SimpleNamespace(poll=lambda: None)
            private = b"/private/host-key"
            attempts = [subprocess.CompletedProcess([], 255, b"", b"Host key verification failed. " + private),
                        subprocess.CompletedProcess([], 1, b"", b"package fixture readiness: root-user\n"
                                                    b"package fixture readiness: seeded-hostname\n" + private)]
            with patch.object(runner, "guest", side_effect=attempts), patch.object(runner.time, "sleep"), \
                    patch.object(runner.time, "monotonic", side_effect=[0, 1, 2, 3]), self.assertRaises(RuntimeError) as error:
                args = SimpleNamespace(boot_timeout=3, guest_python="/usr/bin/python3", distribution="debian", release="13", arch="arm64")
                runner.wait_guest(vm, work, 35487, args, "ignored")
            self.assertEqual(str(error.exception), "did not observe a pinned guest SSH and systemd identity within the boot budget "
                             "(readiness=seeded-hostname,ssh-host-key, serial=cloud-init-nocloud)")

    def test_noble_arm64_ssh_probe_uses_bounded_handshake_and_redacts_progress(self):
        options = runner.ssh_arguments(35487)
        self.assertIn("ConnectTimeout=4", options)
        self.assertIn("StrictHostKeyChecking=yes", options)
        self.assertIn("HostKeyAlgorithms=ssh-ed25519", options)
        self.assertNotIn("-v", options)
        traced = runner.ssh_arguments(35487, readiness=True)
        self.assertIn("-v", traced)
        self.assertIn("ConnectTimeout=12", traced)

        result = subprocess.CompletedProcess([], 255, b"",
            b"debug1: Connection established.\ndebug1: Remote protocol version 2.0, remote software version private-version\n"
            b"debug1: SSH2_MSG_KEXINIT received\ndebug1: Host 'private-host' is known and matches the ED25519 host key.\n"
            b"debug1: SSH2_MSG_NEWKEYS received\nConnection timed out /private/path\n")
        timed_out = subprocess.TimeoutExpired("ssh", 1, stderr=b"debug1: Connection established.\n"
                                                                       b"Authenticated to partial using \"publickey\".")
        with tempfile.TemporaryDirectory() as directory, \
                patch.object(runner, "guest", side_effect=[result, timed_out]) as guest, patch.object(runner.time, "sleep"), \
                patch.object(runner.time, "monotonic", side_effect=[0, 1, 2, 67, 68, 69, 70, 70]), \
                self.assertRaises(RuntimeError) as error:
            args = SimpleNamespace(distribution="ubuntu", release="24.04", arch="arm64", boot_timeout=70, guest_python="python3")
            runner.wait_guest(SimpleNamespace(poll=lambda: None), Path(directory), 35487, args, "ignored")
        self.assertEqual([call.kwargs["timeout"] for call in guest.call_args_list], [30, 1])
        self.assertTrue(all(call.kwargs["readiness"] for call in guest.call_args_list))
        self.assertTrue(all(call.args[2][-1] == "fresh-guest" for call in guest.call_args_list))
        self.assertIn("ssh-progress=newkeys-received", str(error.exception))
        self.assertNotIn("private", str(error.exception))

    def test_exercise_host_timeout_surfaces_exact_schema_stage_without_guest_text(self):
        raw = (b"package fixture stage: schema-prior-probe-ready\n"
               b"package fixture stage: schema-prior-probe-refusal-verified /private/probe\n"
               b"package fixture stage: schema-forwarding-witness-clean")
        with patch.object(runner, "command", side_effect=subprocess.TimeoutExpired(["/private/ssh"], 900, stderr=raw)), \
                self.assertRaises(RuntimeError) as error:
            runner.guest(Path("work"), 35487, ["/private/guest-command"], action="exercise")
        self.assertEqual(str(error.exception), "guest action exercise failed (last stage: schema-prior-probe-ready, "
                         "deadline: host-ssh-command)")

    def test_serial_upload_reports_timeout_and_never_reconnects_or_replays(self):
        raw = (b'Authenticated to fixture using "publickey".\n'
               b'debug1: Sending command: private-path\npackage fixture stage: upload-opened\n')
        port = runner.SerialEndpoint(22222, 1234, runner.SERIAL_BEFORE_BOOT)
        with (patch.object(runner, "command", side_effect=subprocess.TimeoutExpired(["ssh"], 180, stderr=raw)) as cmd,
              patch.object(runner.time, "sleep") as wait):
            with self.assertRaises(RuntimeError) as error:
                runner.guest(Path("work"), port, ["private-path"], action="upload-input")
        self.assertEqual(str(error.exception), "guest action upload-input failed (last stage: upload-opened, "
                         "deadline: host-ssh-command, ssh-progress: remote-command-request)")
        wait.assert_not_called()
        cmd.assert_called_once()
        argv = cmd.call_args.args[0]
        self.assertIn("ProxyCommand=/usr/bin/false", argv)
        self.assertIn("ProxyUseFdpass=no", argv)
        self.assertIn(runner.SERIAL_BEFORE_BOOT, argv)
        self.assertNotIn("ControlMaster=auto", argv)
        self.assertNotIn("-E", argv)

    def test_restore_install_fourth_boot_has_its_own_admitted_serial_control_socket(self):
        port = runner.SerialEndpoint(22222, 1234, runner.SERIAL_INSTALL_BOOT)
        boot = runner.ssh_arguments(port, readiness=True, boot_probe=True)
        resumed = runner.ssh_arguments(port)
        self.assertEqual(boot[boot.index("-S") + 1], "serial-install.sock")
        self.assertEqual(resumed[resumed.index("-S") + 1], "serial-install.sock")
        self.assertIn("ControlMaster=auto", boot)
        self.assertIn("ControlMaster=no", resumed)
        with self.assertRaisesRegex(RuntimeError, "invalid serial boot control socket"):
            runner.ssh_arguments(runner.SerialEndpoint(22222, 1234, "other.sock"))

    def test_readiness_categories_only_report_complete_allowlisted_information(self):
        prefix = b"package fixture readiness: root-user\n"
        later = b"package fixture readiness: guest-os-release\n"
        self.assertEqual(runner.readiness_category(prefix + later + b"Connection closed\n", "unknown"), "guest-os-release")
        self.assertEqual(runner.readiness_category(b"Permission denied (publickey).\n", "unknown"), "ssh-public-key-authentication")
        self.assertEqual(runner.readiness_category(b"prefixed " + prefix, "unknown"), "unknown")
        self.assertEqual(runner.readiness_category(prefix + bytes(runner.QEMU_LOG_TAIL), "unknown"), "unknown")
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            self.assertEqual(runner.serial_readiness(work), "missing-or-empty")
            (work / "serial.log").write_bytes(b"No bootable device\nLinux version 6.12\n")
            self.assertEqual(runner.serial_readiness(work), "linux-kernel")
            (work / "serial.log").write_bytes(b"Linux version 6.12\n" + b"x" * runner.QEMU_LOG_TAIL + b"\nKernel panic - not syncing\n")
            self.assertEqual(runner.serial_readiness(work), "kernel-panic")

    def test_seed_console_marker_survives_later_output_without_attributing_it_to_reboot(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            serial = work / "serial.log"
            marker = runner.SEED_CONSOLE_MARKER
            vm = SimpleNamespace(poll=lambda: None)
            params = SimpleNamespace(boot_timeout=3, guest_python="python3", distribution="debian", release="13", arch="arm64")
            for previous in (None, {"boot_id": "previous"}):
                with self.subTest(previous=previous):
                    serial.write_bytes(marker + b"\r\n" + runner.BOOT_CONSOLE_PREFIX + b"snapshot-observing\n" +
                                       runner.BOOT_CONSOLE_PREFIX + b"nic-present\n" +
                                       runner.BOOT_CONSOLE_PREFIX + b"ipv4-absent\n" +
                                       runner.BOOT_CONSOLE_PREFIX + b"port22-unknown /private/address\n")

                    def noisy_attempt(*_, **__):
                        serial.write_bytes(b"/private/cloud.log\n" + b"x" * runner.QEMU_LOG_TAIL +
                                           b"\ncloud-init v. 25.1\n")
                        return subprocess.CompletedProcess([], 255, b"", b"Connection timed out\n")

                    with patch.object(runner, "guest", side_effect=noisy_attempt), patch.object(runner.time, "sleep"), \
                            patch.object(runner.time, "monotonic", side_effect=[0, 1, 3]), self.assertRaises(RuntimeError) as error:
                        runner.wait_guest(vm, work, 35487, params, "ignored", previous=previous)
                    self.assertIn("readiness=ssh-transport-timeout, serial=cloud-init", str(error.exception))
                    self.assertEqual("seed=seed-consumed" in str(error.exception), previous is None)
                    self.assertEqual("guest-snapshot=ipv4-absent,nic-present,snapshot-observing" in str(error.exception),
                                     previous is None)
                    self.assertNotIn("port22-unknown", str(error.exception))
                    self.assertNotIn("/private", str(error.exception))

    def test_seed_console_marker_requires_a_complete_exact_line(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            serial = work / "serial.log"
            marker = runner.SEED_CONSOLE_MARKER
            for contents in (marker, b"prefixed " + marker + b"\n", b"prefixed\r" + marker + b"\n",
                             marker + b" /private/key\n"):
                serial.write_bytes(contents)
                self.assertNotIn(marker, runner.console_lines(work))
            serial.write_bytes(marker + b"\r\n")
            self.assertIn(marker, runner.console_lines(work))

    def test_guest_boot_snapshot_checks_ipv4_on_the_exact_nic_and_port22_listen_state(self):
        probe = {"__name__": "test_probe"}
        exec(runner.GUEST_BOOT_SNAPSHOT, probe)
        mac, ip = runner.GUEST_NETWORK_MAC, runner.GUEST_SSH_IP
        other = {"address": "00:00:00:00:00:00", "addr_info": [{"family": "inet", "local": ip}]}
        target = {"address": mac}
        with patch.object(subprocess, "run") as read_network:
            for links, expected in (([other], ("nic-absent", "ipv4-absent")),
                                    ([other, target], ("nic-present", "ipv4-absent")),
                                    ([dict(target, addr_info=other["addr_info"])], ("nic-present", "ipv4-present")),
                                    ([], ("nic-absent", "ipv4-absent"))):
                read_network.return_value = SimpleNamespace(stdout=json.dumps(links).encode())
                self.assertEqual(probe["observe_network"](mac, ip), expected)
            read_network.side_effect = OSError
            self.assertEqual(probe["observe_network"](mac, ip), ("nic-unknown", "ipv4-unknown"))
        header = b"  sl local_address rem_address st\n"
        connecting = header + b" 0: 00000000:0016 0100007F:ABCD 01\n"
        listener = header + b" 0: 00000000000000000000000000000000:0016 00000000000000000000000000000000:0000 0A\n"
        for tables, expected in (((connecting, listener), "port22-listening"),
                                 ((connecting, header), "port22-closed"),
                                 ((b"x" * ((64 << 10) + 1), header), "port22-unknown")):
            with patch.dict(probe, {"open": lambda path, _mode: io.BytesIO(tables[path.endswith("6")])}):
                self.assertEqual(probe["observe_listener"](), expected)

    def test_noble_loopback_banner_demands_exact_complete_bounded_openssh_identification(self):
        probe = {"__name__": "test_probe"}
        exec(runner.GUEST_BOOT_SNAPSHOT, probe)
        examples = (
            ([b"SSH-2.0-Open", b"SSH_9.6p1 Ubuntu-3ubuntu13.19\r\n"], "loopback-banner-observed"),
            ([b"SSH-2.0-OpenSSH_9.6", b""], "loopback-banner-invalid"),
            ([b"SSH-2.0-OpenSSH_\x00\r\n"], "loopback-banner-invalid"),
            ([b"HTTP/1.1 200 OK\r\n"], "loopback-banner-invalid"),
            ([b"x" * 255], "loopback-banner-invalid"),
            (TimeoutError(), "loopback-banner-timeout"),
        )
        for chunks, expected in examples:
            with self.subTest(expected=expected):
                connection = Mock()
                connection.__enter__ = Mock(return_value=connection)
                connection.__exit__ = Mock(return_value=False)
                connection.recv.side_effect = chunks
                with patch.object(socket, "create_connection", return_value=connection) as connect:
                    self.assertEqual(probe["observe_loopback_banner"](), expected)
                    connect.assert_called_once_with(("127.0.0.1", 22), timeout=3)
                self.assertTrue(all(0 < call.args[0] <= 255 for call in connection.recv.call_args_list))
                connection.send.assert_not_called()
        # Kernel sockets exercise the real receive path while the fixture
        # connector remains pinned to the guest loopback address and port.
        client, server = socket.socketpair()
        with client, server:
            server.sendall(b"SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13.19\r\n")
            with patch.object(socket, "create_connection", return_value=client):
                self.assertEqual(probe["observe_loopback_banner"](), "loopback-banner-observed")

        for exception, expected in ((ConnectionRefusedError(), "loopback-banner-refused"),
                                    (PermissionError(), "loopback-banner-unavailable")):
            with self.subTest(expected=expected), patch.object(socket, "create_connection", side_effect=exception):
                self.assertEqual(probe["observe_loopback_banner"](), expected)

    def test_bootcmd_launch_closes_all_standard_streams_and_reports_spawn_errors(self):
        seed = {"__name__": "test_seed"}
        exec(runner.GUEST_SEED_CONSOLE, seed)
        for error, state in ((None, b"snapshot-scheduled"), (PermissionError("/private/python"), b"snapshot-unavailable")):
            observed = []
            with patch.dict(seed, {"emit_console": observed.append}), patch.object(subprocess, "Popen", side_effect=error) as spawn:
                seed["launch_snapshot"]()
            spawn.assert_called_once_with(
                ["/usr/bin/python3", "-I", "-B", "-c", runner.GUEST_BOOT_SNAPSHOT, runner.GUEST_NETWORK_MAC, runner.GUEST_SSH_IP],
                start_new_session=True, close_fds=True, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            )
            self.assertEqual(observed, [runner.SEED_CONSOLE_MARKER, runner.BOOT_CONSOLE_PREFIX + state])

    def test_guest_snapshot_marks_observation_only_after_delay_and_arms_deadline(self):
        probe = {"__name__": "test_probe"}
        exec(runner.GUEST_BOOT_SNAPSHOT, probe)
        order = []
        fake = {"emit_console": order.append,
                "time": SimpleNamespace(sleep=lambda seconds: order.append(("sleep", seconds))),
                "signal": SimpleNamespace(alarm=lambda seconds: order.append(("alarm", seconds))),
                "observe_network": lambda *_: ("nic-present", "ipv4-absent"),
                "observe_listener": lambda: "port22-closed",
                "observe_key": lambda: "ed25519-key-present"}
        with patch.dict(probe, fake):
            probe["collect_snapshot"](runner.GUEST_NETWORK_MAC, runner.GUEST_SSH_IP)
        self.assertEqual(order, [("sleep", 55), ("alarm", 12), *(
            runner.BOOT_CONSOLE_PREFIX + state for state in (
                b"snapshot-observing", b"nic-present", b"ipv4-absent", b"port22-closed", b"ed25519-key-present"))])

    def test_qemu_early_exit_uses_only_allowlisted_stderr_and_status(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            log = work / "qemu.log"
            for status, stderr, expected in (
                (1, b"qemu-system-aarch64: -drive if=pflash,file=/private/vars.fd: Could not open\n",
                 "exit=1, category=firmware-flash"),
                (1, b"qemu-system-x86_64: Could not set up host forwarding rule '/private/address'\n",
                 "exit=1, category=host-ssh-forwarding"),
                (1, b"qemu-system-aarch64: failed to load seccomp syscall filter in kernel: private\n",
                 "exit=1, category=seccomp-initialization"),
                (-9, b"unexpected /private/token\n", "signal=9, category=unclassified"),
                (1, b"guest output: qemu-system-aarch64: invalid option /private/token\n",
                 "exit=1, category=unclassified"),
                (1, None, "exit=1, category=diagnostic-unavailable"),
            ):
                if stderr is None:
                    log.unlink()
                else:
                    log.write_bytes(stderr)
                with self.subTest(expected=expected), self.assertRaises(RuntimeError) as error:
                    runner.wait_guest(SimpleNamespace(poll=lambda: status), work, 35487,
                                      SimpleNamespace(boot_timeout=1, distribution="ubuntu", release="24.04", arch="arm64"), "ignored")
                self.assertEqual(str(error.exception), f"QEMU exited before guest readiness ({expected})")

    def test_debian_grub_boot_title_remains_distinct_from_linux_readiness(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            serial = work / "serial.log"
            for title in (b"Booting Debian GNU/Linux", b"Booting 'Debian GNU/Linux'"):
                serial.write_bytes(title + b"\r\n/private/fixture/path\n")
                self.assertEqual(runner.serial_readiness(work), "grub-debian-handoff")
                serial.write_bytes(title + b"\r\nLinux version 6.12\n")
                self.assertEqual(runner.serial_readiness(work), "linux-kernel")

    def test_only_debian_amd64_adds_vga_without_changing_host_presentation(self):
        for arch, firmware in (("amd64", False), ("arm64", True)):
            baseline = runner.qemu_arguments(arch, 35487, firmware)
            for distribution in runner.DISTRO:
                with self.subTest(arch=arch, distribution=distribution):
                    args = runner.qemu_arguments(arch, 35487, firmware, distribution=distribution)
                    screen = (arch, distribution) == ("amd64", "debian")
                    self.assertEqual("VGA" in args, screen)
                    for flag, value in (("-display", "none"), ("-serial", "file:serial.log")):
                        self.assertEqual(args[args.index(flag) + 1], value)
                    if screen:
                        self.assertEqual(args, baseline + ["-device", "VGA"])
                    else:
                        self.assertEqual(args, baseline)

    def test_launched_qemu_creates_only_owner_accessible_transport_files(self):
        vm = Mock(poll=Mock(return_value=0))
        with tempfile.TemporaryDirectory() as directory, patch.object(runner.subprocess, "Popen", return_value=vm) as start:
            with runner.launched(["qemu-system-aarch64"], Path(directory)) as launched_vm:
                self.assertIs(launched_vm, vm)
        self.assertEqual(start.call_args.kwargs["umask"], 0o077)
        vm.terminate.assert_not_called()

    def test_startup_classification_discards_truncated_line_preceding_tail(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            log = work / "qemu.log"
            partial = b"qemu-system-aarch64: invalid option\n"
            padded = partial + b"untagged text".ljust(runner.QEMU_LOG_TAIL - len(partial), b"x")
            log.write_bytes(b"non-QEMU prefix " + padded)
            self.assertEqual(runner.qemu_startup_category(work), "unclassified")
            log.write_bytes(padded + b"\nqemu-system-aarch64: Could not open 'overlay.qcow2'\n")
            self.assertEqual(runner.qemu_startup_category(work), "virtual-disk")

    def test_guest_linux_identity_parser_accepts_literal_fields_and_rejects_ambiguity(self):
        with tempfile.TemporaryDirectory() as directory:
            release = Path(directory) / 'os-release'
            for blob, expected in ((b'ID="almalinux"\nVERSION_ID="9.9"\nID_LIKE="rhel fedora"\n', ('almalinux', '9.9')),
                                   (b"ID=debian\nVERSION_ID='13'\n", ('debian', '13')),
                                   (b'VERSION_ID="24.04"\nID=ubuntu\n', ('ubuntu', '24.04'))):
                release.write_bytes(blob)
                self.assertEqual(runner.read_guest_os_release(release), dict(zip(("ID", "VERSION_ID"), expected)))
            for blob in (b'ID=almalinux\nVERSION_ID="9.9"\nID=debian\n', b'ID =almalinux\nVERSION_ID=9.9\n',
                         b'ID=almalinux\nVERSION_ID="9.9\'\n', b'ID=almalinux\nVERSION_ID=$(uname)\n',
                         b'ID=almalinux\nVERSION_ID=9.9\0\n', b'ID=almalinux\n', b'x' * 16385):
                release.write_bytes(blob)
                with self.subTest(value=blob[:70]), self.assertRaises(ValueError):
                    runner.read_guest_os_release(release)

    def test_generic_guest_code_uses_python_39_syntax(self):
        sources = [runner.GUEST_PROBE, runner.GUEST_PREPARE, runner.GUEST_PUT, runner.GUEST_SEED_CONSOLE]
        sources.extend((runner.REPO / path).read_text(encoding="utf-8") for path in (
            "tests/packaging/lifecycle_vm.py", "tests/packaging/guest_os_release.py",
            "tests/packaging/provision_dummy_ovs.py", "packaging/build_artifacts.py"))
        for source in sources:
            ast.parse(source, feature_version=(3, 9))
        self.assertNotIn("freedesktop_os_release", runner.GUEST_PROBE)

    def test_verified_private_copy_rejects_changed_bytes_and_non_raw_image(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            image = root / "input"
            blob = b"\0" * (1 << 20) + b"fixture"
            image.write_bytes(blob)
            checksum = hashlib.sha256(blob).hexdigest()
            runner.copy_verified(image, root / "copy", checksum, len(blob), sparse=True)
            self.assertEqual((root / "copy").read_bytes(), blob)
            self.assertEqual(image.read_bytes(), blob)
            image.write_bytes(blob[:-1] + b"x")
            with self.assertRaisesRegex(RuntimeError, "SHA-256 differs"):
                runner.copy_verified(image, root / "changed", checksum, len(blob), sparse=True)
            with self.assertRaisesRegex(RuntimeError, "size or type"):
                runner.copy_verified(image, root / "too-large", checksum, len(blob) - 1)
            image.write_bytes(b"QFI\xfbtest")
            with self.assertRaisesRegex(RuntimeError, "must be raw"):
                runner.copy_verified(image, root / "qcow", hashlib.sha256(image.read_bytes()).hexdigest(), 8, sparse=True)
            if hasattr(os, "mkfifo"):
                name = root / "fifo"
                os.mkfifo(name)
                with self.assertRaisesRegex(RuntimeError, "size or type"):
                    runner.copy_verified(name, root / "fifo-copy", checksum, len(blob))

    def test_architectures_only_use_private_overlay_restricted_loopback_and_seed(self):
        for arch, binary, firmware in (("amd64", "qemu-system-x86_64", False), ("arm64", "qemu-system-aarch64", True)):
            with self.subTest(arch=arch):
                args = runner.qemu_arguments(arch, 35487, firmware)
                self.assertEqual(args[0], binary)
                self.assertIn("user,id=ssh,restrict=on,ipv6=off,hostfwd=tcp:127.0.0.1:35487-10.0.2.15:22", args)
                self.assertIn("virtio-net-pci,netdev=ssh,romfile=,mac=52:54:00:12:34:56", args)
                self.assertIn("virtio-blk-pci,drive=disk,bootindex=1", args)
                self.assertIn("if=none,id=disk,file=overlay.qcow2,format=qcow2", args)
                self.assertIn("if=none,id=seed,file=seed.iso,format=raw,readonly=on", args)
                self.assertNotIn("base.raw", " ".join(args))
                self.assertNotIn("-virtfs", args)
                self.assertEqual(firmware, "if=pflash,file=firmware-code.fd,format=raw,readonly=on" in args)
        with self.assertRaises(RuntimeError):
            runner.qemu_arguments("arm64", 35487, False)
        with self.assertRaises(RuntimeError):
            runner.qemu_arguments("amd64", 22, False)

    def test_seed_pins_fresh_server_key_and_restricts_client(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            calls = []

            def fake_command(args, cwd):
                self.assertEqual(cwd, work)
                calls.append(args)
                if args[0] == "ssh-keygen":
                    file = args[-1]
                    (cwd / file).write_text(f"{file}-private\n")
                    (cwd / (file + ".pub")).write_text(f"ssh-ed25519 {file}-public\n")

            with patch.object(runner, "command", side_effect=fake_command):
                runner.make_seed(work, "a" * 32, 35487)
            payload = json.loads((work / "user-data").read_text().split("\n", 1)[1])
            self.assertEqual(payload["users"][0]["ssh_authorized_keys"], ["restrict ssh-ed25519 client-key-public"])
            self.assertEqual(payload["ssh_keys"]["ed25519_private"], "guest-key-private\n")
            self.assertFalse(payload["ssh_pwauth"])
            self.assertNotIn("client-key-private", json.dumps(payload))
            self.assertNotIn("bootcmd", payload)
            self.assertEqual((work / "known-hosts").read_text(), "[127.0.0.1]:35487 ssh-ed25519 guest-key-public\n")
            self.assertEqual(calls[-1], ["cloud-localds", "--filesystem", "iso9660", "seed.iso", "user-data", "meta-data"])
            self.assertNotIn("dsmode:", (work / "meta-data").read_text())
            self.assertFalse((work / "network-config").exists())
            with patch.object(runner, "command", side_effect=fake_command):
                runner.make_seed(work, "a" * 32, 35487, package_network=True)
            payload = json.loads((work / "user-data").read_text().split("\n", 1)[1])
            self.assertEqual(payload["bootcmd"], [["python3", "-I", "-B", "-c", runner.GUEST_SEED_CONSOLE]])
            self.assertNotIn("systemd-run", payload["bootcmd"][0][-1])
            self.assertEqual(calls[-1], ["cloud-localds", "--filesystem", "iso9660", "--network-config=network-config",
                                         "seed.iso", "user-data", "meta-data"])
            self.assertEqual((work / "meta-data").read_text().splitlines(), [
                f"instance-id: ovs-package-{'a' * 32}", "local-hostname: ovs-webui-package-ci-aaaaaaaa",
                "dsmode: local",
            ])
            network = json.loads((work / "network-config").read_text())
            self.assertEqual(network, {"version": 1, "config": [{
                "type": "physical", "name": "pkgci0", "mac_address": "52:54:00:12:34:56",
                "subnets": [{"type": "static", "address": "10.0.2.15", "netmask": "255.255.255.0"}],
            }]})
            options = runner.ssh_arguments(35487)
            for option in ("StrictHostKeyChecking=yes", "IdentityAgent=none", "ProxyCommand=none", "ForwardAgent=no"):
                self.assertIn(option, options)
            self.assertEqual(options[-1], "root@127.0.0.1")
            self.assertNotIn("write_files", payload)
            self.assertNotIn("runcmd", payload)
            with patch.object(runner, "command", side_effect=fake_command):
                runner.make_seed(work, "a" * 32, 35487, package_network=True, loopback_banner=True)
            payload = json.loads((work / "user-data").read_text().split("\n", 1)[1])
            self.assertEqual(payload["bootcmd"],
                             [["python3", "-I", "-B", "-c", runner.GUEST_SEED_CONSOLE, "loopback-banner"]])

    def test_guest_witness_demands_same_machine_and_changed_boot(self):
        nonce = "a" * 32
        before = {"hostname": "ovs-webui-package-ci-aaaaaaaa", "distribution": "debian", "release": "13", "arch": "arm64",
                  "machine_id": "1" * 32, "boot_id": "1a1a1a1a-1234-4334-9334-123414141414"}
        check = lambda info, previous: runner.check_guest(info, nonce, "arm64", "debian", "13", previous)
        self.assertTrue(check(before, None))
        self.assertFalse(check(before, before))
        self.assertTrue(check(dict(before, boot_id="2a1a1a1a-1234-4334-9334-123414141414"), before))
        for key, value in (("machine_id", "2" * 32), ("arch", "amd64"), ("release", "12"), ("hostname", "unknown")):
            with self.subTest(field=key), self.assertRaises(RuntimeError):
                check(dict(before, **{key: value}), before)
        for source in (runner.GUEST_PROBE, runner.GUEST_PREPARE, runner.GUEST_PUT):
            compile(source, "guest command", "exec")

    def test_report_requires_exact_boot_package_and_forwarding_evidence(self):
        args = SimpleNamespace(image_sha256="c", prior_sha256="d", candidate_sha256="e", format="deb", verify_post_upgrade_recovery=False)
        host = {"distribution": "debian", "arch": "amd64", "release": "13"}
        before, after = dict(host, boot_id="before"), dict(host, boot_id="after")
        result = dict(host=host, format="deb", prior={"sha256": "d"}, candidate={"sha256": "e"}, candidate_file="candidate.deb",
                      boot_id_before="before", boot_id_after="after", ovs_config_sha256="ovs", ovs_processes=[],
                      boot_ovs_processes=[], ovs_version="test", stages=list(runner.LIFECYCLE_STAGES), forwarding_samples=5, boot_forwarding=True,
                      manager_schema_compatibility="prior-refused-newer-schema", configuration="private", credentials="private")
        report = runner.accept_report(args, before, after, result)
        self.assertEqual(report["lifecycle"]["boot_id_after"], "after")
        for key in ("configuration", "credentials"):
            self.assertNotIn(key, report["lifecycle"])
        for changed in (dict(boot_id_after="before"), dict(prior={"sha256": "different"}),
                        dict(format="tar"), dict(boot_forwarding=False), dict(forwarding_samples=0)):
            with self.assertRaises(RuntimeError):
                runner.accept_report(args, before, after, dict(result, **changed))
        for changed in (dict(stages=[]), dict(host=dict(host, arch="arm64")), dict(manager_schema_compatibility="unknown")):
            with self.assertRaisesRegex(RuntimeError, "incomplete lifecycle evidence"):
                runner.accept_report(args, before, after, dict(result, **changed))
        qualified = dict(result, post_upgrade_recovery=runner.POST_UPGRADE_RECOVERY)
        with self.assertRaisesRegex(RuntimeError, "unexpected post-upgrade recovery evidence"):
            runner.accept_report(args, before, after, qualified)
        args.verify_post_upgrade_recovery = True
        with self.assertRaisesRegex(RuntimeError, "missing exact post-upgrade recovery evidence"):
            runner.accept_report(args, before, after, result)
        self.assertEqual(runner.accept_report(args, before, after, qualified)["lifecycle"]["post_upgrade_recovery"],
                         runner.POST_UPGRADE_RECOVERY)

    def test_failed_guest_reports_only_the_fixed_action_and_last_exact_marker(self):
        raw = (b"package fixture stage: ovs-baseline-verified\n"
               b"package fixture stage: prior-installed\n"
               b"package fixture stage: unknown-private-stage\n"
               b"prefix package fixture stage: reinstall-verified\n"
               b"package fixture stage: candidate-upgrade-verified /private/path\n")
        failure = subprocess.CompletedProcess([], 7, b"private stdout", raw)
        with patch.object(runner, "command", return_value=failure) as command:
            with self.assertRaises(RuntimeError) as error:
                runner.guest(Path("work"), 35487, ["/private/guest-command"], action="exercise")
            self.assertEqual(str(error.exception), "guest action exercise failed (last stage: prior-installed, exit: 7)")
            with self.assertRaisesRegex(RuntimeError, "^invalid guest action$"):
                runner.guest(Path("work"), 35487, ["private"], action="private action")
            self.assertEqual(command.call_count, 1)
        timeout = subprocess.TimeoutExpired("/private/guest-command", 1, output=b"private stdout",
                                            stderr=b"package fixture stage: reboot-identity-verified\nprivate stderr")
        with patch.object(runner, "command", side_effect=timeout):
            with self.assertRaises(RuntimeError) as error:
                runner.guest(Path("work"), 35487, ["private"], action="verify-reboot")
            self.assertEqual(str(error.exception), "guest action verify-reboot failed (last stage: reboot-identity-verified)")
        self.assertEqual(runner.guest_failure("exercise", b"private stderr"),
                         "guest action exercise failed (last stage: unreported)")

    def test_failed_fixture_classification_retains_only_known_stage_and_category(self):
        log = (b"package fixture stage: ovs-fixture-inputs-verified\n"
               b"package fixture stage: ovs-fixture-db-listening\n"
               b"package fixture category: fixture-tool-loader-abi\n"
               b"package fixture category: /private/unknown\n"
               b"package fixture stage: /private/unknown\n")
        self.assertEqual(runner.guest_failure("start-ovs-fixture", log),
                         "guest action start-ovs-fixture failed "
                         "(last stage: ovs-fixture-db-listening, category: fixture-tool-loader-abi)")
        domains = (b"package fixture category: fixture-selinux-domain-init-to-init\n"
                   b"package fixture category: fixture-selinux-domain-private-to-init\n")
        self.assertEqual(runner.guest_failure("start-ovs-fixture", domains), "guest action start-ovs-fixture failed "
                         "(last stage: unreported, category: fixture-selinux-domain-init-to-init)")
        self.assertEqual(runner.guest_failure("exercise", b"package fixture stage: prior-artifact-verified\n"),
                         "guest action exercise failed (last stage: prior-artifact-verified)")
        apt_log = (b"package fixture stage: prior-install-started\n"
                   b"package fixture stage: prior-apt-local-access-error\n"
                   b"package fixture stage: private/archive.deb\n")
        self.assertEqual(runner.guest_failure("exercise", apt_log),
                         "guest action exercise failed (last stage: prior-apt-local-access-error)")

    def test_reports_bounded_apt_errors_only_for_a_failed_exercise(self):
        log = (b"package fixture stage: prior-apt-failed\n"
               b"package fixture apt status: 100\n"
               b"package fixture apt error: E: Problem executing scripts DPkg::Post-Invoke [redacted]\n"
               b"package fixture apt error: E: failed to open /private/guest\n"
               b"package fixture apt error: E: Sub-process returned an error code\n")
        self.assertEqual(runner.guest_failure("exercise", log),
                         "guest action exercise failed (last stage: prior-apt-failed, apt exit: 100, "
                         "apt errors: E: Problem executing scripts DPkg::Post-Invoke [redacted] | "
                         "E: Sub-process returned an error code)")
        self.assertEqual(runner.guest_failure("verify-reboot", log),
                         "guest action verify-reboot failed (last stage: prior-apt-failed)")

    def test_native_rpm_guest_failure_retains_only_reviewed_post_transaction_stage(self):
        log = (b"alma native RPM stage: transaction-returned\n"
               b"alma native RPM stage: post-ovsdb-server-loader-abi\n"
               b"alma native RPM stage: /private/unreviewed\n"
               b"private native loader stderr\n")
        self.assertEqual(runner.guest_failure("stage-native-ovs-rpms", log),
                         "guest action stage-native-ovs-rpms failed (last stage: post-ovsdb-server-loader-abi)")

    def test_exercise_transfers_exact_inputs_and_reboots_only_after_guest_evidence(self):
        args = SimpleNamespace(format="rpm", guest_python="python3.11", prior_sha256="prior-digest", candidate_sha256="candidate-digest",
                               verify_post_upgrade_recovery=False)
        guest_identity = {"machine_id": "machine", "boot_id": "current-boot"}
        work, port, nonce = Path("work"), 35487, "a" * 32
        with patch.object(runner, "guest") as guest, patch.object(runner, "upload") as upload:
            guest.side_effect = [None, None, SimpleNamespace(stdout=b'{"boot_id_before":"current-boot"}'), SimpleNamespace(returncode=255)]
            prefix = runner.exercise(work, port, args, nonce, guest_identity)
        self.assertEqual(prefix, ["env", "OVS_WEBUI_PACKAGE_VM=1", "python3.11", "-I", "-B", runner.GUEST_HARNESS])
        self.assertEqual([call.args[2] for call in upload.call_args_list], ["python3.11"] * 6)
        self.assertEqual(upload.call_args_list[1].args[4], runner.GUEST_ROOT + "/launcher/tests/packaging/guest_os_release.py")
        self.assertEqual([call.args[-1] for call in upload.call_args_list[-2:]], ["prior-digest", "candidate-digest"])
        self.assertEqual(guest.call_args_list[0].args[2][-3:], [nonce, "machine", "current-boot"])
        self.assertEqual(guest.call_args_list[1].args[2][-4:], [runner.GUEST_OVS, "install", "--nonce", nonce])
        self.assertEqual(guest.call_args_list[3].args[2], ["systemctl", "--no-block", "reboot"])
        with patch.object(runner, "guest") as guest, patch.object(runner, "upload"):
            guest.side_effect = [None, None, SimpleNamespace(stdout=b'{"boot_id_before":"other-boot"}')]
            with self.assertRaisesRegex(RuntimeError, "boot evidence differs"):
                runner.exercise(work, port, args, nonce, guest_identity)
            self.assertEqual(guest.call_count, 3)
        args.format, args.verify_post_upgrade_recovery = "deb", True
        with patch.object(runner, "guest") as guest, patch.object(runner, "upload"):
            guest.side_effect = [None, None, SimpleNamespace(stdout=b'{"boot_id_before":"current-boot"}')]
            with self.assertRaisesRegex(RuntimeError, "missing exact post-upgrade recovery evidence"):
                runner.exercise(work, port, args, nonce, guest_identity)
            self.assertEqual(guest.call_args.args[2][-1], "--verify-post-upgrade-recovery")
            self.assertEqual(guest.call_count, 3)

    def test_distros_only_qualify_matching_native_formats_and_tar(self):
        self.assertTrue(runner.release_supported("ubuntu", "24.04", "deb"))
        self.assertTrue(runner.release_supported("ubuntu", "24.04", "tar"))
        self.assertTrue(runner.release_supported("debian", "13", "tar"))
        self.assertTrue(runner.release_supported("rocky", "9.7", "rpm"))
        self.assertTrue(runner.release_supported("almalinux", "9", "rpm"))
        self.assertFalse(runner.release_supported("ubuntu", "24.04", "rpm"))
        self.assertFalse(runner.release_supported("debian", "12", "deb"))
        self.assertFalse(runner.release_supported("rocky", "10.0", "rpm"))


if __name__ == "__main__":
    unittest.main()
