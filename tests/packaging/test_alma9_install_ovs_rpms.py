import ast
from contextlib import redirect_stderr
import hashlib
import io
import json
from pathlib import Path
import stat
import subprocess
import tempfile
from types import ModuleType, SimpleNamespace
import unittest
from unittest.mock import MagicMock, Mock, call, patch

import alma9_install_ovs_rpms as guest


class AlmaNativeInstallTests(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name).resolve()
        self.staged = self.root / "artifacts/alma-rpms"
        (self.staged / "rpms").mkdir(parents=True)
        self.boot = self.root / "boot-id"
        self.args = SimpleNamespace(arch="amd64", nonce="8" * 32, machine_id="c" * 32,
                                    boot_id="b788b0c7-5a8d-4e35-a3ad-41a6ac909445", commit="a" * 40,
                                    acquisition_sha256="5" * 64)
        self.boot.write_text(self.args.boot_id, encoding="ascii")
        self.stock = {("rpm", 0, "4.16.1.3", "43.el9_9", "x86_64")}
        self.selected = list(guest.solver.reviewed_roots(self.args.arch))
        self.paths = [str(self.staged / "rpms" / f"reviewed-{index}.rpm") for index in range(len(self.selected))]
        self.rows = [{**dict(zip(guest.stock.NEVRA_FIELDS, key)), "sha256": "f" * 64} for key in self.selected]

    def base(self):
        base = Mock()
        base.conf = SimpleNamespace()
        base.resolve.return_value = True
        base.repos.iter_enabled.return_value = []
        packages = [SimpleNamespace(**dict(zip(guest.stock.NEVRA_FIELDS, key)), reponame="@commandline")
                    for key in self.selected]
        base.add_remote_rpms.return_value = packages
        base.transaction = [SimpleNamespace(action=1, pkg=pkg) for pkg in packages]
        return base

    def test_native_dnf_accepts_only_an_exact_single_install_transaction(self):
        ast.parse(Path(guest.__file__).read_text(encoding="utf-8"), feature_version=(3, 9))
        base = self.base()
        before_commit = Mock()
        base.attach_mock(before_commit, "boundary")
        guest.install_only(base, self.root, self.paths, set(self.selected), 1, before_commit)
        base.fill_sack.assert_called_once_with(load_system_repo=True, load_available_repos=False)
        base.add_remote_rpms.assert_called_once_with(self.paths, strict=True)
        self.assertEqual(base.package_install.call_count, len(self.paths))
        base.resolve.assert_called_once_with(allow_erasing=False)
        self.assertEqual(base.mock_calls[-2:], [call.boundary(), call.do_transaction()])
        self.assertEqual(base.conf.installroot, "/")
        self.assertFalse(base.conf.plugins)
        self.assertFalse(base.conf.install_weak_deps)
        self.assertEqual(Path(base.conf.logdir).parent, self.root)

    def test_mismatched_source_or_transaction_never_masks_or_installs(self):
        for mismatch in ("external-source", "extra-package", "missing-package", "stock-removal", "replacement"):
            with self.subTest(mismatch=mismatch), tempfile.TemporaryDirectory(dir=self.root) as temp:
                base = self.base()
                before_commit = Mock()
                if mismatch == "external-source":
                    base.add_remote_rpms.return_value[0].reponame = "external"
                elif mismatch == "extra-package":
                    base.transaction.append(base.transaction[0])
                elif mismatch == "missing-package":
                    base.transaction.pop()
                elif mismatch == "stock-removal":
                    base.transaction[0].pkg = SimpleNamespace(**dict(zip(guest.stock.NEVRA_FIELDS, next(iter(self.stock)))),
                                                               reponame="@System")
                else:
                    base.transaction[0].action = 2
                with self.assertRaisesRegex(ValueError, "reviewed"):
                    guest.install_only(base, Path(temp), self.paths, set(self.selected), 1, before_commit)
                before_commit.assert_not_called()
                base.do_transaction.assert_not_called()

    def test_stock_or_staged_byte_mismatch_cannot_run_systemctl_or_dnf(self):
        for observed, bad_bytes in ((set(), False), (self.stock, True)):
            with self.subTest(bad_bytes=bad_bytes), redirect_stderr(io.StringIO()), patch.object(guest, "guard"), \
                    patch.object(guest, "verify_inputs", return_value=(self.stock, self.rows)), \
                    patch.object(guest, "installed_rpms", return_value=observed), \
                    patch.object(guest, "verify_rpms", side_effect=ValueError("digest differs") if bad_bytes else None) as verify, \
                    patch.object(guest, "run") as command, patch.object(guest, "install_only") as transaction:
                with self.assertRaisesRegex(ValueError, "stock|digest"):
                    guest.install(self.args)
                self.assertEqual(verify.call_count, int(bad_bytes))
                command.assert_not_called()
                transaction.assert_not_called()

    def test_loader_checks_exact_native_elf_and_uses_only_version(self):
        for daemon in guest.NATIVE_DAEMONS:
            executable = self.root / daemon
            executable.write_bytes(b"\x7fELF\x02\x01" + b"\0" * 12 + b"\x3e\x00")
        mode = SimpleNamespace(st_uid=0, st_mode=stat.S_IFREG | 0o755)
        with patch.object(guest, "NATIVE_SBIN", self.root), patch.object(Path, "lstat", return_value=mode), \
                patch.object(guest, "run") as command, redirect_stderr(io.StringIO()) as stderr:
            command.side_effect = [subprocess.CompletedProcess([], 0, f"{daemon} (Open vSwitch) 3.3.5-107.el9\n".encode("ascii"))
                                   for daemon in guest.NATIVE_DAEMONS]
            guest.verify_native_loader("amd64")
            self.assertEqual(command.call_args_list, [call([str(self.root / daemon), "--version"], bind_now=True)
                                                       for daemon in guest.NATIVE_DAEMONS])
            command.reset_mock()
            with self.assertRaisesRegex(ValueError, "executable architecture differs"):
                guest.verify_native_loader("arm64")
            command.assert_not_called()
            command.side_effect = None
            command.return_value = subprocess.CompletedProcess([], 0, b"ovsdb-server (Open vSwitch) 3.3.4\n")
            with self.assertRaisesRegex(ValueError, "runtime version differs"):
                guest.verify_native_loader("amd64")
            self.assertTrue(stderr.getvalue().endswith("alma native RPM stage: post-ovsdb-server-version\n"))
            command.return_value = subprocess.CompletedProcess([], 127, b"private stdout",
                                                                b"error while loading shared libraries: /private/path")
            with self.assertRaisesRegex(ValueError, "--version did not complete"):
                guest.verify_native_loader("amd64")
            self.assertTrue(stderr.getvalue().endswith("alma native RPM stage: post-ovsdb-server-library-missing\n"))
            self.assertNotIn("private", stderr.getvalue())

    def test_native_version_failure_is_classified_without_echoing_command_output(self):
        cases = [(-9, b"", "signalled"), (127, b"error while loading shared libraries: /not/retained", "library-missing"),
                 (127, b"symbol lookup error: hidden", "loader-abi"), (1, b"version `GLIBC_PRIVATE' not found", "loader-abi"),
                 (1, b"unreviewed failure", "nonzero-exit"), (126, b"", "nonzero-exit")]
        for code, stderr, expected in cases:
            with self.subTest(code=code, expected=expected):
                self.assertEqual(guest.version_failure(subprocess.CompletedProcess([], code, b"", stderr)), expected)

    def test_post_install_requires_each_persistent_mask_and_no_running_daemon(self):
        def system_state(argv):
            if argv[1] == "show":
                return subprocess.CompletedProcess(argv, 0, b"inactive\n")
            if argv[1] == "is-enabled":
                return subprocess.CompletedProcess(argv, 1, b"masked\n")
            return subprocess.CompletedProcess(argv, 1)

        with patch.object(Path, "readlink", return_value=Path("/dev/null")) as target, \
                patch.object(guest, "run", side_effect=system_state) as command:
            guest.require_ovs_inactive(True)
            self.assertEqual(target.call_count, 4)
            self.assertIn(call(["/usr/bin/systemctl", "is-enabled", "--", "ovs-delete-transient-ports.service"]),
                          command.call_args_list)
            target.return_value = Path("/private/other")
            with self.assertRaisesRegex(ValueError, "persistent vendor OVS mask missing"):
                guest.require_ovs_inactive(True)

    def test_guest_rechecks_policy_and_inventory_around_persistent_masks_and_commit(self):
        dnf = ModuleType("dnf")
        dnf.Base = MagicMock()
        transaction_api = ModuleType("libdnf.transaction")
        transaction_api.TransactionItemAction_INSTALL = 1
        for post in (self.stock | set(self.selected), set(self.selected)):
            with self.subTest(post=post), redirect_stderr(io.StringIO()), patch.dict(
                    guest.sys.modules, {"dnf": dnf, "libdnf.transaction": transaction_api}), \
                    patch.object(guest, "ROOT", self.root), patch.object(guest, "BOOT", self.boot), \
                    patch.object(guest, "PERSISTENT_UNITS", self.root / "persistent"), \
                    patch.object(guest, "RUNTIME_UNITS", self.root / "runtime"), patch.object(guest.os, "umask"), \
                    patch.object(guest, "guard"), patch.object(guest, "verify_inputs", return_value=(self.stock, self.rows)), \
                    patch.object(guest, "verify_rpms", return_value=self.paths) as verify, \
                    patch.object(guest, "installed_rpms", side_effect=[self.stock, self.stock, post]), \
                    patch.object(guest, "require_enforcing") as security, patch.object(guest, "require_ovs_inactive") as units, \
                    patch.object(guest, "verify_native_loader") as loader, \
                    patch.object(guest, "run", return_value=subprocess.CompletedProcess([], 0)) as command, \
                    patch.object(guest, "install_only", side_effect=lambda *args: args[-1]()) as commit:
                if post == set(self.selected):
                    with self.assertRaisesRegex(ValueError, "inventory changed"):
                        guest.install(self.args)
                else:
                    result = guest.install(self.args)
                    self.assertEqual((result["stock_count"], result["installed_count"]), (1, 3))
                    self.assertTrue(result["vendor_ovs_masked"])
                    self.assertTrue(result["selinux_enforcing"])
                    self.assertTrue(result["native_ovs_loader_verified"])
                self.assertEqual(verify.call_count, 2)
                self.assertEqual(security.call_count, 2)
                self.assertEqual(units.call_args_list, [call(False), call(False), call(True), call(True)])
                command.assert_called_once_with(["/usr/bin/systemctl", "mask", "--", *guest.UNIT_NAMES])
                loader.assert_called_once_with("amd64")
                commit.assert_called_once()

    def test_reviewed_receipt_hash_and_stock_binding_are_checked(self):
        stock_doc = {"architecture": self.args.arch, "commit": self.args.commit, "boot_id": self.args.boot_id,
                     "image": {"sha256": "d" * 64}, "observations": {"selinux": {"enforcing_verified": True},
                     "installed_rpms": {"state": "observed", "nevra": [dict(zip(guest.stock.NEVRA_FIELDS, next(iter(self.stock))))]}}}
        stock_raw = json.dumps(stock_doc).encode("ascii")
        (self.staged / "stock.json").write_bytes(stock_raw)
        rows = []
        for key, sha in guest.solver.reviewed_roots(self.args.arch).items():
            name, _, version, release, arch = key
            filename = f"{name}-{version}-{release}.{arch}.rpm"
            origin, signer = guest.acquire.metadata.source("nfv", self.args.arch)
            rows.append({**dict(zip(guest.stock.NEVRA_FIELDS, key)), "filename": filename, "sha256": sha, "size": 16,
                         "url": origin + "Packages/" + filename, "signer": signer, "repository": "nfv",
                         "header_sha256": "8" * 64, "payload_sha256": "9" * 64})
            (self.staged / "rpms" / filename).touch()
        identity = guest.solver.guest_report_identity(stock_doc, stock_raw, 66, 1, "1" * 64)
        receipt = {**identity, "scope": "signed-rpm-materialization-only", "format": guest.acquire.FORMAT,
                   "state": "observed", "ovs_release": "3.3.4-107.el9", "solver_sha256": "2" * 64,
                   "source_headers_sha256": "3" * 64, "rpmdb_sha256": "4" * 64, "packages": rows}
        raw = json.dumps(receipt).encode("ascii")
        (self.staged / "acquisition.json").write_bytes(raw)
        self.args.acquisition_sha256 = hashlib.sha256(raw).hexdigest()
        # Native ownership checks are tested separately from portable evidence parsing.
        with patch.object(guest, "read_private", side_effect=lambda path, _limit: path.read_bytes()), \
                patch.object(guest.stock, "validate_report") as validate:
            self.assertEqual(guest.verify_inputs(self.args, self.staged), (self.stock, rows))
            validate.assert_called_once_with(stock_doc, self.args.arch, self.args.commit)
            (self.staged / "acquisition.json").write_bytes(raw + b"\n")
            with self.assertRaisesRegex(ValueError, "acquisition digest"):
                guest.verify_inputs(self.args, self.staged)
            (self.staged / "acquisition.json").write_bytes(raw)
            stock_doc["boot_id"] = "913c37e3-8edf-4ce9-8d51-b44aca5d136c"
            (self.staged / "stock.json").write_text(json.dumps(stock_doc), encoding="ascii")
            with self.assertRaisesRegex(ValueError, "stock provenance"):
                guest.verify_inputs(self.args, self.staged)
