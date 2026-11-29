import ast
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

import qemu_lifecycle as runner


class QEMULifecycleTests(unittest.TestCase):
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
        private = runner.NobleARM64SSH(35487)
        options = runner.ssh_arguments(private)
        self.assertIn("KexAlgorithms=curve25519-sha256", options)
        self.assertIn("ConnectTimeout=12", options)
        self.assertIn("StrictHostKeyChecking=yes", options)
        self.assertIn("HostKeyAlgorithms=ssh-ed25519", options)
        self.assertNotIn("-v", options)
        self.assertIn("-v", runner.ssh_arguments(private, readiness=True))
        self.assertIn("ConnectTimeout=4", runner.ssh_arguments(35487, readiness=True))
        self.assertNotIn("-v", runner.ssh_arguments(35487, readiness=True))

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
            runner.wait_guest(SimpleNamespace(poll=lambda: None), Path(directory), private, args, "ignored")
        self.assertEqual([call.kwargs["timeout"] for call in guest.call_args_list], [65, 1])
        self.assertTrue(all(call.kwargs["readiness"] for call in guest.call_args_list))
        self.assertTrue(all(call.args[2][-1] == "private-ssh-socket" for call in guest.call_args_list))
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
                                      SimpleNamespace(boot_timeout=1), "ignored")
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
                    if (arch, distribution) == ("amd64", "debian"):
                        self.assertEqual(args, baseline + ["-device", "VGA"])
                        for flag, value in (("-display", "none"), ("-serial", "file:serial.log")):
                            self.assertEqual(args[args.index(flag) + 1], value)
                    else:
                        self.assertEqual(args, baseline)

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
        sources = [runner.GUEST_PROBE, runner.GUEST_PREPARE, runner.GUEST_PUT, runner.GUEST_SEED_CONSOLE,
                   runner.GUEST_NOBLE_ARM64_SSH_FIXTURE]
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
                runner.make_seed(work, "a" * 32, 35487, package_network=True, private_ssh_socket=True)
            narrowed = json.loads((work / "user-data").read_text().split("\n", 1)[1])
            self.assertNotIn("write_files", narrowed)
            self.assertNotIn("runcmd", narrowed)
            self.assertEqual(narrowed["bootcmd"], [["python3", "-I", "-B", "-c", runner.seed_console_program(
                runner.GUEST_NOBLE_ARM64_SSH_FIXTURE, ("restrict ssh-ed25519 client-key-public",))]])
            narrowed["bootcmd"] = payload["bootcmd"]
            self.assertEqual(narrowed, payload)
            with self.assertRaisesRegex(RuntimeError, "requires the isolated package network"):
                runner.make_seed(work, "a" * 32, 35487, private_ssh_socket=True)

    def test_private_listener_applies_only_to_noble_arm64(self):
        for distro, release, arch, expected in (("ubuntu", "24.04", "arm64", True),
                                                ("ubuntu", "24.04", "amd64", False),
                                                ("ubuntu", "26.04", "arm64", False),
                                                ("debian", "13", "arm64", False),
                                                ("almalinux", "9.9", "arm64", False)):
            args = SimpleNamespace(distribution=distro, release=release, arch=arch)
            self.assertEqual(runner.narrow_noble_arm64_ssh(args), expected)

    def test_noble_arm64_qemu_changes_only_the_private_forward_and_fixture_nic_offloads(self):
        ordinary = runner.qemu_arguments("arm64", 35487, True, distribution="ubuntu")
        dedicated = runner.qemu_arguments("arm64", 35487, True, distribution="ubuntu", private_ssh_socket=True)
        self.assertEqual([(before, after) for before, after in zip(ordinary, dedicated) if before != after], [(
            "user,id=ssh,restrict=on,ipv6=off,hostfwd=tcp:127.0.0.1:35487-10.0.2.15:22",
            "user,id=ssh,restrict=on,ipv6=off,hostfwd=tcp:127.0.0.1:35487-10.0.2.15:22022",
        ), (
            "virtio-net-pci,netdev=ssh,romfile=,mac=52:54:00:12:34:56",
            "virtio-net-pci,netdev=ssh,romfile=,mac=52:54:00:12:34:56"
            ",csum=off,guest_csum=off,gso=off,guest_tso4=off,guest_tso6=off,guest_ecn=off,guest_ufo=off,"
            "host_tso4=off,host_tso6=off,host_ecn=off,host_ufo=off,guest_uso4=off,guest_uso6=off,host_uso=off",
        )])
        for arch, distribution in (("arm64", "debian"), ("amd64", "ubuntu"), ("arm64", "almalinux")):
            with self.assertRaisesRegex(RuntimeError, "unsupported private SSH fixture guest"):
                runner.qemu_arguments(arch, 35487, arch == "arm64", distribution=distribution, private_ssh_socket=True)

    def test_private_ssh_configuration_uses_only_seed_public_key_and_no_forwarding(self):
        config = dict(line.split(" ", 1) for line in runner.NOBLE_ARM64_SSH_CONFIG.splitlines())
        self.assertEqual(config["ListenAddress"], "10.0.2.15:22022")
        self.assertEqual(config["HostKey"], "/etc/ssh/ssh_host_ed25519_key")
        self.assertEqual(config["KexAlgorithms"], "curve25519-sha256")
        self.assertEqual(config["AuthorizedKeysFile"], "/root/.ssh/authorized_keys")
        self.assertNotIn("Include", config)
        self.assertEqual(config["UsePAM"], "yes")
        self.assertEqual(config["AuthenticationMethods"], "publickey")
        for key in ("PasswordAuthentication", "KbdInteractiveAuthentication", "AllowTcpForwarding",
                    "AllowAgentForwarding", "X11Forwarding", "PermitTunnel", "PermitTTY"):
            self.assertEqual(config[key], "no")
        probe = {"__name__": "test_probe"}
        exec(runner.GUEST_NOBLE_ARM64_SSH_FIXTURE, probe)
        key = "restrict ssh-ed25519 synthetic-public"
        for contents, valid in ((b"# comment\n" + key.encode() + b" fixture\n", True),
                                (key.encode() + b"\nssh-ed25519 second-key\n", False),
                                (b"ssh-ed25519 synthetic-public\n", False), (b"x" * 4097, False)):
            os_api = SimpleNamespace(O_RDONLY=0, O_NOFOLLOW=1, O_CLOEXEC=2, O_NONBLOCK=4,
                                     open=Mock(return_value=7), fdopen=Mock(return_value=io.BytesIO(contents)))
            with patch.dict(probe, {"os": os_api, "trusted": Mock()}):
                if valid:
                    probe["require_seed_keys"](key)
                else:
                    with self.assertRaisesRegex(RuntimeError, "exact fixture client key"):
                        probe["require_seed_keys"](key)
            os_api.open.assert_called_once_with("/root/.ssh/authorized_keys", 7)

    def test_private_sshd_starts_a_systemd_owned_listener_with_bounded_diagnostics(self):
        probe = {"__name__": "test_probe"}
        exec(runner.GUEST_NOBLE_ARM64_SSH_FIXTURE, probe)
        prefix = runner.BOOT_CONSOLE_PREFIX
        expected_path = runner.NOBLE_ARM64_SSH_CONFIG_PATH
        verified = (b"private-sshd-config-verified",)
        accepted = verified + (b"private-sshd-unit-accepted",)
        listening = accepted + (b"private-sshd-listening",)
        for key_error, config_status, startup, running, banner, expected in (
                (OSError("/private/key"), 0, None, True, True, (b"private-sshd-keys-unavailable",)),
                (None, 1, None, True, True, (b"private-sshd-config-invalid",)),
                (None, 0, OSError("/private/exe"), True, True, verified + (b"private-sshd-exec-failed",)),
                (None, 0, subprocess.TimeoutExpired("private service", 23), True, True,
                 verified + (b"private-sshd-unit-start-failed",)),
                (None, 0, None, False, True, accepted + (b"private-sshd-start-failed", b"private-ssh-banner-unavailable")),
                (None, 0, None, True, False, listening + (b"private-ssh-banner-unavailable",)),
                (None, 0, None, True, True, listening + (b"private-ssh-banner-present",))):
            with self.subTest(expected=expected):
                messages = []
                clock = SimpleNamespace(monotonic=Mock(side_effect=[0, 9, 10, 38]), sleep=Mock())
                validate = subprocess.CompletedProcess([], config_status)
                run_result = startup if startup is not None else subprocess.CompletedProcess([], 0)
                self_banner = Mock(return_value=banner)
                with (patch.dict(probe, {"time": clock, "signal": SimpleNamespace(alarm=Mock()), "emit_console": messages.append,
                                         "require_seed_keys": Mock(side_effect=key_error), "private_config": Mock(return_value=expected_path),
                                         "prepare_private_pam": Mock(), "private_sshd_running": Mock(return_value=running),
                                         "private_ssh_listening": Mock(return_value=True), "inspect_local_banner": self_banner}),
                      patch.object(subprocess, "run", side_effect=[validate, run_result]) as command):
                    probe["start_private_sshd"]("synthetic")
                self.assertEqual(messages, [prefix + marker for marker in expected])
                if not key_error:
                    self.assertEqual(command.call_args_list[0].args[0], ["/usr/sbin/sshd", "-t", "-f", expected_path])
                if b"private-sshd-unit-accepted" in expected:
                    launch = command.call_args_list[1]
                    self.assertEqual(launch.args[0][:6], [
                        "/usr/bin/systemd-run", "--quiet", "--no-ask-password", "--expand-environment=no",
                        "--unit=ovs-webui-package-ssh.service", "--service-type=exec",
                    ])
                    self.assertEqual(launch.args[0][-11:], [
                        "--", "/usr/bin/unshare", "--mount", "--propagation", "private", "--", "/usr/bin/python3",
                        "-I", "-B", "-c", runner.GUEST_NOBLE_ARM64_PAM_EXEC,
                    ])
                    self.assertTrue(launch.kwargs["check"])
                if b"private-sshd-listening" in expected:
                    self.assertEqual(self_banner.call_count, 1 if banner else 3)
                else:
                    self_banner.assert_not_called()

    def test_noble_listener_requires_the_exact_daemon_owned_by_its_unit(self):
        probe = {}
        exec(runner.GUEST_PRIVATE_SSH_CHECK, probe)
        for pid, owned, expected in ((b"187\n", True, True), (b"187\n", False, False),
                                     (b"0\n", True, False), (b"1\n", True, False),
                                     (b"2\n5\n", True, False)):
            with self.subTest(pid=pid, owned=owned):
                result = subprocess.CompletedProcess([], 0, stdout=pid)
                with (patch.object(subprocess, "run", return_value=result) as query,
                      patch.object(runner.os.path, "samefile", return_value=owned) as file):
                    self.assertEqual(probe["private_sshd_running"](), expected)
                query.assert_called_once_with(
                    ["/usr/bin/systemctl", "show", "--property=MainPID", "--value", runner.NOBLE_ARM64_SSH_UNIT],
                    capture_output=True, check=True, timeout=5,
                )
                if pid == b"187\n":
                    file.assert_called_once_with("/proc/187/exe", "/usr/sbin/sshd")
                else:
                    file.assert_not_called()

    def test_noble_private_pam_retains_auth_account_and_required_session_lines(self):
        probe = {"__name__": "test_probe"}
        exec(runner.GUEST_NOBLE_ARM64_SSH_FIXTURE, probe)
        prune = probe["private_pam_profile"]
        required = (b"# unchanged comments\n@include common-auth\n@include common-account\n@include common-session\n"
                    b"account required pam_nologin.so\nsession required pam_loginuid.so\nsession required pam_limits.so\n")
        first = b"session    optional pam_motd.so motd=/run/motd.dynamic\n"
        second = b"session\toptional\tpam_motd.so noupdate\n"
        self.assertEqual(prune("sshd", required + first + second), required)
        with self.assertRaisesRegex(RuntimeError, "callbacks differ"):
            prune("sshd", required + first.replace(b"optional", b"required") + second)
        with self.assertRaisesRegex(RuntimeError, "includes differ"):
            prune("sshd", required.replace(b"@include common-auth\n", b"") + first + second)
        session = b"session [default=1] pam_permit.so\nsession requisite pam_deny.so\nsession required pam_unix.so\n"
        self.assertEqual(prune("common-session", session + b"session optional pam_systemd.so\n"), session)
        with self.assertRaisesRegex(RuntimeError, "callbacks differ"):
            prune("common-session", session + b"session optional pam_systemd.so debug\n")

    def test_private_pam_copy_cannot_mount_in_default_namespace_or_start_writable(self):
        probe = {"__name__": "test_probe"}
        exec(runner.GUEST_NOBLE_ARM64_PAM_EXEC, probe)
        for shared, read_only in ((True, True), (False, False), (False, True)):
            messages = []
            def same_file(first, _second):
                return shared if first == "/proc/self/ns/mnt" else True
            os_api = SimpleNamespace(geteuid=lambda: 0, path=SimpleNamespace(samefile=same_file), ST_RDONLY=1,
                                     statvfs=lambda _path: SimpleNamespace(f_flag=int(read_only)), execv=Mock())
            with patch.dict(probe, {"os": os_api, "emit_console": messages.append}), patch.object(subprocess, "run") as mount:
                status = probe["run_bound_sshd"]()
            if shared or not read_only:
                self.assertEqual(status, 1)
                self.assertEqual(messages, [runner.BOOT_CONSOLE_PREFIX + b"private-sshd-pam-mount-failed"])
                os_api.execv.assert_not_called()
                self.assertEqual(mount.call_count, 0 if shared else 2)
            else:
                self.assertEqual(mount.call_count, 4)
                self.assertEqual(messages, [runner.BOOT_CONSOLE_PREFIX + b"private-sshd-pam-isolated"])
                self.assertEqual(mount.call_args_list[0].args[0], ["/usr/bin/mount", "--bind", "--",
                                                                runner.NOBLE_ARM64_SSH_RUNTIME + "/pam-sshd", "/etc/pam.d/sshd"])
                self.assertEqual(mount.call_args.args[0], ["/usr/bin/mount", "-o", "remount,bind,ro", "--",
                                                           "/etc/pam.d/common-session"])
                os_api.execv.assert_called_once_with("/usr/sbin/sshd", ["/usr/sbin/sshd", "-D", "-e", "-f",
                                                                       runner.NOBLE_ARM64_SSH_CONFIG_PATH])

    def test_private_ssh_listener_requires_active_exact_ipv4_and_excludes_other_binds(self):
        namespace = {}
        exec(runner.GUEST_PRIVATE_SSH_CHECK, namespace)
        expected_row = b"LISTEN 0 4096 10.0.2.15:22022 0.0.0.0:*\n"
        any_row = b"LISTEN 0 4096 [::]:22022 [::]:*\n"
        for output, expected in ((expected_row, True), (any_row, False), (expected_row + any_row, False), (b"", False)):
            with self.subTest(output=output), patch.object(
                    runner.subprocess, "run", return_value=subprocess.CompletedProcess([], 0, stdout=output)) as query:
                self.assertEqual(namespace["private_ssh_listening"](), expected)
                self.assertIn("sport = :22022", query.call_args.args[0])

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
            self.assertEqual(str(error.exception), "guest action exercise failed (last stage: prior-installed)")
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
