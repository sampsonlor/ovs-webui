from io import BytesIO
import hashlib
import json
import tarfile
import unittest

import noble_ovs_transition_inputs as inputs
from ubuntu_ovs_debs import BINARIES, SCHEMA


ARCH = "amd64"
POCKET, VERSION = inputs.SLOTS[ARCH]["prior"]


def release(pocket, arch=ARCH):
    package = f"main/binary-{arch}/Packages"
    return (f"Origin: Ubuntu\nSuite: {pocket}\nCodename: noble\nArchitectures: amd64 arm64\nComponents: main universe\n"
            f"SHA256:\n {'a' * 64} 256 {package}\n {'b' * 64} 128 {package}.xz\n")


def stanza(name, version=VERSION, arch=ARCH):
    return (f"Package: {name}\nVersion: {version}\nArchitecture: {arch}\nSource: openvswitch\nSize: 128\n"
            f"Filename: pool/main/o/openvswitch/{name}_{version}_{arch}.deb\nSHA256: {'c' * 64}\n"
            "Description: short\n folded long text\n")


class NobleOVSTransitionInputTests(unittest.TestCase):
    def test_extracts_only_the_exact_signed_amd64_index(self):
        exact = release(POCKET)
        self.assertEqual(inputs.release_index(exact, POCKET, ARCH)["main/binary-amd64/Packages.xz"], {"sha256": "b" * 64, "size": 128})
        for changed in (exact.replace("Codename: noble", "Codename: jammy"), exact + "Origin: Ubuntu\n",
                        exact.replace(" 256 ", " 999999999 "), exact.replace("SHA256:", "MD5Sum:")):
            with self.subTest(changed=changed), self.assertRaises(RuntimeError):
                inputs.release_index(changed, POCKET, ARCH)
        with self.assertRaisesRegex(RuntimeError, "pocket differs"):
            inputs.release_index(exact, "noble-updates", ARCH)

    def test_exact_pair_rejects_substitution_duplicate_fields_or_other_source(self):
        packages = "\n".join(stanza(name) for name in inputs.PACKAGES)
        result = inputs.selected_packages(packages, VERSION, ARCH)
        self.assertEqual(set(result), set(inputs.PACKAGES))
        self.assertTrue(all(row["version"] == VERSION for row in result.values()))
        for changed in (packages.replace("Source: openvswitch", "Source: other"), packages.replace("pool/main/o/", "pool/main/x/"),
                        packages + "\n" + stanza(inputs.PACKAGES[0]), packages.replace("\nSize: 128", "\nSize: 128\nSize: 129"),
                        packages.replace(VERSION, inputs.SLOTS[ARCH]["candidate"][1])):
            with self.subTest(changed=changed), self.assertRaises(RuntimeError):
                inputs.selected_packages(changed, VERSION, ARCH)

    def test_arm64_uses_its_own_signed_release_package_and_index(self):
        arch = "arm64"
        pocket, version = inputs.SLOTS[arch]["prior"]
        self.assertEqual((pocket, version), ("noble", "3.3.0-1ubuntu1"))
        release_text = release(pocket, arch)
        packages = "\n".join(stanza(name, version, arch) for name in inputs.PACKAGES)
        self.assertIn("main/binary-arm64/Packages.xz", inputs.release_index(release_text, pocket, arch))
        self.assertTrue(all(row["version"] == version for row in inputs.selected_packages(packages, version, arch).values()))
        with self.assertRaisesRegex(RuntimeError, "Packages identity"):
            inputs.release_index(release_text, pocket, ARCH)
        with self.assertRaisesRegex(RuntimeError, "one native"):
            inputs.selected_packages(packages, version, ARCH)
        with self.assertRaisesRegex(RuntimeError, "archive identity"):
            inputs.selected_packages(packages, VERSION, arch)

    def test_payload_review_hashes_elf_and_schema_without_extracting_files(self):
        buffers = BytesIO()
        schema = json.dumps({"name": "Open_vSwitch", "version": "8.5.0",
                             "tables": {name: {} for name in ("Open_vSwitch", "Bridge", "Port", "Interface")}}).encode()
        elf = b"\x7fELF\x02\x01\x01" + bytes(11) + (62).to_bytes(2, "little") + bytes(44)
        package = "openvswitch-switch"
        with tarfile.open(fileobj=buffers, mode="w") as bundle:
            for name, blob in {**dict.fromkeys(BINARIES[package], elf), SCHEMA: schema}.items():
                item = tarfile.TarInfo(name)
                item.mode = 0o755
                item.size = len(blob)
                bundle.addfile(item, BytesIO(blob))
        buffers.seek(0)
        with tarfile.open(fileobj=buffers, mode="r:") as bundle:
            result = inputs.inspect_payload(bundle, package, ARCH)
        buffers.seek(0)
        with tarfile.open(fileobj=buffers, mode="r:") as bundle, self.assertRaisesRegex(RuntimeError, "binary architecture differs"):
            inputs.inspect_payload(bundle, package, "arm64")
        self.assertEqual(result["bin/ovs-vswitchd"]["sha256"], hashlib.sha256(elf).hexdigest())
        self.assertEqual(result["vswitch.ovsschema"], {"sha256": hashlib.sha256(schema).hexdigest(), "size": len(schema), "version": "8.5.0"})


if __name__ == "__main__":
    unittest.main()
