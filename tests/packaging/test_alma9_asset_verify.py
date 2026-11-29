import hashlib
from pathlib import Path
import struct
import tempfile
import unittest
from unittest.mock import patch

import alma9_asset_verify as verify


def header(*entries):
    index = bytearray()
    store = bytearray()
    for tag, kind, count, value in entries:
        index.extend(struct.pack(">IIII", tag, kind, len(store), count))
        store.extend(value)
    return verify.HEADER_MAGIC + struct.pack(">II", len(entries), len(store)) + index + store


def synthetic_rpm(pin):
    payload = b"zstd payload fixture"
    signature = b"detached signature fixture"
    record = bytes.fromhex("edabeedb") + bytes(92) + header((268, 7, len(signature), signature))
    record += bytes(-len(record) % 8)
    digest = hashlib.sha256(payload).hexdigest()
    fields = [(tag, 6, 1, value.encode() + b"\0") for tag, value in (
        (1000, pin.name), (1001, pin.version), (1002, pin.release), (1022, pin.arch))]
    metadata = header(*fields, (5092, 8, 1, digest.encode() + b"\0"), (5093, 4, 1, struct.pack(">I", 8)))
    return record + metadata + payload, (signature, metadata, digest)


def valid_signature(fingerprint, date=verify.SIGNATURE_DATE):
    return f"[GNUPG:] VALIDSIG {fingerprint} {date} 1794795150 0 4 0 1 10 00 {fingerprint}\n"


def key_listing(fingerprint):
    return f"pub:::::::::\nfpr:::::::::{fingerprint}:\nuid:::::::::Fixture:\n"


class AlmaAssetTests(unittest.TestCase):
    def test_only_exact_dated_architecture_and_single_cloud_record_are_accepted(self):
        for arch, checksum in verify.IMAGE_SHA256.items():
            filename = verify.image_name(arch)
            line = f"{checksum}  {filename}\n"
            verify.verify_cloud_metadata(line, arch)
            for changed in (line + line, line.replace(checksum, "f" * 64), line.replace("9.9", "9.8")):
                with self.subTest(arch=arch, value=changed), self.assertRaisesRegex(ValueError, "cloud image record differs"):
                    verify.verify_cloud_metadata(changed, arch)
        for changed in (valid_signature(verify.NFV_KEY), valid_signature(verify.ALMA_KEY) * 2):
            with self.assertRaisesRegex(ValueError, "signer differs"):
                verify.verify_signature_status(changed, verify.ALMA_KEY, verify.SIGNATURE_DATE)
        with self.assertRaisesRegex(ValueError, "signature date differs"):
            verify.verify_signature_status(valid_signature(verify.ALMA_KEY, "2026-11-15"), verify.ALMA_KEY, verify.SIGNATURE_DATE)
        with self.assertRaisesRegex(ValueError, "primary key count"):
            verify.verify_key(key_listing(verify.ALMA_KEY) + key_listing(verify.NFV_KEY), verify.ALMA_KEY)

    def test_rpm_signed_header_binds_identity_and_exact_payload(self):
        pin = verify.rpm_pins("arm64")[0]
        blob, expected = synthetic_rpm(pin)
        self.assertEqual(verify.rpm_metadata(blob, pin), expected)
        with self.assertRaisesRegex(ValueError, "signed RPM identity differs"):
            verify.rpm_metadata(blob, verify.rpm_pins("amd64")[0])
        with self.assertRaisesRegex(ValueError, "signed RPM payload SHA-256 differs"):
            verify.rpm_metadata(blob[:-1] + b"!", pin)
        with self.assertRaisesRegex(ValueError, "invalid RPM header bounds"):
            verify.rpm_metadata(blob[:104] + struct.pack(">I", 4097) + blob[108:], pin)

    def test_verify_reads_complete_pinned_inputs_and_keeps_evidence_scoped(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            arch = "arm64"
            image_dir = root / "images" / "aarch64"
            image_dir.mkdir(parents=True)
            (root / "rpms").mkdir()
            (root / "keys").mkdir()
            for key, fingerprint in verify.KEYS.items():
                (root / "keys" / key).write_text(fingerprint, encoding="ascii")
            image = image_dir / verify.image_name(arch)
            image.write_bytes(b"cloud bytes fixture")
            image_digest = hashlib.sha256(image.read_bytes()).hexdigest()
            (image_dir / "CHECKSUM").write_text(f"{image_digest}  {image.name}\n", encoding="ascii")
            (image_dir / "CHECKSUM.asc").write_text(verify.ALMA_KEY, encoding="ascii")
            pins = []
            for pin in verify.rpm_pins(arch):
                blob, _ = synthetic_rpm(pin)
                (root / "rpms" / pin.filename).write_bytes(blob)
                pins.append(verify.RPMPin(pin.name, pin.version, pin.release, pin.arch, hashlib.sha256(blob).hexdigest(), pin.signer))

            def fake_gpg(home, *args):
                if args[0] == "--with-colons":
                    return key_listing(Path(args[-1]).read_text())
                if args[0] == "--import":
                    return ""
                if Path(args[-1]).name == "CHECKSUM":
                    return valid_signature(Path(args[-2]).read_text())
                signed_header = Path(args[-1]).read_bytes()
                signer = verify.ALMA_KEY if b"unbound-libs\0" in signed_header else verify.NFV_KEY
                return valid_signature(signer)

            with patch.dict(verify.IMAGE_SHA256, {arch: image_digest}), patch.object(verify, "rpm_pins", return_value=pins), \
                    patch.object(verify, "gpg", side_effect=fake_gpg):
                evidence = verify.verify_assets(root, arch)
                self.assertEqual(evidence["scope"], "reviewed-assets-only")
                self.assertEqual(evidence["architecture"], arch)
                self.assertEqual([item["filename"] for item in evidence["rpms"]], [pin.filename for pin in pins])
                self.assertEqual(evidence["image"]["sha256"], image_digest)
                rpm = root / "rpms" / pins[-1].filename
                prior = rpm.read_bytes()
                rpm.write_bytes(prior + b"!")
                with self.assertRaisesRegex(ValueError, "RPM bytes differ"):
                    verify.verify_assets(root, arch)
                rpm.write_bytes(prior)
                image.write_bytes(b"substituted cloud bytes")
                with self.assertRaisesRegex(ValueError, "cloud image SHA-256 differs"):
                    verify.verify_assets(root, arch)


if __name__ == "__main__":
    unittest.main()
