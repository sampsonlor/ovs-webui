import io
import json
from pathlib import Path
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "packaging"))

import build_artifacts as package


COMMIT = "ab" * 20
EPOCH = 1760000000


def elf(arch, trailer=b""):
    header = bytearray(64)
    header[:6] = b"\x7fELF\x02\x01"
    header[18:20] = package.TARGETS[arch][1].to_bytes(2, "little")
    return bytes(header) + trailer


def metadata(name, arch, **overrides):
    settings = {
        "GOOS": "linux",
        "GOARCH": arch,
        "CGO_ENABLED": "0",
        "vcs.revision": COMMIT,
        "vcs.modified": "false",
    } | overrides
    return {
        "Path": f"{package.MODULE}/cmd/{name}",
        "GoVersion": "go1.27.1",
        "Settings": [{"Key": key, "Value": value} for key, value in settings.items()],
    }


class BuildArtifactsTest(unittest.TestCase):
    def test_requires_the_exact_clean_release_revision_and_target(self):
        name = "ovs-mgrd"
        for arch in package.TARGETS:
            with self.subTest(arch=arch):
                package.validate_daemon(name, arch, COMMIT, elf(arch), metadata(name, arch))
        cases = [
            (elf("arm64"), metadata(name, "amd64"), "Linux ELF"),
            (b"unrelated", metadata(name, "amd64"), "Linux ELF"),
            (elf("amd64"), metadata("ovs-webd", "amd64"), "clean release"),
            (elf("amd64"), metadata(name, "amd64", GOOS="freebsd"), "clean release"),
            (elf("amd64"), metadata(name, "amd64", GOARCH="arm64"), "clean release"),
            (elf("amd64"), metadata(name, "amd64", CGO_ENABLED="1"), "clean release"),
            (elf("amd64"), metadata(name, "amd64", **{"vcs.modified": "true"}), "clean release"),
            (
                elf("amd64"),
                metadata(name, "amd64", **{"vcs.revision": "ba" * 20}),
                "clean release",
            ),
        ]
        for payload, info, error in cases:
            with self.subTest(info=info), self.assertRaisesRegex(ValueError, error):
                package.validate_daemon(name, "amd64", COMMIT, payload, info)

    def test_payload_is_explicit_and_tar_rebuild_is_identical(self):
        for arch in package.TARGETS:
            with self.subTest(arch=arch), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                binaries = root / "binaries"
                binaries.mkdir()
                for name in package.DAEMONS:
                    (binaries / name).write_bytes(elf(arch, name.encode("ascii")))
                units = [f"systemd/{name}.service" for name in package.DAEMONS]
                source_files = {entry: b"fixture\n" for entry in (*units, *package.EXAMPLES)}
                # Even a different working copy of an allowed file must stay out.
                live = root / "packaging" / units[0]
                live.parent.mkdir(parents=True)
                live.write_bytes(b"private fixture")

                def read_source(source, commit, path):
                    self.assertEqual(source, root)
                    self.assertEqual(commit, COMMIT)
                    return source_files[path]

                with patch.object(package, "source_file", side_effect=read_source), patch.object(
                    package, "binary_info", side_effect=lambda path: metadata(path.name, arch)
                ):
                    payload = package.load_payload(root, binaries, arch, COMMIT, "1.2.3", 1, EPOCH)

                manifest_path = f"{package.DOC}/BUILD-MANIFEST.json"
                expected = {
                    *(f"usr/libexec/{name}" for name in package.DAEMONS),
                    *(f"usr/lib/systemd/system/{name}.service" for name in package.DAEMONS),
                    *(f"{package.DOC}/{Path(path).name}" for path in package.EXAMPLES),
                    manifest_path,
                }
                self.assertEqual({item.path for item in payload}, expected)
                manifest = json.loads(next(item.content for item in payload if item.path == manifest_path))
                self.assertEqual(manifest["architecture"], arch)
                self.assertEqual(manifest["commit"], COMMIT)
                self.assertEqual(manifest["source_date_epoch"], EPOCH)
                self.assertEqual(set(manifest["files"]), expected - {manifest_path})
                for item in payload:
                    if item.path.startswith("usr/libexec/"):
                        self.assertEqual(item.mode, 0o755)
                        self.assertEqual(item.content, (binaries / Path(item.path).name).read_bytes())
                    elif item.path != manifest_path:
                        self.assertEqual(item.mode, 0o644)
                        self.assertEqual(item.content, b"fixture\n")
                    if item.path != manifest_path:
                        self.assertEqual(
                            manifest["files"][item.path],
                            {"mode": f"{item.mode:04o}", "sha256": package.sha256(item.content)},
                        )

                first, second = root / "first.tar.gz", root / "second.tar.gz"
                package.build_tar(first, payload, EPOCH)
                package.build_tar(second, payload, EPOCH)
                self.assertEqual(first.read_bytes(), second.read_bytes())
                with tarfile.open(fileobj=io.BytesIO(first.read_bytes()), mode="r:gz") as archive:
                    self.assertEqual(
                        {member.name for member in archive.getmembers() if member.isfile()}, expected
                    )
                    for item in payload:
                        member = archive.getmember(item.path)
                        self.assertEqual((member.uid, member.gid), (0, 0))
                        self.assertEqual(member.mode, item.mode)
                        self.assertEqual(member.mtime, EPOCH)
                        with archive.extractfile(member) as data:
                            self.assertEqual(data.read(), item.content)


if __name__ == "__main__":
    unittest.main()
