from dataclasses import replace
from pathlib import Path
import ast
import errno
import gzip
import json
import shutil
import stat
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

import alma9_dry_solve as solve
import alma9_solver_metadata as metadata
from test_alma9_stock_rpmdb import STOCK_HEADERS, report as stock_report


def signed_xml(compressed):
    entries = []
    for kind, raw, body in compressed:
        digest = metadata.digest(body)
        entries.append(f"""
        <data type="{kind}"><checksum type="sha256">{digest}</checksum>
          <open-checksum type="sha256">{metadata.digest(raw)}</open-checksum>
          <location href="repodata/{digest}-{metadata.FILES[kind]}"/>
          <size>{len(body)}</size><open-size>{len(raw)}</open-size>
        </data>""")
    return ('<repomd xmlns="http://linux.duke.edu/metadata/repo">' + "".join(entries) + "</repomd>").encode()


class AlmaSolverMetadataTests(unittest.TestCase):
    def setUp(self):
        self.contents = [("primary", b"primary"), ("filelists", b"file lists"),
                         ("group", b"groups"), ("updateinfo", b"updates")]
        self.objects = [(kind, body, body if kind == "group" else gzip.compress(body, mtime=0)) for kind, body in self.contents]
        self.repomd = signed_xml(self.objects)
        self.pins = {"amd64": {"BaseOS": metadata.digest(self.repomd)}}

    def test_frozen_signed_source_materializes_and_independently_rechecks_complete_tree(self):
        tree = dict((f"repodata/{metadata.digest(body)}-{metadata.FILES[kind]}", body)
                    for kind, _, body in self.objects)
        tree.update({"repodata/repomd.xml": self.repomd, "repodata/repomd.xml.asc": b"synthetic-detached-signature"})
        native_url = metadata.source("BaseOS", "amd64")[0]
        requested = []

        def fetch(url, destination, maximum):
            requested.append(url)
            content = tree[url.removeprefix(native_url)] if url.startswith(native_url) else b"synthetic-key"
            self.assertLessEqual(len(content), maximum)
            destination.write_bytes(content)

        with tempfile.TemporaryDirectory() as tmp, patch.object(metadata, "PINS", self.pins):
            output = Path(tmp).resolve() / "repository"
            with patch.object(metadata.assets, "gpg"), patch.object(metadata.assets, "verify_key") as key, patch.object(
                    metadata.assets, "verify_signature_status") as signature:
                receipt = metadata.materialize("amd64", output, fetch=fetch)
            self.assertEqual(key.call_count, 2)
            signature.assert_called_once()
            self.assertEqual(set(requested), {pair[0] for pair in metadata.KEYS.values()} | {native_url + path for path in tree})
            doc = metadata.verify_materialized(output, "amd64", receipt)
            self.assertEqual(doc["repositories"]["BaseOS"]["repomd_sha256"], self.pins["amd64"]["BaseOS"])
            self.assertEqual(doc["architecture"], "amd64")
            with self.assertRaisesRegex(ValueError, "receipt differs"):
                metadata.verify_materialized(output, "amd64", "f" * 64)
            ref = next(path for path in tree if path.endswith("-primary.xml.gz"))
            (output / "BaseOS" / ref).write_bytes(b"changed")
            with self.assertRaisesRegex(ValueError, "signed metadata digest differs"):
                metadata.verify_materialized(output, "amd64", receipt)

    def test_offline_materialization_requires_every_reviewed_object(self):
        with (tempfile.TemporaryDirectory() as tmp, patch.object(metadata, "PINS", self.pins),
              patch.object(metadata.assets, "gpg"), patch.object(metadata.assets, "verify_key"),
              patch.object(metadata.assets, "verify_signature_status")):
            root = Path(tmp).resolve()
            indices, objects = root / "indices", root / "objects"
            indices.mkdir()
            objects.mkdir()
            for name in ("alma9.key", "nfv.key"):
                (indices / name).write_bytes(b"synthetic-key")
            metadata.archive_index(indices, "BaseOS", "amd64", "").write_bytes(self.repomd)
            metadata.archive_index(indices, "BaseOS", "amd64", ".asc").write_bytes(b"synthetic-signature")
            for kind, _, body in self.objects:
                (objects / f"{metadata.digest(body)}-{metadata.FILES[kind]}").write_bytes(body)

            fetch = Mock(side_effect=AssertionError("offline materialization must not fetch"))
            output = root / "accepted"
            digest = metadata.materialize("amd64", output, indices, objects, fetch=fetch, offline=True)
            metadata.verify_materialized(output, "amd64", digest)

            next(objects.glob("*-filelists.xml.gz")).unlink()
            refused = root / "refused"
            with self.assertRaisesRegex(ValueError, "signed metadata archive is incomplete"):
                metadata.materialize("amd64", refused, indices, objects, fetch=fetch, offline=True)
            self.assertFalse(refused.exists())
            fetch.assert_not_called()

    def test_refreshed_profile_requires_an_explicit_dry_solve_and_exact_receipt(self):
        tree = {f"repodata/{metadata.digest(body)}-{metadata.FILES[kind]}": body
                for kind, _, body in self.objects}
        refreshed_index = self.repomd + b"\n"
        tree.update({"repodata/repomd.xml": refreshed_index, "repodata/repomd.xml.asc": b"synthetic-signature"})
        origin = metadata.source("BaseOS", "amd64")[0]
        updated = {"amd64": {"BaseOS": metadata.digest(refreshed_index)}}

        def fetch(url, path, _limit):
            path.write_bytes(tree[url.removeprefix(origin)] if url.startswith(origin) else b"synthetic-key")

        with (tempfile.TemporaryDirectory() as tmp, patch.object(metadata.assets, "gpg"),
              patch.object(metadata.assets, "verify_key"), patch.object(metadata.assets, "verify_signature_status")):
            root = Path(tmp).resolve()
            with patch.object(metadata, "PINS", updated):
                digest = metadata.materialize("amd64", root / "fixture", fetch=fetch)
            profile = replace(metadata.REFRESHED_PROFILE, indexes=updated, receipts={"amd64": digest})
            with patch.object(metadata, "PINS", self.pins), patch.object(metadata, "REFRESHED_PROFILE", profile):
                refreshed = root / "refreshed"
                self.assertEqual(metadata.materialize("amd64", refreshed, fetch=fetch,
                                                      profile_name=metadata.REFRESHED_PROFILE_NAME), digest)
                self.assertEqual(metadata.verify_materialized(refreshed, "amd64", digest, dry_solve=True),
                                 json.loads((refreshed / metadata.RECEIPT).read_bytes()))
                with self.assertRaisesRegex(ValueError, "reviewed repomd digest differs"):
                    metadata.verify_materialized(refreshed, "amd64", digest)
                with self.assertRaisesRegex(ValueError, "receipt differs"):
                    metadata.verify_materialized(refreshed, "amd64", "f" * 64, dry_solve=True)

                tree["repodata/repomd.xml.asc"] = b"unexpected-detached-signature"
                refused = root / "refused"
                with self.assertRaisesRegex(ValueError, "reviewed solver metadata receipt differs"):
                    metadata.materialize("amd64", refused, fetch=fetch, profile_name=metadata.REFRESHED_PROFILE_NAME)
                self.assertFalse(refused.exists())

    def test_refreshed_limits_do_not_change_historical_limits(self):
        old = metadata.metadata_profile(metadata.HISTORICAL_PROFILE_NAME)
        reviewed = metadata.metadata_profile(metadata.REFRESHED_PROFILE_NAME)
        self.assertEqual((old.max_file, old.max_open, old.max_tree), (12 << 20, 170 << 20, 32 << 20))
        new_index = self.repomd.replace(b"<open-size>7</open-size>",
                                        b"<open-size>190656374</open-size>", 1)
        with self.assertRaisesRegex(ValueError, "metadata identity or size"):
            metadata.references(new_index, "BaseOS")
        self.assertTrue(metadata.references(new_index, "BaseOS", max_file=reviewed.max_file,
                                            max_open=reviewed.max_open))

    def test_rejects_missing_metadata_path_rewrites_and_decompression_mismatch(self):
        with self.assertRaisesRegex(ValueError, "metadata missing"):
            metadata.references(signed_xml(self.objects[:1]), "BaseOS")
        with self.assertRaisesRegex(ValueError, "metadata identity"):
            metadata.references(self.repomd.replace(b"repodata/", b"../"), "BaseOS")
        with self.assertRaisesRegex(ValueError, "metadata entry"):
            metadata.references(signed_xml(self.objects + self.objects[:1]), "BaseOS")
        with self.assertRaisesRegex(ValueError, "XML"):
            metadata.references(b"<!DOCTYPE repomd>" + self.repomd, "BaseOS")
        primary = next(item for item in metadata.references(self.repomd, "BaseOS") if item.kind == "primary")
        with tempfile.TemporaryDirectory() as tmp:
            file = Path(tmp).resolve() / "primary.xml.gz"
            file.write_bytes(self.objects[0][2])
            with self.assertRaisesRegex(ValueError, "decompression exceeds"):
                metadata.verify_content(file, metadata.Item(primary.kind, primary.href, primary.size, primary.sha256,
                                                           primary.open_size - 1, primary.open_sha256), True)


class Query:
    def __init__(self, installed, available):
        self.stock, self.remote = installed, available

    def __iter__(self):
        return iter(self.remote)

    def installed(self):
        return self.stock

    def available(self):
        return self

    def filter(self, **fields):
        return Query(self.stock, [pkg for pkg in self.remote if all(getattr(pkg, key) == value for key, value in fields.items())])


def package(root, repo, key, sha256):
    name, epoch, version, release, arch = key
    path = root / repo / "Packages" / name[:1] / f"{name}-{version}-{release}.{arch}.rpm"
    return SimpleNamespace(name=name, epoch=epoch, version=version, release=release, arch=arch, downloadsize=10,
                           reponame=repo, chksum=(3, bytes.fromhex(sha256)), remote_location=lambda **opts: path.as_uri())


class AlmaDrySolveTests(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name).resolve()
        (self.root / "work").mkdir()
        self.stock = [("rpm", 0, "4.16.1.3", "43.el9_9", "x86_64")]
        self.selected = [package(self.root, "nfv", key, value) for key, value in solve.reviewed_roots("amd64").items()]
        self.selected += [package(self.root, "BaseOS", ("unbound-libs", 0, "1.26.1", "1.el9_9", "x86_64"), "f" * 64)]
        self.base = Mock()
        self.base.conf = SimpleNamespace(substitutions={})
        self.base.repos.iter_enabled.return_value = iter(())
        self.base.sack.query.return_value = Query([package(self.root, "BaseOS", self.stock[0], "a" * 64)], self.selected)
        self.base.resolve.return_value = True
        self.base.transaction = SimpleNamespace(install_set=self.selected, remove_set=())

    def test_rpmdb_c_locale_failure_reports_only_effective_path_class(self):
        private = "/run/private/rpmdb"
        for message, category in (
            (b"error: can't create transaction lock on /var/lib/rpm/.rpm.lock (Permission denied)\n", "default-lock"),
            (b"error: can't create transaction lock on /usr/lib/sysimage/rpm/.rpm.lock (Permission denied)\n", "default-lock"),
            (b"error: can't create transaction lock on /run/private/rpmdb/.rpm.lock (Permission denied)\n", "private-lock-denied"),
            (b"error: can't create transaction lock on /run/private/rpmdb/.rpm.lock (Success)\n", "private-lock-unset"),
            (b"error: can't create transaction lock on /run/private/rpmdb/.rpm.lock (unreviewed detail)\n", "private-lock-other"),
            (b"error: can't create transaction lock on /private/another/.rpm.lock (Permission denied)\n", "transaction-lock"),
            (b"error: Unable to open sqlite database /private/rpmdb.sqlite: unable to open database file\n", "sqlite-open"),
            (b"error: sqlite failure: INSERT INTO /private/foo: database is locked\n", "sqlite-locked"),
            (b"error: sqlite failure: /private/foo: disk I/O error\n", "sqlite-write"),
            (b"error: rpmdb: --other: unknown option\n", "options"),
            (b"error: hdr blob(2): BAD, read returned 1\n", "headers"),
            (b"error: /private/file: Permission denied\n", "privilege"),
            (b"error: /private/file: Permission denied\n" + b"x" * solve.MAX_DIAGNOSTIC_TAIL, "unclassified"),
        ):
            with self.subTest(category=category):
                self.assertEqual(solve.rpmdb_failure_category(message, private), category)

    def test_native_rpm_child_errors_map_to_reviewed_marks_without_emitting_stderr(self):
        command = ["/usr/bin/rpmdb", "--dbpath", "/run/private/rpmdb", "--importdb"]
        failures = (
            (subprocess.TimeoutExpired(command, 180, stderr=b"private"), "timeout"),
            (subprocess.CalledProcessError(-9, command, stderr=b"private"), "signal"),
            (subprocess.CalledProcessError(1, command, stderr=b"private"), "unclassified"),
            (PermissionError("/private/path"), "launch"),
        )
        for error, category in failures:
            with self.subTest(category=category), patch.object(solve.subprocess, "run", side_effect=error) as run, \
                    patch.object(solve, "report_stage") as marker:
                with self.assertRaises(type(error)):
                    solve.private_native_rpm(command, input=b"test header", timeout=180)
                marker.assert_called_once_with(f"rpmdb-import-{category}")
                self.assertEqual(run.call_args.kwargs["env"]["LC_ALL"], "C")
                stderr = f"alma dry solve stage: rpmdb-import-{category}\n".encode("ascii")
                result = subprocess.CompletedProcess([], 1, b"", stderr)
                self.assertEqual(solve.guest_solver_failure(result), f"native-solver-rpmdb-import-{category}-unavailable")

    def test_native_solver_failure_retains_only_latest_fixed_stage_or_decision(self):
        denied = b"alma dry solve stage: guest-privilege\npermission denied /run/private-input\n"
        replay = denied + b"alma dry solve stage: rpmdb-replay\nunknown input /run/private-db\n"
        accepted = json.dumps({"state": "unavailable", "scope": solve.SCOPE,
                               "reason": "stock-package-replacement-requires-review"}).encode("ascii")
        cases = (
            (1, b"", b"runuser: /run/private-path", "native-solver-launch-unavailable"),
            (255, b"", b"unreviewed remote stderr", "native-solver-ssh-unavailable"),
            (1, b"", denied, "native-solver-guest-privilege-unavailable"),
            (1, b"tool output instead of JSON", replay, "native-solver-rpmdb-replay-unavailable"),
            (1, accepted, replay, "stock-package-replacement-requires-review"),
            (1, accepted.replace(b"unavailable", b"observed"), replay, "native-solver-rpmdb-replay-unavailable"),
            (1, accepted.replace(b"stock-package-replacement-requires-review", b"unreviewed"), replay,
             "native-solver-rpmdb-replay-unavailable"),
            (1, b"", denied + b"x" * solve.MAX_DIAGNOSTIC_TAIL, "native-solver-launch-unavailable"),
            (1, b"", b"unrelated " + denied, "native-solver-launch-unavailable"),
        )
        for code, stdout, stderr, reason in cases:
            with self.subTest(reason=reason, stdout=stdout):
                result = subprocess.CompletedProcess([], code, stdout, stderr)
                self.assertEqual(solve.guest_solver_failure(result), reason)

    def resolve(self, **options):
        return solve.resolve_only(self.base, "amd64", self.root / "work", self.root / "copied-stock", self.root, self.stock, 3,
                                  **options)

    def test_resolve_only_reads_private_stock_and_locked_local_repos_without_transaction(self):
        def open_sack_log(**_options):
            log = Path(self.base.conf.logdir) / "hawkey.log"
            self.assertEqual(log.parent, self.root / "work" / "logs")
            with log.open("a", encoding="ascii") as stream:
                stream.write("opened\n")

        self.base.fill_sack.side_effect = open_sack_log
        rows = self.resolve()
        self.assertEqual([row["name"] for row in rows], sorted(pkg.name for pkg in self.selected))
        self.assertTrue(all(row["url"].startswith("https://") for row in rows))
        self.assertEqual(self.base.package_install.call_count, 2)
        self.base.resolve.assert_called_once_with(allow_erasing=False)
        self.base.do_transaction.assert_not_called()
        self.base.download_packages.assert_not_called()
        self.base.read_all_repos.assert_not_called()
        self.base.fill_sack.assert_called_once_with(load_system_repo=True, load_available_repos=True)
        sources = [call.kwargs["baseurl"][0] for call in self.base.repos.add_new_repo.call_args_list]
        self.assertEqual(sources, [(self.root / repo).as_uri() + "/" for repo in metadata.PINS["amd64"]])
        self.assertFalse(self.base.conf.plugins)
        self.assertFalse(self.base.conf.install_weak_deps)

    def test_dnf_load_failure_uses_only_bounded_stage_codes(self):
        class RepoError(Exception):
            pass

        for error, reason in (
            (OSError("Failed to open log file: /private/a"), "io-log-open"),
            (OSError(errno.EACCES, "private", "/private/a"), "io-permission"),
            (RepoError("Failed to download metadata: no such file or directory /private/a"), "metadata-missing"),
            (RepoError("Failed to download metadata for repo private"), "metadata-fetch"),
            (RepoError("Loading repository private has failed"), "metadata-load"),
            (RuntimeError("/private/a"), "native-error"),
        ):
            self.base.fill_sack.side_effect = error
            with self.subTest(reason=reason), patch.object(solve, "report_stage") as marker:
                with self.assertRaises((type(error), ValueError)):
                    self.resolve(repo_errors=(RepoError,))
                stage = "dnf-repository-" + reason
                self.assertEqual(marker.call_args.args, (stage,))
                raw = f"alma dry solve stage: {stage}\n".encode("ascii")
                self.assertEqual(solve.guest_solver_failure(subprocess.CompletedProcess([], 1, b"", raw)),
                                 "native-solver-" + stage + "-unavailable")
        self.base.resolve.assert_not_called()

    def test_refuses_removals_changed_root_identity_and_external_package_source(self):
        self.base.transaction.remove_set = (self.selected[0],)
        with self.assertRaisesRegex(ValueError, "remove or replace"):
            self.resolve()
        self.base.transaction.remove_set = ()
        initial = self.selected[0].chksum
        self.selected[0].chksum = (3, b"x" * 32)
        with self.assertRaisesRegex(ValueError, "target identity unavailable"):
            self.resolve()
        self.selected[0].chksum = initial
        self.selected[-1].remote_location = lambda **opts: "https://outside.invalid/package.rpm"
        with self.assertRaisesRegex(ValueError, "escaped its local"):
            self.resolve()


class SameBootSolveTests(unittest.TestCase):
    def setUp(self):
        self.report = stock_report()
        self.report["observations"]["python"] = {"dnf_python": "available", "state": "usable"}
        self.raw = solve.stock.stock_report_bytes(self.report)
        self.metadata_sha = "f" * 64
        self.nonce = "1" * 32
        self.before = {"machine_id": "e" * 32, "boot_id": self.report["boot_id"]}
        self.identity = solve.guest_report_identity(self.report, self.raw, 52, 2, self.metadata_sha)

    def observe(self, work, exported):
        return solve.observe_in_guest(work, 32323, self.nonce, self.before, self.report, self.raw, 52, 2,
                                      work / "metadata", self.metadata_sha, exported)

    def test_root_labels_only_the_verified_empty_work_directory(self):
        ast.parse(solve.GUEST_STAGE, feature_version=(3, 9))
        ast.parse(solve.GUEST_SOLVE, feature_version=(3, 9))
        mode = stat.S_IFDIR | 0o700
        initial = SimpleNamespace(st_uid=0, st_gid=0, st_mode=mode, st_dev=7, st_ino=8)
        final = SimpleNamespace(st_uid=65534, st_gid=65534, st_mode=mode, st_dev=7, st_ino=8)
        for enforcing, executable_type in [(b"1\n", b"rpmdb_exec_t"), (b"0\n", b"rpmdb_exec_t"), (b"1\n", b"bin_t")]:
            work, enforce, executable = Mock(), Mock(), Mock()
            work.name = "work"
            work.resolve.return_value = work
            work.iterdir.return_value = []
            work.lstat.side_effect = [initial, final]
            enforce.read_bytes.return_value = enforcing
            executable.resolve.return_value = executable
            executable.lstat.return_value = SimpleNamespace(st_uid=0, st_mode=stat.S_IFREG | 0o755)
            with self.subTest(enforcing=enforcing, exec_type=executable_type), patch.object(
                    solve, "Path", side_effect=[enforce, executable]), patch.object(
                    solve, "selinux_type", side_effect=[executable_type, b"rpmdb_tmp_t"]), patch.object(
                    solve.subprocess, "run") as chcon, patch.object(solve.os, "chown", create=True) as chown:
                if (enforcing, executable_type) == (b"1\n", b"rpmdb_exec_t"):
                    solve.prepare_guest_work(work, 65534, 65534)
                    self.assertEqual(chcon.call_args.args[0], ["/usr/bin/chcon", "--type", "rpmdb_tmp_t", "--", str(work)])
                    chown.assert_called_once_with(work, 65534, 65534, follow_symlinks=False)
                else:
                    with self.assertRaises(AssertionError):
                        solve.prepare_guest_work(work, 65534, 65534)
                    chcon.assert_not_called()
                    chown.assert_not_called()

    def test_unavailable_work_label_prevents_native_solve(self):
        ready = subprocess.CompletedProcess([], 0, b"", b"")
        denied = subprocess.CompletedProcess([], 1, b"", solve.WORK_LABEL_MARKER + b"\n/private/detail\n")
        with tempfile.TemporaryDirectory() as tmp, patch.object(solve.metadata, "verify_materialized", return_value={}), \
                patch.object(solve, "inputs_for_guest", return_value=[]), patch.object(
                    solve.stock.vm, "guest", side_effect=[ready, denied]) as guest:
            result = self.observe(Path(tmp).resolve(), ("", STOCK_HEADERS))
        self.assertEqual(result, {**self.identity, "state": "unavailable", "reason": "solver-private-work-label-unavailable"})
        self.assertEqual(guest.call_count, 2)

    def test_absent_export_or_bindings_does_not_stage_anything(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(solve.stock.vm, "upload") as upload, patch.object(
                solve.stock.vm, "guest") as guest:
            work = Path(tmp).resolve()
            unavailable = self.observe(work, ("export-failed", None))
            self.assertEqual(unavailable, {**self.identity, "state": "unavailable", "reason": "export-failed"})
            self.report["observations"]["python"]["dnf_python"] = "unavailable"
            unavailable = self.observe(work, ("", STOCK_HEADERS))
            self.assertEqual(unavailable, {**self.identity, "state": "unavailable", "reason": "native-solver-bindings-unavailable"})
            self.assertFalse(list(work.iterdir()))
            guest.assert_not_called()
            upload.assert_not_called()

    def test_stages_only_fixed_attested_inputs_then_invokes_nonroot_solver(self):
        dummy_sha = "a" * 64
        snapshot_sha = "d" * 64
        tree = {"repositories": {"nfv": {"repomd_sha256": dummy_sha, "signature_sha256": dummy_sha,
                "files": [{"href": "repodata/pinned-primary.xml.gz", "size": 96, "sha256": dummy_sha}]}}}
        good = {**self.identity, "state": "observed", "rpmdb_sha256": snapshot_sha,
                "source_headers_sha256": solve.rpmdb.sha256(STOCK_HEADERS),
                "candidate_selection": {"format": "ovs-webui.alma-offline-rpm-selection.v1", "architecture": "amd64",
                "image_sha256": self.report["image"]["sha256"], "rpmdb_sha256": snapshot_sha,
                "ovs_release": "3.3.4-107.el9", "packages": [
                    {**dict(zip(solve.stock.NEVRA_FIELDS, key)), "sha256": digest}
                    for key, digest in solve.reviewed_roots("amd64").items()]}}
        events = []

        def guest(work, port, args, **kwargs):
            if args[0] == solve.GUEST_PYTHON:
                self.assertEqual(args[4], solve.GUEST_STAGE)
                self.assertEqual(args[6:], [self.nonce, self.before["machine_id"], self.before["boot_id"]])
                events.append(args[5])
                return subprocess.CompletedProcess(args, 0, b"", b"")
            events.append("solve")
            self.assertEqual(args[:4], ["/usr/sbin/runuser", "-u", "nobody", "--"])
            self.assertEqual(kwargs, {"timeout": 260, "check": False})
            self.assertIn(self.metadata_sha, args)
            self.assertIn(self.identity["stock_report_sha256"], args)
            return subprocess.CompletedProcess(args, 0, json.dumps(good).encode(), b"")

        def upload(work, port, interpreter, src, target, maximum, checksum):
            target_root = "/run/ovs-webui-alma-solver-" + self.nonce + "/inputs/"
            self.assertTrue(target.startswith(target_root))
            events.append(target.removeprefix(target_root))
            if src.name == "rpmdb.headers":
                self.assertEqual(maximum, len(STOCK_HEADERS))
                self.assertEqual(checksum, good["source_headers_sha256"])

        with tempfile.TemporaryDirectory() as tmp, patch.object(solve.metadata, "verify_materialized", return_value=tree), patch.object(
                solve.stock.vm, "upload", side_effect=upload), patch.object(solve.stock.vm, "guest", side_effect=guest):
            self.assertEqual(self.observe(Path(tmp).resolve(), ("", STOCK_HEADERS)), good)
        self.assertEqual(events[0], "start")
        self.assertEqual(events[-2:], ["seal", "solve"])
        self.assertEqual(set(events[1:-2]), {"stock.json", "evidence/rpmdb.headers", "evidence/rpmdb-evidence.json",
                         "metadata/metadata.json", "metadata/nfv/repodata/pinned-primary.xml.gz",
                         "metadata/nfv/repodata/repomd.xml", "metadata/nfv/repodata/repomd.xml.asc",
                         *("code/" + name for name in solve.SOLVER_FILES)})
        with self.assertRaisesRegex(ValueError, "report identity differs"):
            solve.verify_guest_solution({**good, "run_attempt": 3}, self.identity, good["source_headers_sha256"])

    def test_sealed_guest_code_can_load_without_repository(self):
        with tempfile.TemporaryDirectory() as tmp:
            code = Path(tmp)
            for name in solve.SOLVER_FILES:
                shutil.copyfile(Path(solve.__file__).with_name(name), code / name)
            result = subprocess.run(
                [sys.executable, "-I", "-B", "-c",
                 "import runpy, sys; sys.path.insert(0, '.'); runpy.run_path('alma9_dry_solve.py')"],
                cwd=code, capture_output=True, text=True, timeout=20, check=False,
            )
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_reboot_invalidates_only_solver_evidence(self):
        bare = {**self.identity, "state": "observed"}
        response = subprocess.CompletedProcess([], 0, b"", b"")
        remote = Mock(return_value=response)
        with patch.object(solve.stock, "parse_identity", return_value=self.before):
            self.assertIs(solve.bind_solver_boot(bare, self.identity, self.before, self.nonce, remote), bare)
        with patch.object(solve.stock, "parse_identity", return_value={**self.before, "boot_id": "new"}):
            failed = solve.bind_solver_boot(bare, self.identity, self.before, self.nonce, remote)
        self.assertEqual(failed["reason"], "solver-guest-identity-unavailable")
        self.assertEqual(failed["state"], "unavailable")
        self.assertEqual(self.report["boot_id"], self.before["boot_id"])
