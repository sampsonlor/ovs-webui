from contextlib import closing
import json
from pathlib import Path
import sqlite3
import struct
import subprocess
import tempfile
import unittest
from unittest.mock import Mock, patch

import alma9_stock_rpmdb as evidence


COMMIT = "b" * 40
RUN = 46123456789
ATTEMPT = 3
ROWS = [{"name": "libcap-ng", "epoch": 1, "version": "0.8.2", "release": "7.el9", "arch": "x86_64"},
        {"name": "rpm", "epoch": 0, "version": "4.16.1.3", "release": "43.el9_9", "arch": "x86_64"}]


def header(row, dependency=b"dependency\0"):
    entries = []
    store = bytearray()
    for tag, field in ((1000, "name"), (1001, "version"), (1002, "release"), (1022, "arch")):
        if field in row:
            entries.append(struct.pack(">4I", tag, 6, len(store), 1))
            store += row[field].encode("ascii") + b"\0"
    if row.get("epoch"):
        entries.append(struct.pack(">4I", 1003, 4, len(store), 1))
        store += struct.pack(">I", row["epoch"])
    entries.append(struct.pack(">4I", 1049, 8, len(store), 1))
    store += dependency
    return evidence.assets.HEADER_MAGIC + struct.pack(">II", len(entries), len(store)) + b"".join(entries) + store


def report():
    return {"architecture": "amd64", "commit": COMMIT, "boot_id": "745eaf1f-3ee3-49bc-ad11-3f05ece14672",
            "image": {"sha256": "c" * 64}, "observations": {"installed_rpms": {"state": "observed", "nevra": ROWS}}}


def result(code=0, output=b""):
    return subprocess.CompletedProcess([], code, output, b"")


STOCK_HEADERS = header(ROWS[1]) + header({"name": "gpg-pubkey"}) + header(ROWS[0])


class AlmaRPMDBEvidenceTests(unittest.TestCase):
    def test_header_export_framing_is_complete_and_reports_sorted_package_identity(self):
        self.assertEqual(evidence.exported_nevra(STOCK_HEADERS), ROWS)
        for data in (b"", STOCK_HEADERS[:-1], STOCK_HEADERS + b"\0", b"wrong data"):
            with self.subTest(size=len(data)), self.assertRaises(ValueError):
                evidence.exported_nevra(data)
        with patch.object(evidence, "MAX_HEADERS", 1), self.assertRaisesRegex(ValueError, "count budget"):
            evidence.exported_nevra(STOCK_HEADERS)

    def test_capture_uses_only_bounded_read_and_checks_before_and_after_identity(self):
        earlier = report()["observations"]["installed_rpms"]
        current = Mock(return_value=earlier)
        guest = Mock(return_value=result())
        export = Mock(return_value=result(0, STOCK_HEADERS))
        self.assertEqual(evidence.capture(guest, export, earlier, current), ("", STOCK_HEADERS))
        guest.assert_called_once_with(["/usr/bin/test", "-x", "/usr/bin/rpmdb"])
        export.assert_called_once_with()
        current.assert_called_once()

        for changed, reason in ((result(1, STOCK_HEADERS), "export-failed"), (result(0, header(ROWS[1])), "export-nevra-unproven"),
                                (result(0, STOCK_HEADERS[:-1]), "export-nevra-unproven")):
            self.assertEqual(evidence.capture(guest, lambda: changed, earlier, current), (reason, None))
        with patch.object(evidence, "MAX_EXPORT", 8):
            self.assertEqual(evidence.capture(guest, lambda: result(141, STOCK_HEADERS), earlier, current),
                             ("export-size-limit", None))
        self.assertEqual(evidence.capture(guest, export, earlier, lambda: {"state": "unavailable", "nevra": []}),
                         ("stock-nevra-reread-unavailable", None))
        self.assertEqual(evidence.capture(guest, export, earlier, lambda: {"state": "observed", "nevra": []}),
                         ("stock-nevra-changed", None))
        self.assertEqual(evidence.capture(Mock(return_value=result(1)), export, earlier, current), ("rpmdb-unavailable", None))
        guest = Mock()
        self.assertEqual(evidence.capture(guest, export, {"state": "unavailable", "nevra": []}, current), ("stock-nevra-unavailable", None))
        guest.assert_not_called()

    def test_binary_export_uses_existing_pinned_ssh_without_enlarging_normal_query_budget(self):
        data = header(ROWS[0], b"d" * (132 << 10) + b"\0") + header(ROWS[1])
        work = Path("/test/work")
        port = 34567
        with patch.object(evidence.vm, "command", return_value=result(0, data)) as run:
            self.assertEqual(evidence.guest_export(work, port).stdout, data)
            argv, actual_work = run.call_args.args
            self.assertEqual(actual_work, work)
            self.assertEqual(argv[:-1], evidence.vm.ssh_arguments(port))
            self.assertIn("/usr/bin/rpmdb --noplugins --exportdb", argv[-1])
            self.assertIn(f"head -c {evidence.MAX_EXPORT + 1}", argv[-1])
            self.assertNotIn("--importdb", argv[-1])
            self.assertEqual(run.call_args.kwargs, {"timeout": 70, "check": False})
        self.assertEqual(evidence.exported_nevra(data), ROWS)

    def test_receipt_is_separate_from_stock_report_and_bound_to_exact_run_image_and_bytes(self):
        stock = report()
        raw = (json.dumps(stock, indent=2) + "\n").encode("ascii")
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp).resolve()
            evidence.publish(directory, stock, raw, RUN, ATTEMPT, "", STOCK_HEADERS)
            expected = {evidence.RECEIPT, evidence.HEADERS}
            self.assertEqual({p.name for p in directory.iterdir()}, expected)
            self.assertEqual(evidence.verify(directory, stock, raw, RUN, ATTEMPT), STOCK_HEADERS)
            self.assertNotIn("export", stock)
            self.assertEqual(json.loads((directory / evidence.RECEIPT).read_bytes())["installed_nevra_sha256"], evidence.nevra_digest(ROWS))
            for different, body, run, attempt in ((stock, raw, RUN + 1, ATTEMPT), (stock, raw, RUN, ATTEMPT + 1),
                                                   (stock, raw + b"\n", RUN, ATTEMPT),
                                                   (dict(stock, image={"sha256": "f" * 64}), raw, RUN, ATTEMPT)):
                with self.assertRaisesRegex(ValueError, "identity differs"):
                    evidence.verify(directory, different, body, run, attempt)
            (directory / evidence.HEADERS).write_bytes(STOCK_HEADERS + b"\0")
            with self.assertRaisesRegex(ValueError, "bytes or installed NEVRA differ"):
                evidence.verify(directory, stock, raw, RUN, ATTEMPT)
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp).resolve()
            evidence.publish(directory, stock, raw, RUN, ATTEMPT, "export-failed", None)
            self.assertIsNone(evidence.verify(directory, stock, raw, RUN, ATTEMPT))
            self.assertFalse((directory / evidence.HEADERS).exists())

    def test_native_replay_requires_complete_header_bytes_and_private_db_destination(self):
        with tempfile.TemporaryDirectory() as temp:
            parent = Path(temp).resolve()

            def runner(reexport):
                def execute(argv, **options):
                    self.assertEqual(argv[0], "/usr/bin/rpmdb")
                    self.assertIn("_db_backend sqlite", argv)
                    self.assertIn("_rpmlock_path %{_dbpath}/.rpm.lock", argv)
                    private = Path(argv[argv.index("--dbpath") + 1])
                    self.assertTrue(private.is_relative_to(parent))
                    if argv[-1] == "--importdb":
                        self.assertEqual(options["input"], STOCK_HEADERS)
                        source = private / "writer.sqlite"
                        with closing(sqlite3.connect(source)) as writer:
                            self.assertEqual(writer.execute("PRAGMA journal_mode=WAL").fetchone(), ("wal",))
                            writer.execute("CREATE TABLE headers (body BLOB)")
                            writer.execute("INSERT INTO headers VALUES (?)", (reexport,))
                            writer.commit()
                            # Simulate RPM leaving the committed frames in the
                            # database and its persistent WAL at native close.
                            for suffix in ("", "-wal", "-shm"):
                                (private / ("rpmdb.sqlite" + suffix)).write_bytes(
                                    source.with_name(source.name + suffix).read_bytes())
                        return result()
                    self.assertEqual(argv[-1], "--exportdb")
                    self.assertFalse(any((private / ("rpmdb.sqlite" + suffix)).exists() for suffix in evidence.SQLITE_SIDECARS))
                    with closing(sqlite3.connect((private / "rpmdb.sqlite").as_uri() + "?mode=ro", uri=True)) as standalone:
                        self.assertEqual(standalone.execute("PRAGMA journal_mode").fetchone(), ("delete",))
                        return result(0, standalone.execute("SELECT body FROM headers").fetchone()[0])
                return execute

            reordered = header(ROWS[0]) + header(ROWS[1]) + header({"name": "gpg-pubkey"})
            target = parent / "proof"
            stages = []
            summary = evidence.replay(STOCK_HEADERS, ROWS, target, runner(reordered), report_stage=stages.append)
            self.assertEqual(summary["scope"], "stock-rpmdb-replay-only")
            self.assertEqual(summary["source_headers_sha256"], evidence.sha256(STOCK_HEADERS))
            self.assertTrue((target / "rpmdb.sqlite").is_file())
            self.assertCountEqual(list(target.iterdir()), [target / "rpmdb.sqlite"])
            self.assertEqual(stages, list(evidence.REPLAY_STAGES))
            modified = header(ROWS[0], b"other-provide\0") + header(ROWS[1]) + header({"name": "gpg-pubkey"})
            target = parent / "rejected"
            with self.assertRaisesRegex(ValueError, "changed exported RPM header bytes"):
                evidence.replay(STOCK_HEADERS, ROWS, target, runner(modified))
            self.assertFalse(target.exists())

    def test_private_checkpoint_rejects_an_unexpected_rollback_journal(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp).resolve()
            database = root / "rpmdb.sqlite"
            with closing(sqlite3.connect(database)) as initial:
                initial.execute("CREATE TABLE packages (data BLOB)")
            journal = root / "rpmdb.sqlite-journal"
            journal.write_bytes(b"unexpected private sidecar")
            with self.assertRaisesRegex(ValueError, "unexpected private RPMDB sidecar"):
                evidence.make_replay_standalone(database)
            self.assertTrue(journal.exists())


if __name__ == "__main__":
    unittest.main()
