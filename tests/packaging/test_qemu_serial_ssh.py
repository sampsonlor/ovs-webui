"""Check the private serial SSH transport without launching a guest or SSH daemon."""
from contextlib import suppress
import json
import os
from pathlib import Path
import socket
import stat
import subprocess
import sys
import tempfile
import threading
import time
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

import qemu_lifecycle as runner
import qemu_serial_ssh as relay
from ubuntu_qemu_pilot import pilot


class SerialSSHTests(unittest.TestCase):
    def test_qemu_serial_is_opt_in_and_never_enables_host_network_forwarding(self):
        qemu = runner.qemu_arguments("arm64", relay.HOST_KEY_PORT, True, distribution="ubuntu", serial_ssh=True)
        self.assertIn("user,id=ssh,restrict=on,ipv6=off", qemu)
        self.assertFalse(any("hostfwd" in arg for arg in qemu))
        self.assertIn("virtio-serial-pci", qemu)
        self.assertEqual(qemu[qemu.index("-cpu") + 1], "neoverse-n1")
        self.assertIn(f"virtserialport,nr=1,chardev=serialssh,name={relay.PORT_NAME}", qemu)
        self.assertIn(f"socket,id=serialssh,path={relay.SOCKET_NAME},server=on,wait=off", qemu)
        self.assertIn("file:serial.log", qemu)
        for distribution, arch in (("ubuntu", "amd64"), ("debian", "arm64"), ("almalinux", "arm64")):
            with self.subTest(distribution=distribution, arch=arch), self.assertRaises(RuntimeError):
                runner.qemu_arguments(arch, relay.HOST_KEY_PORT, True, distribution=distribution, serial_ssh=True)
            with self.assertRaises(RuntimeError):
                pilot(Path("absent"), "a" * 40, Path("absent"), arch, "tar", distribution, virtio_serial_ssh=True)
        stock = runner.qemu_arguments("arm64", relay.HOST_KEY_PORT, True, distribution="ubuntu")
        self.assertIn("hostfwd=", stock[stock.index("-netdev") + 1])
        self.assertIn("ProxyCommand=none", runner.ssh_arguments(relay.HOST_KEY_PORT))

    def test_fixed_proxy_preserves_host_key_and_client_authentication(self):
        endpoint = runner.SerialEndpoint(relay.HOST_KEY_PORT, 1234, runner.SERIAL_BEFORE_BOOT)
        args = runner.ssh_arguments(endpoint, readiness=True, boot_probe=True)
        for option in ("ProxyCommand=/usr/bin/python3 -I -B serial-ssh-proxy.py 1234", "ProxyUseFdpass=yes",
                       "UserKnownHostsFile=known-hosts", "HostKeyAlgorithms=ssh-ed25519",
                       "StrictHostKeyChecking=yes", "IdentityAgent=none", "ClearAllForwardings=yes",
                       "GlobalKnownHostsFile=/dev/null", "UpdateHostKeys=no", "ProxyJump=none", "BatchMode=yes",
                       "IdentitiesOnly=yes", "ControlMaster=auto", "ControlPersist=90s",
                       runner.SERIAL_BEFORE_BOOT + ".log"):
            self.assertIn(option, args)
        self.assertEqual(args[args.index("-E") + 1], runner.SERIAL_BEFORE_BOOT + ".log")
        self.assertNotIn("ControlMaster=no", args)
        self.assertEqual(args[args.index("-S") + 1], runner.SERIAL_BEFORE_BOOT)
        self.assertEqual(args[args.index("-p") + 1], str(relay.HOST_KEY_PORT))
        self.assertEqual(args[-1], "root@127.0.0.1")
        for invalid in ("123; something", 0, 1):
            with self.subTest(invalid=invalid), self.assertRaises(RuntimeError):
                runner.ssh_arguments(runner.SerialEndpoint(relay.HOST_KEY_PORT, invalid))

    def test_serial_actions_fail_closed_after_one_mux_call(self):
        endpoint = runner.SerialEndpoint(relay.HOST_KEY_PORT, 1234, runner.SERIAL_BEFORE_BOOT)
        lost_reply = subprocess.CompletedProcess([], 255, b"", b"read from master failed\n")
        with patch.object(runner, "command", return_value=lost_reply) as command:
            with self.assertRaisesRegex(RuntimeError, "guest action exercise failed"):
                runner.guest(Path("work"), endpoint, ["trusted-exercise"], action="exercise")
            command.assert_called_once()
            argv = command.call_args.args[0]
            self.assertIn("ProxyCommand=/usr/bin/false", argv)
            self.assertIn("ProxyUseFdpass=no", argv)
            self.assertIn("ControlMaster=no", argv)
            self.assertNotIn("ControlMaster=auto", argv)
            self.assertNotIn("ControlPersist=90s", argv)
        with patch.object(runner, "command") as command:
            with self.assertRaisesRegex(RuntimeError, "read-only boot probe"):
                runner.guest(Path("work"), endpoint, ["trusted-exercise"], action="exercise", readiness=True,
                             boot_probe=True)
            command.assert_not_called()

    def test_next_boot_requires_same_machine_different_boot_and_running_separate_master(self):
        nonce = "a" * 32
        before = dict(hostname="ovs-webui-package-ci-aaaaaaaa", arch="arm64", distribution="ubuntu", release="24.04",
                      machine_id="1" * 32, boot_id="11111111-1111-4111-a111-111111111111")
        after = {**before, "boot_id": "22222222-2222-4222-b222-222222222222"}
        base = runner.SerialEndpoint(relay.HOST_KEY_PORT, 1234)
        options = SimpleNamespace(arch="arm64", distribution="ubuntu", release="24.04", boot_timeout=450, guest_python="python3")
        replies = [subprocess.CompletedProcess([], 0, json.dumps(info).encode(), b"") for info in (before, after, after)]
        with tempfile.TemporaryDirectory() as temp, patch.object(runner, "guest", side_effect=replies) as guest, \
                patch.object(runner, "serial_master_control", side_effect=[True, False, True, True]) as control, \
                patch.object(runner.time, "sleep"):
            work = Path(temp)
            with runner.boot_endpoint(work, base) as initial:
                self.assertEqual(initial.control_path, runner.SERIAL_BEFORE_BOOT)
            with runner.boot_endpoint(work, base, control_path=runner.SERIAL_AFTER_BOOT) as rebooted:
                self.assertEqual(rebooted.control_path, runner.SERIAL_AFTER_BOOT)
                result = runner.wait_guest(SimpleNamespace(poll=lambda: None), work, rebooted, options, nonce, before)
        self.assertEqual(result, after)
        self.assertEqual([call.args[2] for call in control.call_args_list], ["exit", "check", "check", "exit"])
        self.assertTrue(all(call.args[1] == rebooted and call.kwargs["boot_probe"] for call in guest.call_args_list))

    def test_guest_only_opens_sideband_after_the_real_loopback_banner(self):
        helper = {"__name__": "test_probe"}
        exec(runner.GUEST_SNAPSHOT_PROBES + relay.GUEST_RELAY + runner.GUEST_SNAPSHOT_MAIN, helper)
        for results, opens in (
                (["loopback-banner-timeout"] * 8, False),
                (["loopback-banner-refused", "loopback-banner-observed"], True)):
            with (self.subTest(opens=opens),
                  patch.dict(helper, {"time": Mock(), "signal": Mock(), "emit_console": Mock(),
                                      "observe_network": lambda *_: ("nic-present", "ipv4-present"),
                                      "observe_listener": lambda: "port22-listening",
                                      "observe_key": lambda: "ed25519-key-present",
                                      "observe_loopback_banner": Mock(side_effect=results),
                                      "serve_serial_guest": Mock()})):
                helper["collect_snapshot"](runner.GUEST_NETWORK_MAC, runner.GUEST_SSH_IP, "serial-relay", "a" * 32)
                self.assertEqual(helper["observe_loopback_banner"].call_count, len(results))
                self.assertEqual([call.args[0] for call in helper["emit_console"].call_args_list], [
                    runner.BOOT_CONSOLE_PREFIX + b"snapshot-observing",
                    runner.BOOT_CONSOLE_PREFIX + b"loopback-banner-probing",
                    *(runner.BOOT_CONSOLE_PREFIX + outcome.encode("ascii") for outcome in results),
                ])
                if opens:
                    helper["serve_serial_guest"].assert_called_once_with("a" * 32)
                else:
                    helper["serve_serial_guest"].assert_not_called()
                self.assertEqual([call.args[0] for call in helper["signal"].alarm.call_args_list], [48, 0] if opens else [48])

    def test_guest_relays_only_to_stock_local_ssh_and_discards_descriptors_between_connections(self):
        helper = {"__name__": "test_probe"}
        exec(runner.GUEST_SNAPSHOT_PROBES + relay.GUEST_RELAY, helper)
        guest = Mock()
        guest.geteuid.return_value = 0
        guest.uname.return_value = SimpleNamespace(machine="aarch64", nodename="ovs-webui-package-ci-aaaaaaaa")
        guest.stat.return_value = SimpleNamespace(st_mode=stat.S_IFREG | 0o755, st_uid=0)
        guest.write.return_value = len(relay.READY)
        endpoint = Mock()
        endpoint.poll.side_effect = [[(11, 4)], [(11, 16)]]
        runner_process = Mock(DEVNULL=-3, SubprocessError=RuntimeError)
        runner_process.run.return_value = SimpleNamespace(returncode=0)
        with patch.dict(helper, {
                "os": guest,
                "emit_console": Mock(),
                "serial_guest_fd": Mock(side_effect=[11, 12]),
                "select": SimpleNamespace(poll=lambda: endpoint, POLLOUT=4, POLLERR=8, POLLHUP=16, POLLNVAL=32),
                "subprocess": runner_process,
                "time": Mock(monotonic=Mock(side_effect=[0, 1, 2, 1901]))}):
            helper["serve_serial_guest"]("a" * 32)
        runner_process.run.assert_called_once_with(
            ["/usr/bin/nc.openbsd", "-n", "-q", "0", "-w", "920", "127.0.0.1", "22"],
            stdin=11, stdout=11, stderr=runner_process.DEVNULL, timeout=925,
            env={"PATH": "/usr/bin:/bin", "LC_ALL": "C"})
        guest.write.assert_called_once_with(11, relay.READY)
        self.assertEqual([call.args[0] for call in guest.close.call_args_list], [11, 12])

    def test_socket_setup_consumes_only_marker_and_rejects_incorrect_or_truncated_setup(self):
        identification = b"SSH-2.0-OpenSSH_9.6p1\r\n"
        for payload, valid in ((relay.READY + identification, True),
                               (b"x" * len(relay.READY) + identification, False), (relay.READY[:-1], False)):
            with self.subTest(valid=valid, length=len(payload)):
                client, server = socket.socketpair()
                with client, server:
                    server.sendall(payload)
                    server.shutdown(socket.SHUT_WR)
                    if valid:
                        relay.read_ready(client, time.monotonic() + 1)
                        with client.makefile("rb") as stream:
                            self.assertEqual(stream.readline(), identification)
                    else:
                        with self.assertRaises(ConnectionError):
                            relay.read_ready(client, time.monotonic() + 1)

    @unittest.skipUnless(sys.platform == "linux", "Linux-only Unix credentials and SCM_RIGHTS")
    def test_real_unix_peer_validation_and_fd_handoff_preserve_protocol_stream(self):
        original = Path.cwd()
        with tempfile.TemporaryDirectory() as temporary:
            try:
                os.chdir(temporary)
                with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as listener:
                    listener.bind(relay.SOCKET_NAME)
                    os.chmod(relay.SOCKET_NAME, 0o600)
                    listener.listen(2)
                    listener.settimeout(4)
                    with self.assertRaisesRegex(PermissionError, "not the launched QEMU"):
                        relay.connected_port(os.getpid() + 1)
                    with listener.accept()[0] as rejected:
                        rejected.settimeout(4)
                        self.assertEqual(rejected.recv(1), b"")

                    identification = b"SSH-2.0-OpenSSH_9.6p1\r\n"
                    echo = b"client payload"
                    observed = []
                    def serve():
                        with listener.accept()[0] as connection:
                            connection.settimeout(4)
                            with suppress(OSError):
                                connection.sendall(relay.READY + identification)
                                with connection.makefile("rb") as stream:
                                    observed.append(stream.read(len(echo)))
                    thread = threading.Thread(target=serve)
                    thread.start()
                    helper, ssh = socket.socketpair(socket.AF_UNIX, socket.SOCK_STREAM)
                    with helper, ssh:
                        relay.pass_fd(os.getpid(), helper)
                        ssh.settimeout(4)
                        marker, descriptors, _, _ = socket.recv_fds(ssh, 1, 1)
                        self.assertEqual(marker, b"\0")
                        self.assertEqual(len(descriptors), 1)
                        with socket.socket(fileno=descriptors[0]) as received:
                            received.settimeout(4)
                            with received.makefile("rb") as stream:
                                self.assertEqual(stream.readline(), identification)
                            received.sendall(echo)
                    thread.join(timeout=5)
                    self.assertFalse(thread.is_alive())
                    self.assertEqual(observed, [echo])
            finally:
                os.chdir(original)


if __name__ == "__main__":
    unittest.main()
