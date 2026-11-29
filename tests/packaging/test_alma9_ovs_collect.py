from contextlib import ExitStack, nullcontext
from dataclasses import replace
import json
import os
from pathlib import Path
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import alma9_ovs_collect as collect
import test_alma9_ovs_witness as samples


class AlmaOVSCollectorTests(unittest.TestCase):
    def test_service_identity_accepts_only_the_exact_private_alma_unit(self):
        name = collect.fixture.ALMA_ANCHOR_UNIT
        path = collect.fixture.UNIT_PATH.parent / name
        props = {**collect.UNIT_PROPERTIES, "MainPID": "24", "InvocationID": "a" * 32,
                 "NoNewPrivileges": "yes", "ControlGroup": "/system.slice/" + name, "FragmentPath": str(path)}
        nonce = "b" * 32
        interpreter = "/usr/bin/python3.9"
        unit = collect.fixture.unit_text(interpreter, nonce, confined_alma=True).encode("ascii")
        argv = tuple(arg.encode("ascii") for arg in (interpreter, "-I", "-B", str(collect.fixture.SCRIPT), "alma-anchor", "--nonce", nonce))
        result = SimpleNamespace(stdout="".join(f"{key}={value}\n" for key, value in props.items()).encode("ascii"))
        with (patch.object(collect.lifecycle, "run", return_value=result), patch.object(collect.fixture, "regular", return_value=True),
              patch.object(collect, "proc_dir", return_value=nullcontext(7)), patch.object(collect, "proc_cgroup"),
              patch.object(collect, "proc_stat", return_value=(1, 45)), patch.object(collect, "proc_argv", return_value=argv),
              patch.object(collect.os, "stat", return_value=SimpleNamespace(st_dev=1, st_ino=101)),
              patch.object(collect, "read_bytes", return_value=unit) as read):
            self.assertEqual(collect.service_identity(nonce), (24, 45, "a" * 32, (1, 101), interpreter))
            read.return_value = unit.replace(b"NoNewPrivileges=yes\n", b"NoNewPrivileges=no\n")
            with self.assertRaisesRegex(ValueError, "root-owned service file differs"):
                collect.service_identity(nonce)
            result.stdout = result.stdout.replace(b"ProtectSystem=strict\n", b"ProtectSystem=no\n")
            with self.assertRaisesRegex(ValueError, "unverified active private OVS unit"):
                collect.service_identity(nonce)

    def test_daemon_identity_requires_pid1_and_anchor_namespace(self):
        name = "ovsdb-server"
        namespace = (3, 5)
        command = ("/usr/sbin/" + name, "private-db")
        with (patch.object(collect, "proc_cgroup") as group, patch.object(collect, "read_bytes", return_value=b"system_u:system_r:openvswitch_t:s0"),
              patch.object(collect, "proc_stat", return_value=(1, 29)) as process,
              patch.object(collect, "proc_argv", return_value=tuple(x.encode() for x in command)),
              patch.object(collect.os, "stat", return_value=SimpleNamespace(st_dev=3, st_ino=5)),
              patch.object(collect.os, "readlink", return_value=command[0])):
            observed = collect.daemon_identity(7, 24, namespace, name, command)
            self.assertEqual(observed.netns, namespace)
            self.assertEqual(observed.selinux_type, "openvswitch_t")
            group.assert_called_once_with(7, collect.fixture.ALMA_DB_UNIT)
            with self.assertRaisesRegex(ValueError, "unverified private daemon ancestry"):
                collect.daemon_identity(7, 24, (9, 5), name, command)
            process.return_value = (12, 29)
            with self.assertRaisesRegex(ValueError, "unverified private daemon ancestry"):
                collect.daemon_identity(7, 24, namespace, name, command)

    def test_native_service_binds_reviewed_unit_contents_and_invocation(self):
        name = "ovs-vswitchd"
        unit = collect.fixture.UNIT
        interpreter, nonce = "/usr/bin/python3.9", "a" * 32
        source = collect.fixture.alma_daemon_unit(name, interpreter, nonce).encode("ascii")
        with (patch.object(collect, "unit_identity", return_value=(24, "c" * 32)) as identity,
              patch.object(collect, "read_bytes", return_value=source) as read):
            self.assertEqual(collect.native_service_identity(name, interpreter, nonce), (24, "c" * 32))
            identity.assert_called_once_with(unit)
            read.assert_called_once_with(collect.fixture.UNIT_PATH, 8192)
            read.return_value = source.replace(b"JoinsNamespaceOf=", b"After=")
            with self.assertRaisesRegex(ValueError, "unit file does not match"):
                collect.native_service_identity(name, interpreter, nonce)

    def test_mountinfo_requires_the_effective_runtime_tmpfs(self):
        info = b"1 0 8:1 / / rw - ext4 /dev/root rw\n2 1 0:21 / /run rw - tmpfs tmpfs rw\n"
        target = "/run/ovs-webui-package-ci/ovs"
        device = os.makedev(0, 21) if hasattr(os, "makedev") else 21
        with patch.object(collect.os, "major", return_value=0, create=True), patch.object(collect.os, "minor", return_value=21, create=True):
            self.assertEqual(collect.runtime_mount(info, target, device), "tmpfs")
            hidden = info + b"3 2 8:1 / /run/ovs-webui-package-ci rw - ext4 /dev/root rw\n"
            with self.assertRaisesRegex(ValueError, "not the exact tmpfs"):
                collect.runtime_mount(hidden, target, device)

    def test_collect_rejects_a_daemon_restart_and_does_not_inject_forwarding(self):
        expected = samples.boot("amd64", samples.FIRST)
        files = {item.path: item for item in (expected.state_directory, expected.runtime_directory, expected.database, *expected.sockets)}
        ready = json.dumps({"nonce": expected.fixture_nonce, "boot_id": expected.boot_id}).encode()
        marker = SimpleNamespace(st_dev=1, st_ino=101, st_mode=0o100600, st_uid=0, st_gid=0, st_nlink=1, st_size=len(ready),
                                 st_mtime_ns=1, st_ctime_ns=1)
        unit = (11, 15, "a" * 32, expected.fixture_netns, "/usr/bin/python3.9")

        def read(path, _limit, **_kwargs):
            fixed = {str(collect.fixture.BOOT_ID): expected.boot_id.encode(), str(collect.fixture.MACHINE_ID): expected.machine_id.encode(),
                     str(Path(collect.witness.RUN) / "ready.json"): ready, "mountinfo": b"fixture"}
            return fixed[str(path)]

        def stat(path, **_kwargs):
            device, inode = expected.guest_netns if path == "/proc/1/ns/net" else files[path.removeprefix("root")].identity
            return SimpleNamespace(st_dev=device, st_ino=inode)

        def invoke():
            return collect.collect_boot(expected.fixture_nonce, image_sha256=expected.image_sha256,
                                        ovs_rpm_sha256=expected.ovs_rpm_sha256, policy_rpm_sha256=expected.policy_rpm_sha256,
                                        executable_hashes=samples.DIGESTS)

        with ExitStack() as isolated:
            def mock(module, name, **options):
                return isolated.enter_context(patch.object(module, name, **options))

            mock(collect.fixture, "guard")
            mock(collect.fixture, "regular", return_value=True)
            mock(collect, "read_guest_os_release", return_value={"ID": "almalinux", "VERSION_ID": "9.9"})
            mock(collect.platform, "machine", return_value="x86_64")
            mock(collect.platform, "node", return_value=expected.hostname)
            mock(collect.os.path, "lexists", return_value=False)
            mock(collect, "enforcement", return_value=("Enforcing", 1))
            mock(collect, "read_bytes", side_effect=read)
            mock(collect.os, "stat", side_effect=stat)
            mock(collect.Path, "lstat", return_value=marker)
            mock(collect, "service_identity", return_value=unit)
            mock(collect, "native_service_identity", side_effect=lambda name, *_: (expected.processes[name].before.pid, "b" * 32))
            mock(collect, "file_witness", side_effect=lambda path, _kind: files[path])
            mock(collect, "proc_dir", side_effect=lambda _pid: nullcontext(10))
            mock(collect, "runtime_mount", return_value="tmpfs")
            mock(collect, "require_installed_roots")
            mock(collect, "daemon_witness", side_effect=lambda name, *_: expected.processes[name])
            forwarding = mock(collect.lifecycle, "forwarding")
            mock(collect.lifecycle, "ovs_config", return_value=expected.configuration_sha256)
            identities = mock(collect, "daemon_identity", side_effect=lambda _fd, _pid, _parent, name, _args: expected.processes[name].after)
            self.assertEqual(invoke(), expected)
            restarted = replace(expected.processes["ovs-vswitchd"].after, start_ticks=900)
            identities.side_effect = (expected.processes["ovsdb-server"].after, restarted)
            with self.assertRaisesRegex(ValueError, "daemon changed"):
                invoke()
            forwarding.assert_not_called()


if __name__ == "__main__":
    unittest.main()
