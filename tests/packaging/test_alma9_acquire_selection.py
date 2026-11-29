from copy import deepcopy
from dataclasses import replace
import hashlib
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch
from xml.etree import ElementTree

import alma9_acquire_selection as acquire
import alma9_asset_verify as assets
from test_alma9_asset_verify import synthetic_rpm


def selections(arch):
    candidates, sources = [], []
    origin, signer = acquire.metadata.source("nfv", arch)
    for pin in assets.rpm_pins(arch)[:2]:
        identity = {"name": pin.name, "epoch": 0, "version": pin.version, "release": pin.release,
                    "arch": pin.arch, "sha256": pin.sha256}
        candidates.append(identity)
        sources.append({**identity, "size": 100, "repository": "nfv", "signer": signer,
                        "url": origin + "Packages/" + pin.filename})
    return {"candidate_selection": {"packages": candidates}, "package_sources": sources}


def primary_document(rows, origin):
    ns = acquire.PRIMARY
    tree = ElementTree.Element(ns + "metadata")
    for row in rows:
        package = ElementTree.SubElement(tree, ns + "package", {"type": "rpm"})
        for name in ("name", "arch"):
            ElementTree.SubElement(package, ns + name).text = row[name]
        ElementTree.SubElement(package, ns + "version", {"epoch": str(row["epoch"]), "ver": row["version"], "rel": row["release"]})
        ElementTree.SubElement(package, ns + "checksum", {"type": "sha256"}).text = row["sha256"]
        ElementTree.SubElement(package, ns + "size", {"package": str(row["size"])})
        ElementTree.SubElement(package, ns + "location", {"href": row["url"][len(origin):]})
    return ElementTree.tostring(tree)


class AlmaAcquisitionTests(unittest.TestCase):
    def test_selected_source_paths_signers_and_exact_candidates_match_on_both_arches(self):
        for arch in assets.NATIVE_ARCH:
            value = selections(arch)
            self.assertEqual(len(acquire.selected_sources(value, arch, set())), 2)
            original = value["package_sources"][0]
            for field, bad in (("url", original["url"] + "?redirect=1"),
                               ("url", original["url"].replace("Packages/", "Packages/../Packages/")),
                               ("url", "https://unreviewed.invalid/packages.rpm"),
                               ("size", 0), ("size", True), ("sha256", "a" * 64),
                               ("signer", assets.ALMA_KEY), ("repository", "BaseOS")):
                with self.subTest(arch=arch, field=field, bad=bad), self.assertRaises(ValueError):
                    manipulated = deepcopy(value)
                    manipulated["package_sources"][0][field] = bad
                    acquire.selected_sources(manipulated, arch, set())
            with self.assertRaisesRegex(ValueError, "invalid selected RPM identity"):
                acquire.selected_sources(value, arch, {acquire.stock.nevra_key(original)})
            invalid_epoch = deepcopy(value)
            invalid_epoch["candidate_selection"]["packages"][0]["epoch"] = False
            with self.assertRaisesRegex(ValueError, "invalid selected RPM epoch"):
                acquire.selected_sources(invalid_epoch, arch, set())
            value["package_sources"][1] = original
            with self.assertRaisesRegex(ValueError, "invalid selected RPM identity"):
                acquire.selected_sources(value, arch, set())

    def test_primary_rejects_pinned_row_size_digest_location_and_identity_drift(self):
        arch = "arm64"
        value = selections(arch)
        selected = acquire.selected_sources(value, arch, set())
        origin, _ = acquire.metadata.source("nfv", arch)
        rows = value["package_sources"]
        acquire.primary_matches(primary_document(rows, origin), selected, origin)
        for field, bad in (("size", 101), ("sha256", "a" * 64), ("epoch", 1), ("url", rows[0]["url"] + "/elsewhere")):
            changed = [{**rows[0], field: bad}, rows[1]]
            with self.subTest(field=field), self.assertRaisesRegex(ValueError, "signed primary"):
                acquire.primary_matches(primary_document(changed, origin), selected, origin)
        for changed in (rows[:1], [*rows, rows[0]]):
            with self.assertRaisesRegex(ValueError, "signed primary"):
                acquire.primary_matches(primary_document(changed, origin), selected, origin)

    def test_package_digest_epoch_and_signed_payload_all_bind_before_retention(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory).resolve()
            pin = assets.rpm_pins("arm64")[0]
            content, (signature, header, payload) = synthetic_rpm(pin)
            pin = replace(pin, sha256=hashlib.sha256(content).hexdigest())
            key = (pin.name, 0, pin.version, pin.release, pin.arch)
            path = work / pin.filename
            path.write_bytes(content)
            with patch.object(acquire, "verify_detached") as verify:
                result = acquire.verify_package(path, key, pin, len(content), work)
                self.assertEqual(result, {"filename": pin.filename, "header_sha256": hashlib.sha256(header).hexdigest(),
                                          "payload_sha256": payload})
                verify.assert_called_once_with(work, signature, header, pin.signer)
                verify.reset_mock()
                with self.assertRaisesRegex(ValueError, "signed RPM epoch"):
                    acquire.verify_package(path, (pin.name, 1, *key[2:]), pin, len(content), work)
                changed = content[:-1] + b"!"
                path.write_bytes(changed)
                with self.assertRaisesRegex(ValueError, "RPM SHA-256"):
                    acquire.verify_package(path, key, pin, len(content), work)
                rematching = replace(pin, sha256=hashlib.sha256(changed).hexdigest())
                with self.assertRaisesRegex(ValueError, "signed RPM payload SHA-256"):
                    acquire.verify_package(path, key, rematching, len(content), work)
                verify.assert_not_called()

    def test_unavailable_native_solve_cannot_trigger_cache_or_network_acquisition(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory).resolve()
            stock, solve = work / "stock.json", work / "solve.json"
            stock.write_bytes(b"{}")
            solve.write_bytes(b'{"state":"unavailable"}')
            args = SimpleNamespace(stock_report=stock, solver_report=solve,
                                   solver_sha256=hashlib.sha256(solve.read_bytes()).hexdigest(), arch="amd64", commit="a" * 40)
            with patch.object(acquire.stock, "validate_report"), patch.object(acquire.metadata, "download") as fetch, \
                    patch.object(acquire, "copy_cached") as copy:
                with self.assertRaisesRegex(ValueError, "observed native solve required"):
                    acquire.materialize(args)
                fetch.assert_not_called()
                copy.assert_not_called()


if __name__ == "__main__":
    unittest.main()
