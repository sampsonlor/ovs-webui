import copy
import hashlib
from io import BytesIO
import json
from pathlib import Path
import stat
import tempfile
import unittest
from unittest.mock import Mock
from urllib.error import HTTPError
from zipfile import ZipFile, ZipInfo

import alma9_rpm_pilot_inputs as inputs


class AlmaRPMPilotInputsTests(unittest.TestCase):
    def setUp(self):
        sha = "a" * 40
        self.run = dict(id=123, head_sha=sha, path=inputs.PACKAGE_WORKFLOW + "@refs/heads/main",
                        event="push", status="completed", conclusion="failure", run_attempt=2, head_branch="main",
                        repository=dict(full_name=inputs.REPOSITORY), head_repository=dict(full_name=inputs.REPOSITORY))
        self.job = dict(name="Native package pair build and inspection (amd64)", run_id=123, run_attempt=2,
                        head_sha=sha, status="completed", conclusion="success",
                        started_at="2026-11-29T02:00:00Z", completed_at="2026-11-29T02:10:00Z")
        self.artifact = dict(id=789, name="internal-linux-package-pair-amd64", expired=False, size_in_bytes=19,
                             workflow_run=dict(id=123, head_sha=sha), created_at="2026-11-29T02:04:00Z",
                             digest="sha256:" + "b" * 64)

    def test_same_repository_exact_revision_workflow_and_event_are_required(self):
        check = lambda run: inputs.check_run(run, 123, "a" * 40, inputs.PACKAGE_WORKFLOW, {"push"})
        check(self.run)
        for field, value in (("id", 987), ("head_sha", "b" * 40), ("path", inputs.STOCK_WORKFLOW),
                             ("head_repository", dict(full_name="foreign-fork/ovs-webui")), ("event", "pull_request"),
                             ("status", "in_progress"), ("head_branch", "other")):
            with self.subTest(field=field), self.assertRaises(ValueError):
                check({**self.run, field: value})

    def test_published_native_job_can_be_checked_while_other_matrix_jobs_run(self):
        pending = {**self.run, "status": "in_progress", "conclusion": None}
        inputs.check_run(pending, 123, "a" * 40, inputs.PACKAGE_WORKFLOW, {"push"},
                         statuses=("completed", "in_progress"))
        api = Mock()
        api.json.return_value = dict(total_count=1, jobs=[self.job])
        self.assertEqual(inputs.exact_job(api, pending, self.job["name"]), self.job)
        api.json.return_value["jobs"] = [{**self.job, "status": "in_progress", "conclusion": None}]
        with self.assertRaises(ValueError):
            inputs.exact_job(api, pending, self.job["name"])

    def test_native_job_must_have_succeeded_in_exact_attempt(self):
        api = Mock()
        api.json.return_value = dict(total_count=1, jobs=[self.job])
        self.assertEqual(inputs.exact_job(api, self.run, self.job["name"]), self.job)
        self.assertIn("/attempts/2/jobs", api.json.call_args.args[0])
        for key, value in (("head_sha", "c" * 40), ("run_attempt", 1), ("conclusion", "failure")):
            api.json.return_value["jobs"] = [{**self.job, key: value}]
            with self.subTest(key=key), self.assertRaises(ValueError):
                inputs.exact_job(api, self.run, self.job["name"])

    def test_reviews_select_only_committed_architecture_and_run_pins(self):
        for profile, expected_id, expected_head, jobs in (
            ("historical", 46208168761, "ac8f4c46bde8b48ffa9cbd36a5cf1b82df893494", (141175559737, 141175560090)),
            ("review-20261207", 47776942944, "961a2922c2bd5aabca675028fe93970e33319ea8", (146486362137, 146486361608)),
        ):
            for arch, job_id in zip(("amd64", "arm64"), jobs):
                run = {**self.run, "id": expected_id, "head_sha": expected_head, "run_attempt": 1,
                       "path": inputs.STOCK_WORKFLOW, "event": "workflow_dispatch", "conclusion": "success"}
                job = {**self.job, "run_id": expected_id, "head_sha": expected_head, "run_attempt": 1,
                       "name": f"AlmaLinux 9.9 stock preflight ({arch})", "id": job_id}
                api = Mock()
                api.json.side_effect = [run, {"total_count": 1, "jobs": [job]}]
                with self.subTest(profile=profile, arch=arch):
                    exact_run, exact_job, pins = inputs.reviewed_stock(profile, arch, api)
                    self.assertEqual((exact_run, exact_job), (run, job))
                    self.assertEqual(set(pins["artifacts"]), {"report", "rpmdb", "solver"})
                    self.assertEqual(api.json.call_args_list[0].args[0], inputs.run_route(expected_id))
                    if profile == "review-20261207":
                        self.assertEqual(pins["metadata_sha256"], inputs.metadata.REFRESHED_PROFILE.receipts[arch])
                        api.json.side_effect = [run, {"total_count": 1, "jobs": [{**job, "id": job_id + 1}]}]
                        with self.assertRaisesRegex(ValueError, "native solver job"):
                            inputs.reviewed_stock(profile, arch, api)
                    api.json.side_effect = [{**run, "head_sha": "b" * 40}]
                    with self.assertRaisesRegex(ValueError, "exact revision differs"):
                        inputs.reviewed_stock(profile, arch, api)

        api = Mock()
        with self.assertRaisesRegex(ValueError, "unknown reviewed stock source"):
            inputs.reviewed_stock("47776942944", "amd64", api)
        api.json.assert_not_called()

    def test_artifact_requires_exact_native_job_provenance_and_independent_pins(self):
        api = Mock()
        api.json.return_value = dict(total_count=1, artifacts=[self.artifact])
        pin = dict(id=789, sha256="b" * 64)
        check = lambda: inputs.exact_artifact(api, self.run, self.job, self.artifact["name"], 32, pin)
        self.assertEqual(check(), self.artifact)
        for key, value in (("id", 456), ("expired", True), ("digest", "sha256:" + "c" * 64), ("size_in_bytes", 33),
                           ("created_at", "2026-11-29T03:01:00Z"), ("workflow_run", dict(id=123, head_sha="c" * 40))):
            api.json.return_value["artifacts"] = [{**self.artifact, key: value}]
            with self.subTest(key=key), self.assertRaises(ValueError):
                check()
        api.json.return_value = dict(total_count=2, artifacts=[self.artifact, copy.deepcopy(self.artifact)])
        with self.assertRaises(ValueError):
            check()

    def test_archive_download_uses_no_auth_on_the_storage_redirect_and_hashes_bytes(self):
        with tempfile.TemporaryDirectory() as tmp:
            output = Path(tmp) / "proof.zip"
            contents = b"exact native bytes"
            digest = hashlib.sha256(contents).hexdigest()
            api = inputs.GitHub("local-test-only")
            reply = BytesIO(contents)
            reply.status = 200
            location = "https://productionresultssa0.blob.core.windows.net/actions-results/exact.zip"
            api.opener = Mock()
            api.opener.open.side_effect = [HTTPError("https://api.github.com", 302, "Moved", {"Location": location}, None), reply]
            api.download({**self.artifact, "digest": "sha256:" + digest, "size_in_bytes": len(contents)}, output)
            initial, redirected = [call.args[0] for call in api.opener.open.call_args_list]
            self.assertTrue(initial.full_url.startswith("https://api.github.com/repos/" + inputs.REPOSITORY))
            self.assertEqual(initial.get_header("Authorization"), "Bearer local-test-only")
            self.assertEqual(initial.get_header("Accept"), "application/vnd.github+json")
            self.assertEqual(redirected.full_url, location)
            self.assertIsNone(redirected.get_header("Authorization"))
            self.assertEqual(output.read_bytes(), contents)

    def test_foreign_storage_redirect_is_rejected_before_download(self):
        api = inputs.GitHub("local-test-only")
        api.opener = Mock()
        api.opener.open.side_effect = HTTPError("https://api.github.com", 302, "Moved",
                                              {"Location": "https://attacker.example/redirect"}, None)
        with self.assertRaisesRegex(ValueError, "storage origin differs"):
            api.download(self.artifact, Path("unused"))
        self.assertEqual(api.opener.open.call_count, 1)

    def test_zip_expands_only_allowlisted_regular_members(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            archive = folder / "sample.zip"
            target = folder / "expanded"
            target.mkdir()
            with ZipFile(archive, "w") as bundle:
                bundle.writestr("prior/reviewed.rpm", "known input")
                bundle.writestr("../unexpected", "do not extract")
            with self.assertRaisesRegex(ValueError, "ZIP layout"):
                inputs.unpack(archive, target, {"prior/reviewed.rpm": 24})
            inputs.unpack(archive, target, {"prior/reviewed.rpm": 24}, exact=False)
            self.assertEqual((target / "prior/reviewed.rpm").read_text(), "known input")
            self.assertFalse((folder / "unexpected").exists())
            with ZipFile(archive, "w") as bundle:
                info = ZipInfo("proof.json")
                info.create_system = 3
                info.external_attr = (stat.S_IFLNK | 0o777) << 16
                bundle.writestr(info, "../expanded")
            with self.assertRaisesRegex(ValueError, "member type"):
                inputs.unpack(archive, target, {"proof.json": 24})

    def test_pair_stages_only_exact_selected_application_format_on_both_architectures(self):
        for kind in ("rpm", "tar"):
            for arch, machine in (("amd64", "x86_64"), ("arm64", "aarch64")):
                for mutation in (None, "revision", "bytes", "wrong-format", "wrong-arch"):
                    with self.subTest(kind=kind, arch=arch, mutation=mutation):
                        self.check_application_pair(kind, arch, machine, mutation)

    def check_application_pair(self, kind, arch, machine, mutation):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            doc = dict(architecture=arch, release=1, packages={})
            files = {}
            selected = []
            for slot, version, commit in (("prior", "0.1.0", inputs.PRIOR_COMMIT), ("candidate", "0.1.1", "a" * 40)):
                filenames = {"rpm": f"{slot}/ovs-webui-{version}-1.{machine}.rpm",
                             "tar": f"{slot}/ovs-webui-{version}-1-linux-{arch}.tar.gz"}
                selected.append(filenames[kind])
                formats = {}
                for package_format, filename in filenames.items():
                    data = f"{slot}:{package_format}".encode()
                    formats[package_format] = {"file": filename, "sha256": hashlib.sha256(data).hexdigest()}
                    if package_format == kind and slot == "candidate":
                        if mutation == "bytes":
                            data = b"changed"
                        elif mutation == "wrong-format":
                            continue
                        elif mutation == "wrong-arch":
                            other_arch, other_machine = ("arm64", "aarch64") if arch == "amd64" else ("amd64", "x86_64")
                            filename = filename.replace(arch if kind == "tar" else machine,
                                                        other_arch if kind == "tar" else other_machine)
                    files[filename] = data
                doc["packages"][slot] = dict(commit=commit, version=version, formats=formats)
            if mutation == "revision":
                doc["packages"]["candidate"]["commit"] = "b" * 40

            def download(_, archive):
                with ZipFile(archive, "w") as bundle:
                    for name, data in files.items():
                        bundle.writestr(name, data)
                    bundle.writestr("pair.json", json.dumps(doc))

            api = Mock()
            api.download.side_effect = download
            if mutation:
                with self.assertRaises(ValueError):
                    inputs.package_inputs(folder, api, self.artifact, "a" * 40, arch, kind)
            else:
                inputs.package_inputs(folder, api, self.artifact, "a" * 40, arch, kind)
                actual = sorted(member.relative_to(folder / "pair").as_posix()
                                for member in (folder / "pair").rglob("*") if member.is_file())
                self.assertEqual(actual, sorted(["pair.json", *selected]))


if __name__ == "__main__":
    unittest.main()
