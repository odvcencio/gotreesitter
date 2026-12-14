#!/usr/bin/env python3
"""Exercise W5's failure paths using complete synthetic paired receipts."""
import copy
import contextlib
import io
import json
import os
import re
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

import editor_latency_gate as gate


class CampaignTidyCommandTests(unittest.TestCase):
    def test_roles_differ_only_by_the_e_flag(self):
        base, head = gate.campaign_tidy_command("base"), gate.campaign_tidy_command("head")
        self.assertEqual(base, "go mod tidy -e")
        self.assertEqual(head, "go mod tidy")
        self.assertEqual(base.replace(" -e", ""), head)

    def test_unknown_role_is_refused(self):
        with self.assertRaises(ValueError):
            gate.campaign_tidy_command("other")

    # The generated commands of both paths. A stub "go" records its arguments and
    # the directory it ran in, and fails for "mod tidy" in a module named by
    # FAIL_IN; the script text is run with /campaign replaced by a temporary
    # directory.
    def _run(self, text, fail_in=""):
        with tempfile.TemporaryDirectory() as tmp:
            bindir = os.path.join(tmp, "bin")
            os.makedirs(bindir)
            for role in ("base", "head"):
                os.makedirs(os.path.join(tmp, "campaign", "modules", role))
            log = os.path.join(tmp, "log")
            stub = ("#!/bin/bash\n"
                    "echo \"$(basename \"$PWD\"): go $*\" >> \"$LOG\"\n"
                    "if [ \"$1 $2\" = 'mod tidy' ] && [ \"$(basename \"$PWD\")\" = \"$FAIL_IN\" ]; then exit 9; fi\n")
            path = os.path.join(bindir, "go")
            with open(path, "w") as f:
                f.write(stub)
            os.chmod(path, 0o755)
            env = dict(os.environ, PATH=bindir + os.pathsep + os.environ["PATH"], LOG=log, FAIL_IN=fail_in)
            script = text.replace("/campaign", os.path.join(tmp, "campaign"))
            proc = subprocess.run(["bash", "-c", script], env=env, capture_output=True, text=True)
            lines = open(log).read().splitlines() if os.path.exists(log) else []
            return proc.returncode, lines

    def test_setup_script_uses_e_for_base_only_and_stops_on_head_failure(self):
        code, lines = self._run(gate.campaign_setup_script())
        self.assertEqual(code, 0)
        self.assertEqual(lines, ["base: go mod tidy -e", "head: go mod tidy"])
        code, lines = self._run(gate.campaign_setup_script(), fail_in="head")
        self.assertNotEqual(code, 0, "a failing head tidy must fail the setup script")
        code, lines = self._run(gate.campaign_setup_script(), fail_in="base")
        self.assertNotEqual(code, 0)

    def test_language_commands_use_e_for_base_only_and_stop_on_head_failure(self):
        def script(role):
            return "\n".join(["set -euo pipefail"] + gate.campaign_role_commands(role, "rev", "go"))
        code, lines = self._run(script("base"))
        self.assertEqual(lines[0], "base: go mod tidy -e")
        self.assertTrue(lines[1].startswith("base: go test"), lines)
        code, lines = self._run(script("head"))
        self.assertEqual(lines[0], "head: go mod tidy")
        self.assertTrue(lines[1].startswith("head: go test"), lines)
        code, lines = self._run(script("head"), fail_in="head")
        self.assertNotEqual(code, 0, "a failing head tidy must fail the language script")
        self.assertEqual(lines, ["head: go mod tidy"], "the head test must not run after a failing tidy")


class HostedCampaignTests(unittest.TestCase):
    def test_powershell_source_validation_rejects_wrong_pair_and_patch(self):
        base, reviewed, head = "b"*40, "c"*40, "d"*40
        record = dict(gate.POWERSHELL_W5_POLICY, schema="w5-powershell-owner-decision-v1", exception="powershell-command-parameter-b03",
                      owner_approved=True, decision_sha256=gate.POWERSHELL_W5_DECISION_SHA256, failed_row_count=63,
                      failed_rows_sha256=gate.POWERSHELL_W5_ROWS_SHA256, base=base, base_tree="e"*40, reviewed_source=reviewed, reviewed_tree="f"*40)
        def git_call(root, *args):
            return {("rev-parse", "HEAD"):head, ("rev-parse", base+"^{tree}"):"e"*40,
                    ("rev-parse", reviewed+"^{tree}"):"f"*40}[args]
        def output(command, **kwargs):
            if "--parents" in command: return (head + " " + reviewed + "\n").encode()
            if "--name-only" in command: return b"scripts/editor_latency_gate.py\0"
            if "--binary" in command: return b"reviewed diff"
            if "patch-id" in command: return (record["reviewed_patch_id"] + " 0000000000000000000000000000000000000000\n").encode()
            raise AssertionError(command)
        with mock.patch.object(gate, "git", side_effect=git_call), mock.patch.object(gate.subprocess, "run"), mock.patch.object(gate.subprocess, "check_output", side_effect=output):
            self.assertEqual(gate.validate_powershell_source(Path("/source"), base, head, record), record)
            for wrong_base, wrong_head in (("0"*40, head), (base, "0"*40)):
                with self.assertRaises(ValueError): gate.validate_powershell_source(Path("/source"), wrong_base, wrong_head, record)
            for key, value in (("base_tree", "0"*40), ("reviewed_tree", "0"*40), ("reviewed_patch_id", "0"*40), ("decision_sha256", "0"*64)):
                with self.subTest(key=key), self.assertRaises(ValueError):
                    gate.validate_powershell_source(Path("/source"), base, head, dict(record, **{key:value}))
            def bad_output(command, **kwargs):
                if "--name-only" in command: return b"parser.go\0"
                return output(command, **kwargs)
            with mock.patch.object(gate.subprocess, "check_output", side_effect=bad_output), self.assertRaises(ValueError):
                gate.validate_powershell_source(Path("/source"), base, head, record)
            with mock.patch.object(gate.subprocess, "run", side_effect=subprocess.CalledProcessError(1, "merge-base")), self.assertRaises(subprocess.CalledProcessError):
                gate.validate_powershell_source(Path("/source"), base, head, record)
            def merge_output(command, **kwargs):
                if "--parents" in command: return (head + " " + reviewed + " " + "a"*40 + "\n").encode()
                return output(command, **kwargs)
            with mock.patch.object(gate.subprocess, "check_output", side_effect=merge_output), self.assertRaises(ValueError):
                gate.validate_powershell_source(Path("/source"), base, head, record)

    def test_role_cache_rejects_source_and_artifact_mutation(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "cache").mkdir()
            source = root / "patch"
            source.write_text("source")
            artifact = root / "cache/parser.so"
            artifact.write_text("artifact")
            (root / "identity.json").write_text("identity")
            (root / "cold-source.json").write_text("null")
            for name in ("compiler.before", "compiler.after"):
                (root / name).write_text("/cc " + "a" * 64 + "\n/cxx " + "b" * 64 + "\n")
            for name in ("environment.before", "environment.after"):
                (root / name).write_text("c" * 64 + "\n")
            expected = {"sources": gate.source_fingerprints([source]), "artifact": gate.digest(artifact),
                        "identity": gate.digest(root / "identity.json"), "fresh_proof_sha256": gate.digest(root / "cold-source.json"), "filename": "parser.so",
                        "compilers": [["/cc", "a" * 64], ["/cxx", "b" * 64]], "build_env": "c" * 64,
                        "image": "image", "image_id": "sha256:image"}
            with mock.patch.object(gate.subprocess, "check_output", return_value="sha256:image\n"):
                gate.verify_private_oracle(root, [source], expected)
                for path in (source, artifact, root / "identity.json", root / "cold-source.json"):
                    original = path.read_bytes()
                    path.write_bytes(b"tampered")
                    with self.assertRaises(ValueError):
                        gate.verify_private_oracle(root, [source], expected)
                    path.write_bytes(original)

    def test_lane_cache_scratch_and_unique_image(self):
        environment = {"GOCACHE": "/cache", "GOTMPDIR": "/go-tmp", "TMPDIR": "/tmp-dir", "GTS_EDITOR_LATENCY_IMAGE": "gotreesitter/test:unique"}
        with mock.patch.dict(os.environ, environment, clear=True):
            command = gate.campaign_docker_command(Path("/repo"), Path("/base"), Path("/out"), 1)
            self.assertIn("gotreesitter/test:unique", command)
            for mount in ("/cache:/lane-go-cache", "/go-tmp:/lane-go-tmp", "/tmp-dir:/lane-tmp"):
                self.assertIn(mount, command)
            self.assertIn("--no-chown", command)
            self.assertEqual(gate.campaign_go_environment(), "export GOCACHE=/lane-go-cache; export GOTMPDIR=/lane-go-tmp; export TMPDIR=/lane-tmp")

    def test_hosted_and_dedicated_limits_apply_to_same_paired_container(self):
        for environment, memory, gomemlimit in (
            ({}, "8g", "6GiB"),
            ({"GTS_EDITOR_LATENCY_MEMORY_LIMIT": "", "GOMEMLIMIT": ""}, "8g", "6GiB"),
            ({"GTS_EDITOR_LATENCY_MEMORY_LIMIT": "6g", "GOMEMLIMIT": "4GiB"}, "6g", "4GiB"),
        ):
            with self.subTest(environment=environment), mock.patch.dict(os.environ, environment, clear=True):
                command = gate.campaign_docker_command(Path("/repo"), Path("/base"), Path("/out"), 1)
                self.assertEqual(command, ["bash", Path("/repo/cgo_harness/docker/run_parity_in_docker.sh"),
                    "--out-root", Path("/out/harness"),
                    "--no-build", "--memory", memory, "--gomemlimit", gomemlimit,
                    "--cpuset-cpus", "1", "--cpus", "1", "--mount", "/base:/baseline:ro", "--mount", "/out:/campaign"])

    def test_build_only_keeps_artifacts_outside_checkout(self):
        command = gate.campaign_harness_command(Path("/repo"), Path("/out")) + ["--build-only"]
        self.assertEqual(command, ["bash", Path("/repo/cgo_harness/docker/run_parity_in_docker.sh"),
            "--out-root", Path("/out/harness"), "--build-only"])


class WorkExemptionHistoryTests(unittest.TestCase):
    def setUp(self):
        self.rows = [{"fixture_sha256": "digest", "cell": "cell", "class": "delete", "value": 30, "ceiling": 20, "expires_at_certificate": 2}]

    def test_unchanged_and_removals(self):
        gate.check_work_exemptions_shrink(self.rows, copy.deepcopy(self.rows))
        gate.check_work_exemptions_shrink(self.rows, [])

    def test_additions_readditions_and_substitutions_fail(self):
        for before, after in (([], self.rows), (self.rows, self.rows + [dict(self.rows[0], cell="other")]),
                              (self.rows, [dict(self.rows[0], cell="other")])):
            with self.subTest(before=before, after=after), self.assertRaises(ValueError):
                gate.check_work_exemptions_shrink(before, after)

    def test_every_receipt_field_is_immutable(self):
        for field in self.rows[0]:
            changed = copy.deepcopy(self.rows)
            changed[0][field] = "changed"
            with self.subTest(field=field), self.assertRaises(ValueError):
                gate.check_work_exemptions_shrink(self.rows, changed)

    def test_duplicates_fail(self):
        with self.assertRaises(ValueError):
            gate.check_work_exemptions_shrink(self.rows, self.rows * 2)


class CampaignLockTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.path = Path(self.temp.name) / "campaign.lock"

    def assert_locked(self):
        # A separate process must contend on the same inode. Do not substitute
        # a per-user or per-job lock to work around the permission failure.
        result = subprocess.run(["flock", "-n", str(self.path), "true"], capture_output=True)
        self.assertEqual(result.returncode, 1, result.stderr.decode())

    def test_creates_shared_readable_lock_and_releases_on_error(self):
        old_umask = os.umask(0o077)
        try:
            with self.assertRaisesRegex(RuntimeError, "campaign failed"):
                with gate.campaign_lock(self.path):
                    self.assertEqual(self.path.stat().st_mode & 0o777, 0o644)
                    self.assert_locked()
                    raise RuntimeError("campaign failed")
        finally:
            os.umask(old_umask)
        inode = self.path.stat().st_ino
        with gate.campaign_lock(self.path):
            self.assert_locked()
        self.assertEqual(self.path.stat().st_ino, inode)

    def test_existing_read_only_lock_serializes_processes(self):
        self.path.write_text("existing shared lock\n")
        self.path.chmod(0o444)
        inode = self.path.stat().st_ino
        code = """import sys
from pathlib import Path
import editor_latency_gate as gate
print('waiting', flush=True)
with gate.campaign_lock(Path(sys.argv[1])):
    print('acquired', flush=True)
"""
        with gate.campaign_lock(self.path):
            child = subprocess.Popen([sys.executable, "-c", code, str(self.path)],
                cwd=Path(gate.__file__).parent, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            try:
                self.assertEqual(child.stdout.readline().strip(), "waiting")
                with self.assertRaises(subprocess.TimeoutExpired):
                    child.communicate(timeout=0.2)
            except BaseException:
                child.kill()
                child.communicate()
                raise
        try:
            out, err = child.communicate(timeout=5)
            self.assertEqual(child.returncode, 0, err)
            self.assertEqual(out.strip(), "acquired")
        finally:
            if child.poll() is None:
                child.kill()
                child.communicate()
        self.assertEqual(self.path.stat().st_ino, inode)
        self.assertEqual(self.path.read_text(), "existing shared lock\n")
        self.assertEqual(self.path.stat().st_mode & 0o777, 0o444)


class Python1670ExceptionTests(unittest.TestCase):
    def setUp(self):
        self.fixtures = [{"language": "python", "sha256": gate.PYTHON_1670_FIXTURE}]
        self.oracles = [{
            "language": "python",
            "base_oracle": dict(gate.PYTHON_1670_ORACLE),
            "oracle": dict(gate.PYTHON_1670_ORACLE),
        }]
        self.rows = [
            {"language": "python", "workload": workload, "step": step,
             "counter": counter, "before": before, "after": after}
            for workload, step, counter, before, after in sorted(gate.PYTHON_1670_ROWS)
        ]

    def approved(self, rows):
        return gate.python_1670_approved_rows(
            self.fixtures, gate.PYTHON_1670_MANIFEST, gate.PYTHON_1670_BASE, self.oracles, rows)

    def test_only_the_nine_approved_rows_match(self):
        extra = dict(self.rows[-1], step=16)
        self.assertEqual(len(self.rows), 9)
        self.assertEqual(self.approved(self.rows + [extra]), self.rows)
        for changed in (self.rows[:-1], self.rows + [self.rows[0]],
                        self.rows[:-1] + [dict(self.rows[-1], after=117)]):
            with self.assertRaisesRegex(ValueError, "approved rows changed"):
                self.approved(changed)

    def test_rejects_changed_oracle_or_reviewed_source(self):
        self.oracles[0]["oracle"]["grammar_commit"] = "0" * 40
        with self.assertRaisesRegex(ValueError, "oracle mismatch"):
            self.approved(self.rows)
        with mock.patch.object(gate, "git", return_value="f" * 40), \
                mock.patch.object(gate.subprocess, "run"), \
                mock.patch.object(gate.subprocess, "check_output", side_effect=[b"", b"ccore_bind.go\0"]):
            with self.assertRaisesRegex(ValueError, "production inputs changed"):
                gate.validate_python_1670_exception(Path("."), gate.PYTHON_1670_BASE, "f" * 40)



class TypeScript1675ExceptionTests(unittest.TestCase):
    def setUp(self):
        self.fixtures = [{"language": "typescript", "sha256": gate.TYPESCRIPT_1675_FIXTURE}]
        self.oracles = [{
            "language": "typescript",
            "base_oracle": dict(gate.TYPESCRIPT_1675_ORACLE),
            "oracle": dict(gate.TYPESCRIPT_1675_ORACLE),
        }]
        self.rows = [
            {"language": "typescript", "workload": workload, "step": step,
             "counter": counter, "before": before, "after": after}
            for workload, step, counter, before, after in sorted(gate.TYPESCRIPT_1675_ROWS)
        ]

    def approved(self, rows):
        return gate.typescript_1675_approved_rows(
            self.fixtures, gate.TYPESCRIPT_1675_MANIFEST, gate.TYPESCRIPT_1675_BASE, self.oracles, rows)

    def test_only_the_approved_rows_match(self):
        extra = dict(self.rows[-1], step=99)
        self.assertEqual(self.approved(self.rows + [extra]), self.rows)
        for changed in (self.rows[:-1], self.rows + [self.rows[0]],
                        self.rows[:-1] + [dict(self.rows[-1], after=self.rows[-1]["after"] + 1)]):
            with self.assertRaisesRegex(ValueError, "approved rows changed"):
                self.approved(changed)

    def test_rejects_other_language_base_or_oracle(self):
        with self.assertRaisesRegex(ValueError, "fixture or base mismatch"):
            gate.typescript_1675_approved_rows(self.fixtures, gate.TYPESCRIPT_1675_MANIFEST, "0" * 40, self.oracles, self.rows)
        self.oracles[0]["oracle"]["grammar_commit"] = "0" * 40
        with self.assertRaisesRegex(ValueError, "oracle mismatch"):
            self.approved(self.rows)
        with mock.patch.object(gate, "git", return_value="f" * 40), \
                mock.patch.object(gate.subprocess, "run"), \
                mock.patch.object(gate.subprocess, "check_output", side_effect=[b"", b"ccore_bind.go\0"]):
            with self.assertRaisesRegex(ValueError, "production inputs changed"):
                gate.validate_typescript_1675_exception(Path("."), gate.TYPESCRIPT_1675_BASE, "f" * 40)

class Tsx1689ExceptionTests(unittest.TestCase):
    def setUp(self):
        self.fixtures = [{"language": "tsx", "sha256": gate.TSX_1689_FIXTURE}]
        self.oracles = [{
            "language": "tsx",
            "base_oracle": dict(gate.TSX_1689_ORACLE),
            "oracle": dict(gate.TSX_1689_ORACLE),
        }]
        self.rows = [
            {"language": "tsx", "workload": workload, "step": step,
             "counter": counter, "before": before, "after": after}
            for workload, step, counter, before, after in sorted(gate.TSX_1689_ROWS)
        ]

    def approved(self, rows):
        return gate.tsx_1689_approved_rows(
            self.fixtures, gate.TSX_1689_MANIFEST, gate.TSX_1689_BASE, self.oracles, rows)

    def test_only_the_approved_rows_match(self):
        extra = dict(self.rows[-1], step=99)
        self.assertEqual(self.approved(self.rows + [extra]), self.rows)
        for changed in (self.rows[:-1], self.rows + [self.rows[0]],
                        self.rows[:-1] + [dict(self.rows[-1], after=self.rows[-1]["after"] + 1)]):
            with self.assertRaisesRegex(ValueError, "approved rows changed"):
                self.approved(changed)

    def test_rejects_other_language_base_or_oracle(self):
        with self.assertRaisesRegex(ValueError, "fixture or base mismatch"):
            gate.tsx_1689_approved_rows(self.fixtures, gate.TSX_1689_MANIFEST, "0" * 40, self.oracles, self.rows)
        self.oracles[0]["oracle"]["grammar_commit"] = "0" * 40
        with self.assertRaisesRegex(ValueError, "oracle mismatch"):
            self.approved(self.rows)
        with mock.patch.object(gate, "git", return_value="f" * 40), \
                mock.patch.object(gate.subprocess, "run"), \
                mock.patch.object(gate.subprocess, "check_output", side_effect=[b"", b"ccore_bind.go\0"]):
            with self.assertRaisesRegex(ValueError, "production inputs changed"):
                gate.validate_tsx_1689_exception(Path("."), gate.TSX_1689_BASE, "f" * 40)

class Java1766ExceptionTests(unittest.TestCase):
    def setUp(self):
        self.fixtures = [{"language": "java", "sha256": gate.JAVA_1766_FIXTURE}]
        self.oracles = [{
            "language": "java",
            "base_oracle": dict(gate.JAVA_1766_ORACLE),
            "oracle": dict(gate.JAVA_1766_ORACLE),
        }]
        self.rows = [
            {"language": "java", "workload": workload, "step": step,
             "counter": counter, "before": before, "after": after}
            for workload, step, counter, before, after in sorted(gate.JAVA_1766_ROWS)
        ]

    def approved(self, rows):
        return gate.java_1766_approved_rows(
            self.fixtures, gate.JAVA_1766_MANIFEST, gate.JAVA_1766_BASE, self.oracles, rows)

    def test_only_the_approved_rows_match(self):
        extra = dict(self.rows[-1], step=99)
        self.assertEqual(self.approved(self.rows + [extra]), self.rows)
        for changed in (self.rows[:-1], self.rows + [self.rows[0]],
                        self.rows[:-1] + [dict(self.rows[-1], after=self.rows[-1]["after"] + 1)]):
            with self.assertRaisesRegex(ValueError, "approved rows changed"):
                self.approved(changed)

    def test_rejects_other_language_base_or_oracle(self):
        with self.assertRaisesRegex(ValueError, "fixture or base mismatch"):
            gate.java_1766_approved_rows(self.fixtures, gate.JAVA_1766_MANIFEST, "0" * 40, self.oracles, self.rows)
        self.oracles[0]["oracle"]["grammar_commit"] = "0" * 40
        with self.assertRaisesRegex(ValueError, "oracle mismatch"):
            self.approved(self.rows)
        with mock.patch.object(gate, "git", return_value="f" * 40), \
                mock.patch.object(gate.subprocess, "run"), \
                mock.patch.object(gate.subprocess, "check_output", side_effect=[b"", b"ccore_bind.go\0"]):
            with self.assertRaisesRegex(ValueError, "production inputs changed"):
                gate.validate_java_1766_exception(Path("."), gate.JAVA_1766_BASE, "f" * 40)

class JavaScript1770ExceptionTests(unittest.TestCase):
    def setUp(self):
        self.fixtures = [{"language": "javascript", "sha256": gate.JAVASCRIPT_1770_FIXTURE}]
        self.oracles = [{
            "language": "javascript",
            "base_oracle": dict(gate.JAVASCRIPT_1770_ORACLE),
            "oracle": dict(gate.JAVASCRIPT_1770_ORACLE),
        }]
        self.rows = [
            {"language": "javascript", "workload": workload, "step": step,
             "counter": counter, "before": before, "after": after}
            for workload, step, counter, before, after in sorted(gate.JAVASCRIPT_1770_ROWS)
        ]

    def approved(self, rows):
        return gate.javascript_1770_approved_rows(
            self.fixtures, gate.JAVASCRIPT_1770_MANIFEST, gate.JAVASCRIPT_1770_BASE, self.oracles, rows)

    def test_only_the_approved_rows_match(self):
        extra = dict(self.rows[-1], step=99)
        self.assertEqual(self.approved(self.rows + [extra]), self.rows)
        for changed in (self.rows[:-1], self.rows + [self.rows[0]],
                        self.rows[:-1] + [dict(self.rows[-1], after=self.rows[-1]["after"] + 1)]):
            with self.assertRaisesRegex(ValueError, "approved rows changed"):
                self.approved(changed)

    def test_rejects_other_language_base_or_oracle(self):
        with self.assertRaisesRegex(ValueError, "fixture or base mismatch"):
            gate.javascript_1770_approved_rows(self.fixtures, gate.JAVASCRIPT_1770_MANIFEST, "0" * 40, self.oracles, self.rows)
        with self.assertRaisesRegex(ValueError, "fixture or base mismatch"):
            gate.javascript_1770_approved_rows([{"language": "tsx", "sha256": gate.JAVASCRIPT_1770_FIXTURE}],
                                               gate.JAVASCRIPT_1770_MANIFEST, gate.JAVASCRIPT_1770_BASE, self.oracles, self.rows)
        self.oracles[0]["oracle"]["grammar_patch_identity"] = "0" * 64
        with self.assertRaisesRegex(ValueError, "oracle mismatch"):
            self.approved(self.rows)
        with mock.patch.object(gate, "git", return_value="f" * 40), \
                mock.patch.object(gate.subprocess, "run"), \
                mock.patch.object(gate.subprocess, "check_output", side_effect=[b"", b"ccore_bind.go\0"]):
            with self.assertRaisesRegex(ValueError, "production inputs changed"):
                gate.validate_javascript_1770_exception(Path("."), gate.JAVASCRIPT_1770_BASE, "f" * 40)

class GateTests(unittest.TestCase):
    def powershell_synthetic_approval(self):
        receipts = {}
        for f in self.m["fixtures"]:
            lang = f["language"]
            receipts[lang] = {}
            for role in ("base", "head"):
                a = self.admissions[role, lang]
                o = a["oracle"]
                o.update(grammar_subdir="src", grammar_patch_identity="none", sources_manifest_sha256=gate.POWERSHELL_W5_POLICY["oracle_sources_sha256"])
                if lang == "powershell":
                    o.update(grammar_repo=gate.POWERSHELL_W5_POLICY["oracle_repo"], grammar_commit=gate.POWERSHELL_W5_POLICY["oracle_" + role + "_commit"])
                    if role == "head":
                        for cell in a["cells"]:
                            for step in cell["steps"]:
                                step["counters"].update(tokens=103, reused_subtrees=97)
                                if cell["workload"] == "typing": step["counters"]["nodes"] = 103
                                else: step["counters"]["reused_bytes"] = 970
                gate.write_json(self.admission_path(role, lang), a)
                proof = {"schema":"w5-fresh-source-v1", "mode":"committed-parser-no-patch-no-regeneration", "language":lang,
                         "repo":o["grammar_repo"], "commit":o["grammar_commit"], "subdir":"src", "expected_parser":"src/parser.c", "actual_parser":"src/parser.c",
                         "parser_sha256":"a"*64, "abi":15, "sources":{"src/parser.c":"a"*64}, "artifact_sha256":o["grammar_artifact_sha256"]}
                receipts[lang][role] = (None, None, {"oracle":copy.deepcopy(o), "fresh_proof":proof, "compilers":[], "build_env":"env", "image_id":"image"})
        rows = []
        for bc, hc in zip(self.admissions["base", "powershell"]["cells"], self.admissions["head", "powershell"]["cells"]):
            for i, (bs, hs) in enumerate(zip(bc["steps"], hc["steps"])):
                for key in gate.WORK_COUNTERS + gate.REUSE_COUNTERS:
                    before, after = bs["counters"][key], hs["counters"][key]
                    if after < before * .98 if key in gate.REUSE_COUNTERS else after > before * 1.02:
                        rows.append({"language":"powershell", "workload":bc["workload"], "step":i, "counter":key, "before":before, "after":after})
        self.assertEqual(len(rows), 63)
        digest = gate.powershell_rowset_digest(rows)
        record = dict(gate.POWERSHELL_W5_POLICY, schema="w5-powershell-owner-decision-v1", exception="powershell-command-parameter-b03", owner_approved=True, decision_sha256=gate.POWERSHELL_W5_DECISION_SHA256,
                      failed_row_count=63, failed_rows_sha256=digest, base=self.base)
        return receipts, rows, digest, record

    def test_powershell_exception_is_exact_and_fail_closed(self):
        receipts, rows, row_digest, record = self.powershell_synthetic_approval()
        approval = {"record":record, "head":self.head}
        with mock.patch.object(gate, "POWERSHELL_W5_ROWS_SHA256", row_digest), mock.patch.object(gate, "digest", return_value=record["fixture_sha256"]):
            result = gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=receipts, powershell_approval=approval)
            self.assertEqual(result["applied_exceptions"], [{"name":"powershell-command-parameter-b03", "row_count":63, "rows_sha256":row_digest}])
            # Rechecking the same receipt after timing must apply exactly the same set.
            self.assertEqual(gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=receipts, powershell_approval=approval)["applied_exceptions"], result["applied_exceptions"])
            for broken in (None, {"record":record, "head":"f"*40}, {"record":dict(record, base="0"*40), "head":self.head}):
                output = io.StringIO()
                with contextlib.redirect_stdout(output), self.assertRaisesRegex(ValueError, "counter gate failed"):
                    gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=receipts, powershell_approval=broken)
                self.assertIn("W5 counter failure rows: 63", output.getvalue())
            with mock.patch.object(gate, "digest", return_value="0"*64), contextlib.redirect_stdout(io.StringIO()), self.assertRaisesRegex(ValueError, "counter gate failed"):
                gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=receipts, powershell_approval=approval)
            for mutation in (lambda rs: rs["powershell"]["head"][2].update(fresh_proof=None),
                             lambda rs: rs["powershell"]["base"][2]["oracle"].update(grammar_commit="0"*40)):
                broken = copy.deepcopy(receipts); mutation(broken)
                with contextlib.redirect_stdout(io.StringIO()), self.assertRaises(ValueError):
                    gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=broken, powershell_approval=approval)
            for bad_rows in (rows[:-1], rows+[rows[0]], rows[:-1]+[dict(rows[-1], after=rows[-1]["after"]+1)]):
                with self.assertRaises(ValueError):
                    gate.validate_powershell_rows(record, bad_rows, self.manifest, self.out, receipts)
            with self.assertRaises(ValueError):
                gate.validate_powershell_rows(record, rows, self.manifest, self.out, None)
            wrong_manifest = self.out / "wrong-manifest.json"
            wrong_manifest.write_text("{}")
            with self.assertRaises(ValueError):
                gate.validate_powershell_rows(record, rows, wrong_manifest, self.out, receipts)
            swapped = copy.deepcopy(receipts)
            swapped["powershell"]["base"], swapped["powershell"]["head"] = swapped["powershell"]["head"], swapped["powershell"]["base"]
            with self.assertRaises(ValueError):
                gate.validate_powershell_rows(record, rows, self.manifest, self.out, swapped)
            with contextlib.redirect_stdout(io.StringIO()):
                timed = gate.compare_timing(self.out, self.manifest, self.base, self.head, authenticated=receipts, powershell_approval=approval)
            self.assertEqual(timed["applied_exceptions"], result["applied_exceptions"])

    def test_every_counter_failure_is_reported_before_gate_fails(self):
        language = self.m["fixtures"][0]["language"]
        admission = copy.deepcopy(self.admissions["head", language])
        for cell in admission["cells"]:
            for step in cell["steps"]:
                step["counters"]["tokens"] = 103
                step["counters"]["reused_subtrees"] = 97
        gate.write_json(self.admission_path("head", language), admission)
        output = io.StringIO()
        with contextlib.redirect_stdout(output), self.assertRaisesRegex(ValueError, "deterministic counter gate failed"):
            gate.compare_counters(self.out, self.manifest, self.base, self.head)
        failures = gate.read_json(self.out / "counters.json")["failures"]
        lines = output.getvalue().splitlines()
        self.assertGreater(len(failures), 8)
        self.assertEqual(lines[0], f"W5 counter failure rows: {len(failures)}")
        self.assertEqual([json.loads(line.removeprefix("W5 counter failure: ")) for line in lines[1:]], failures)

    def test_source_replay_admits_identity_and_preserves_counter_failure(self):
        language = "tsx"
        receipts = {language: {}}
        for role, revision, patch_id in (("base", self.base, "a"*64), ("head", self.head, "b"*64)):
            admission = self.admissions[role, language]
            admission["oracle"].update(grammar_subdir="tsx/src", grammar_patch_identity=patch_id,
                                       grammar_artifact_sha256=patch_id, sources_manifest_sha256="f"*64)
            gate.write_json(self.admission_path(role, language), admission)
            oracle = dict(admission["oracle"], compiler_path="/usr/bin/cc")
            compiler = ["/usr/bin/cc", "d"*64]
            replay = dict(schema="w5-parent-source-replay-v1", role=role, role_revision=revision,
                          compiler=compiler, image="image", artifact=patch_id, patch_identity=patch_id,
                          locked={k:oracle["language" if k == "language" else "grammar_"+k]
                                  for k in ("language","repo","commit","subdir")})
            receipts[language][role] = (None, None, dict(
                image_id="image", oracle=oracle, fresh_proof=None, compilers=[compiler], build_env="env",
                artifact=patch_id, source_replay=replay,
                source_replay_digest=gate.sha(json.dumps(replay, sort_keys=True).encode())))
        def compare():
            return gate.compare_counters(self.out, self.manifest, self.base, self.head,
                                         authenticated=receipts, languages=[language])
        compare()
        self.admissions["head", language]["cells"][0]["steps"][0]["counters"]["tokens"] = 1000000000
        gate.write_json(self.admission_path("head",language), self.admissions["head",language])
        with self.assertRaisesRegex(ValueError, "counter"):
            compare()

    def test_authenticated_role_grammar_change_and_tampering(self):
        receipts = {}
        for f in self.m["fixtures"]:
            language = f["language"]
            receipts[language] = {}
            for role in ("base", "head"):
                admission = self.admissions[role, language]
                admission["oracle"].update(grammar_subdir="src", grammar_patch_identity="none", sources_manifest_sha256="f" * 64)
                if language == "go" and role == "head":
                    admission["oracle"].update(grammar_commit="b" * 40, grammar_artifact_sha256="b" * 64)
                    admission["initial_tree_sha256"] = "1" * 64
                    admission["cells"][0]["steps"][0]["tree_sha256"] = "2" * 64
                gate.write_json(self.admission_path(role, language), admission)
                cold_oracle = copy.deepcopy(admission["oracle"])
                cold_oracle["compiler_path"] = "/usr/bin/cc"
                proof = {"schema":"w5-fresh-source-v1", "mode":"committed-parser-no-patch-no-regeneration", "language":language,
                         "repo":cold_oracle["grammar_repo"], "commit":cold_oracle["grammar_commit"], "subdir":"src",
                         "expected_parser":"src/parser.c", "actual_parser":"src/parser.c", "parser_sha256":"a" * 64,
                         "abi":15, "sources":{"src/parser.c":"a" * 64}, "artifact_sha256":cold_oracle["grammar_artifact_sha256"]}
                receipts[language][role] = (None, None, {"oracle": cold_oracle, "fresh_proof":proof, "compilers": [["/usr/bin/cc", "a" * 64]], "build_env": "env", "image_id": "image"})
        result = gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=receipts)
        self.assertEqual(len(result["semantic_changes"]), 2)
        swapped = copy.deepcopy(receipts)
        swapped["go"]["base"], swapped["go"]["head"] = swapped["go"]["head"], swapped["go"]["base"]
        with self.assertRaises(ValueError):
            gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=swapped)
        wrong_compiler = copy.deepcopy(receipts)
        wrong_compiler["go"]["head"][2]["compilers"][0][1] = "b" * 64
        with self.assertRaises(ValueError):
            gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=wrong_compiler)
        for change in (
            lambda r: r["go"]["head"][2].update(fresh_proof=None),
            lambda r: r["go"]["head"][2].update(fresh_proof=copy.deepcopy(r["go"]["base"][2]["fresh_proof"])),
            lambda r: r["go"]["head"][2]["fresh_proof"].update(artifact_sha256="c" * 64),
            lambda r: r["go"]["head"][2]["fresh_proof"].update(mode="regenerated"),
            lambda r: r["go"]["head"][2]["fresh_proof"].update(abi=0),
            lambda r: r["go"]["head"][2]["fresh_proof"].update(actual_parser="generated/parser.c"),
        ):
            broken = copy.deepcopy(receipts)
            change(broken)
            with self.assertRaises(ValueError):
                gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=broken)
        original = copy.deepcopy(self.admissions["head", "go"])
        for mutation in (
            lambda a: a["oracle"].update(grammar_artifact_sha256="c" * 64),
            lambda a: a.update(revision=self.base),
            lambda a: a["cells"][0]["steps"][0].update(source_sha256="c" * 64),
        ):
            changed = copy.deepcopy(original)
            mutation(changed)
            gate.write_json(self.admission_path("head", "go"), changed)
            with self.assertRaises(ValueError):
                gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=receipts)
        changed = copy.deepcopy(original)
        changed["oracle"]["runtime_commit"] = "c" * 40
        receipts["go"]["head"][2]["oracle"] = copy.deepcopy(changed["oracle"])
        gate.write_json(self.admission_path("head", "go"), changed)
        with self.assertRaises(ValueError):
            gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=receipts)
        for key in ("compiler_path", "compiler_version", "sources_manifest_sha256"):
            changed = copy.deepcopy(original)
            changed["oracle"][key] = "changed"
            receipts["go"]["head"][2]["oracle"] = copy.deepcopy(changed["oracle"])
            gate.write_json(self.admission_path("head", "go"), changed)
            with self.subTest(key=key), self.assertRaises(ValueError):
                gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=receipts)
        same_grammar = copy.deepcopy(original)
        same_grammar["oracle"] = copy.deepcopy(self.admissions["base", "go"]["oracle"])
        receipts["go"]["head"][2]["oracle"] = copy.deepcopy(same_grammar["oracle"])
        gate.write_json(self.admission_path("head", "go"), same_grammar)
        with self.assertRaisesRegex(ValueError, "initial tree digest differs"):
            gate.compare_counters(self.out, self.manifest, self.base, self.head, authenticated=receipts)

    def test_lock_entry_is_language_specific(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "grammars").mkdir()
            lock = root / "grammars/languages.lock"
            lock.write_text("go https://example/go " + "a" * 40 + " src\nother https://example/other " + "b" * 40 + " src\n")
            entry = gate.lock_grammar(root, "go")
            gate.verify_locked_oracle(root, "go", entry)
            for field in entry:
                wrong = dict(entry, **{field: "wrong"})
                with self.assertRaises(ValueError):
                    gate.verify_locked_oracle(root, "go", wrong)
            lock.write_text(lock.read_text().replace("b" * 40, "c" * 40))
            self.assertEqual(gate.lock_grammar(root, "go"), entry)
            lock.write_text(lock.read_text() + "go https://example/bad " + "d" * 40 + " src\n")
            with self.assertRaises(ValueError):
                gate.lock_grammar(root, "go")
            lock.write_text("go https://example/go " + "a" * 40 + "\n")
            self.assertEqual(gate.lock_grammar(root, "go")["grammar_subdir"], "src")

    def test_generated_role_binds_revision_and_complete_lock(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "grammars").mkdir()
            (root / "grammars/languages.lock").write_text("grammar lock\n")
            module = root / "module"
            module.mkdir()
            lock = gate.write_campaign_role(module, "base", "a" * 40, root)
            source = (module / "campaign_role_test.go").read_text()
            self.assertEqual(lock, gate.sha(b"grammar lock\n"))
            for item in ("base", "/baseline", "a" * 40, lock):
                self.assertIn(item, source)
            with self.assertRaises(ValueError):
                gate.write_campaign_role(module, "base", "not-a-revision", root)

    def test_role_binding_rejects_changes_to_cold_inputs(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "grammars").mkdir()
            lock = root / "grammars/languages.lock"
            lock.write_text("baseline lock\n")
            patch = root / "baseline.patch"
            patch.write_text("baseline patch\n")
            module = root / "module"
            module.mkdir()
            revision = "a" * 40
            gate.write_campaign_role(module, "base", revision, root)
            config = module / "campaign_role_test.go"
            inputs = [lock, patch, config]
            cold = {"sources": gate.source_fingerprints(inputs), "identity": "b" * 64,
                    "compilers": [["/cc", "c" * 64], ["/cxx", "d" * 64]], "build_env": "e" * 64}
            for path in inputs:
                original = path.read_bytes()
                path.write_bytes(b"tampered")
                receipt = copy.deepcopy(cold)
                with self.subTest(path=path.name), self.assertRaises(ValueError):
                    gate.bind_private_role(module, "base", revision, root, inputs, receipt)
                self.assertEqual(receipt["sources"], cold["sources"])
                path.write_bytes(original)
            original_config = config.read_bytes()
            original_write = Path.write_text
            def mutate_during_write(path, data, *args, **kwargs):
                result = original_write(path, data, *args, **kwargs)
                if path == config:
                    patch.write_bytes(b"changed during config rewrite")
                return result
            receipt = copy.deepcopy(cold)
            with mock.patch.object(Path, "write_text", mutate_during_write), self.assertRaises(ValueError):
                gate.bind_private_role(module, "base", revision, root, inputs, receipt)
            self.assertEqual(receipt["sources"], cold["sources"])
            patch.write_text("baseline patch\n")
            config.write_bytes(original_config)
            receipt = copy.deepcopy(cold)
            gate.bind_private_role(module, "base", revision, root, inputs, receipt)
            self.assertEqual(receipt["sources"][str(lock)], cold["sources"][str(lock)])
            self.assertEqual(receipt["sources"][str(patch)], cold["sources"][str(patch)])
            self.assertNotEqual(receipt["sources"][str(config)], cold["sources"][str(config)])

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.out = Path(self.temp.name)
        self.manifest = Path(__file__).resolve().parents[1] / "cgo_harness/editor_latency/fixtures.json"
        self.m = gate.fixture_manifest(self.manifest)
        self.base = "b" * 40
        self.head = "c" * 40
        gate.write_json(self.out / "environment.json", {"base_revision": self.base, "head_revision": self.head})
        self.admissions = {}
        for role, revision in (("base", self.base), ("head", self.head)):
            (self.out / "admission" / role).mkdir(parents=True)
            for f in self.m["fixtures"]:
                cells = []
                for workload in gate.WORKLOADS.values():
                    count = len(f["typing_text"].encode()) if workload == "typing" else 2
                    cells.append({"workload": workload, "steps": [{"source_sha256": "d" * 64, "tree_sha256": "e" * 64, "has_error": False,
                        "counters": {"tokens": 100, "nodes": 100, "max_stacks": 1, "reused_subtrees": 100, "reused_bytes": 1000}} for _ in range(count)]})
                a = {"schema": "w5-edit-admission-v1", "revision": revision, "language": f["language"],
                     "fixture_sha256": f["sha256"], "manifest_sha256": gate.sha(self.manifest.read_bytes()),
                     "initial_tree_sha256": "f" * 64, "no_edit_allocs": 0,
                     "oracle": {"language": f["language"], "contract": "tree-sitter-c-v1", "binding_module": "github.com/tree-sitter/go-tree-sitter",
                        "binding_version": "v0.25.0", "binding_commit": "adc13ffd8b2c0b01b878fda9f7c422ce0df5fad3", "runtime_version": "0.27.1",
                        "runtime_commit": "10eb5ac119eec9cb4267a8e035066473983f5f3a", "grammar_commit": "a" * 40,
                        "grammar_artifact_path": "parser.so", "grammar_artifact_sha256": "a" * 64,
                        "grammar_compile_flags": "-std=c11 -fPIC -O2 -fno-strict-aliasing -fsigned-char -I .", "compiler_path": "cc", "compiler_version": "cc test",
                        "grammar_repo": "https://github.com/example/grammar", "grammar_linkage": "shared_dlopen",
                        "runtime_linkage": "static_cgo_test_binary", "transport": "cgo_parity_binding"}, "cells": cells}
                self.admissions[role, f["language"]] = a
                gate.write_json(self.admission_path(role, f["language"]), a)
        (self.out / "timing").mkdir()
        for f in self.m["fixtures"]:
            for role in ("base", "head"):
                self.write_bench(f, role)

    def admission_path(self, role, language):
        return self.out / "admission" / role / (language + ".json")

    def write_bench(self, f, role, multiplier=1, c_multiplier=1):
        lines = ["# status: incomplete", "# protocol: paired-alternating-seeds", "# role: " + ("baseline" if role == "base" else "head"),
                 "# GOMAXPROCS: 1", "# count per process: 1", "# benchtime: 750ms", "# build tags: treesitter_c_parity",
                 "# required benchmarks: " + ",".join(gate.NAMES)]
        for seed in range(1, 21):
            position = 1 if (seed % 2 == 1) == (role == "base") else 2
            lines.append(f"# seed: {seed}; position: {position}")
            for benchmark, workload in gate.WORKLOADS.items():
                edits = len(f["typing_text"].encode()) if workload == "typing" else 2
                for runtime in gate.BACKENDS:
                    ns = (1000 * multiplier if runtime.startswith("Go") else 100 * c_multiplier) * edits
                    lines.append(f"{benchmark}/{runtime} 10 {ns} ns/op {edits} edits/op 20 B/op 4 allocs/op")
            lines.append(f"# completed seed: {seed}; at: 2026-09-30T00:00:00Z")
        lines += ["# completed runs: 20", "# status: complete"]
        (self.out / "timing" / (f["language"] + "-" + role + ".txt")).write_text("\n".join(lines) + "\n")

    def compare(self):
        with contextlib.redirect_stdout(io.StringIO()):
            return gate.compare_timing(self.out, self.manifest, self.base, self.head)

    def test_complete_campaign_and_exact_five_percent_boundary(self):
        f = self.m["fixtures"][0]
        self.write_bench(f, "head", 1.05)
        result = self.compare()
        self.assertEqual(result["status"], "passed")
        self.assertEqual(len(result["cells"]), len(self.m["fixtures"]) * 3)

    def test_seed_fragments_preserve_all_samples_and_fail_closed(self):
        fixture = self.m["fixtures"][0]
        for role in ("base", "head"):
            source = self.out / "timing" / (fixture["language"] + "-" + role + ".txt")
            original = gate.parse_bench(source, role)
            text = source.read_text()
            header = text.split("# seed: ", 1)[0]
            fragments = []
            for seed in range(1, gate.RUNS + 1):
                start = text.index(f"# seed: {seed};")
                end = text.index("\n", text.index(f"# completed seed: {seed};", start))
                fragment = self.out / f"{role}-{seed}.txt"
                fragment.write_text(header + text[start:end + 1] + "# completed runs: 1\n# status: complete\n")
                fragments.append(fragment)
            combined = self.out / f"combined-{role}.txt"
            gate.combine_timing_seeds(fragments, combined, role)
            self.assertEqual(gate.parse_bench(combined, role), original)
            for broken in (fragments[:-1], fragments[::-1], fragments[:-1] + [fragments[0]]):
                with self.assertRaises(ValueError):
                    gate.combine_timing_seeds(broken, combined, role)
            last = fragments[-1]
            last.write_text(last.read_text().replace("# status: complete", "# status: incomplete"))
            with self.assertRaises(ValueError):
                gate.combine_timing_seeds(fragments, combined, role)

    def test_any_cell_above_five_percent_fails_even_if_c_slows(self):
        f = self.m["fixtures"][-1]
        self.write_bench(f, "head", 1.0501, c_multiplier=2)
        result = self.compare()
        self.assertEqual(result["status"], "failed")
        self.assertEqual(len([r for r in result["cells"] if not r["passed"]]), 3)

    def test_missing_duplicate_nan_and_incomplete_benchmarks_fail(self):
        f = self.m["fixtures"][0]
        path = self.out / "timing" / (f["language"] + "-head.txt")
        original = path.read_text()
        row = next(line for line in original.splitlines() if line.startswith("BenchmarkW5"))
        for broken in (original.replace(row + "\n", "", 1), original.replace(row + "\n", row + "\n" + row + "\n", 1),
                       original.replace("2000 ns/op", "nan ns/op", 1), original.replace("# status: complete", "# status: incomplete"),
                       original.replace("# completed seed: 20;", "# completed seed: 19;"), original.replace("# seed: 20;", "# seed: 19;"),
                       original.replace("750ms", "100ms"), original.replace("2 edits/op", "1 edits/op", 1)):
            with self.subTest(broken=broken[-100:]):
                path.write_text(broken)
                with self.assertRaises(ValueError): self.compare()
        path.write_text(original)

    def test_counter_ledger_and_correctness_identity_fail_closed(self):
        language = self.m["fixtures"][0]["language"]
        original = self.admissions["head", language]
        changes = [lambda a: a["cells"][0]["steps"][0]["counters"].update(tokens=103),
                   lambda a: a["cells"][0]["steps"][0]["counters"].update(reused_subtrees=97),
                   lambda a: a["cells"][0]["steps"][0].update(tree_sha256="a"*64),
                   lambda a: a["cells"].pop(), lambda a: a["cells"][2]["steps"].pop(),
                   lambda a: a.update(no_edit_allocs=1), lambda a: a.update(revision=self.base),
                   lambda a: a["oracle"].update(runtime_commit="a"*40)]
        for change in changes:
            a = copy.deepcopy(original); change(a)
            gate.write_json(self.admission_path("head", language), a)
            with self.assertRaises(ValueError): self.compare()

    def test_pairing_uses_matching_seeds(self):
        f = self.m["fixtures"][0]
        # A huge slowdown in one head sample cannot be hidden by sorting times
        # before pairing. Here the other 19 matching seeds remain equal.
        path = self.out / "timing" / (f["language"] + "-head.txt")
        text = path.read_text().replace("2000 ns/op", "200000 ns/op", 1)
        path.write_text(text)
        result = self.compare()
        row = result["cells"][0]
        self.assertEqual(row["paired_ratio"], 1)
        self.assertGreater(row["paired_max"], 1)

    def test_cold_and_warm_oracle_paths_preserve_content_identity_gate(self):
        language = self.m["fixtures"][0]["language"]
        a = copy.deepcopy(self.admissions["head", language])
        a["oracle"]["grammar_artifact_path"] = language + "-0123456789abcdef.so"
        gate.write_json(self.admission_path("head", language), a)
        result = self.compare()
        self.assertEqual(result["status"], "passed")
        self.assertEqual(result["oracles"][0]["oracle"], a["oracle"])
        # Cache location must never excuse different bytes or build provenance.
        for key in gate.oracle_identity(a["oracle"]):
            with self.subTest(key=key):
                broken = copy.deepcopy(a)
                broken["oracle"][key] = "b" + broken["oracle"][key][1:]
                gate.write_json(self.admission_path("head", language), broken)
                with self.assertRaises(ValueError):
                    self.compare()


    def prepare_w5_undo_exception(self):
        for role, count in (("base", 39), ("head", 35)):
            admission = self.admissions[role, "go"]
            step = admission["cells"][0]["steps"][1]
            step.update(source_sha256=gate.GO_1512_FIXTURE, tree_sha256=gate.GO_1512_TREE)
            step["counters"]["reused_subtrees"] = count
            gate.write_json(self.admission_path(role, "go"), admission)
        base = gate.canonical_go_admission(self.admissions["base", "go"])
        head = gate.canonical_go_admission(self.admissions["head", "go"])
        return base, head

    def test_w5_exception_is_strict_by_default_and_exact_when_simulated(self):
        base_hash, head_hash = self.prepare_w5_undo_exception()
        with self.assertRaisesRegex(ValueError, "deterministic counter gate failed"):
            gate.compare_counters(self.out, self.manifest, self.base, self.head)
        with mock.patch.object(gate, "GO_1512_BASE_ADMISSION", base_hash), mock.patch.object(gate, "GO_1512_HEAD_ADMISSION", head_hash):
            result = gate.compare_counters(self.out, self.manifest, self.base, self.head, gate.GO_1512_UNDO_EXCEPTION)
            self.assertEqual(len(result["applied_exceptions"]), 1)
            changed = self.admissions["head", "go"]
            changed["cells"][0]["steps"][0]["counters"]["nodes"] = 999
            gate.write_json(self.admission_path("head", "go"), changed)
            with self.assertRaisesRegex(ValueError, "receipt changed"):
                gate.compare_counters(self.out, self.manifest, self.base, self.head, gate.GO_1512_UNDO_EXCEPTION)

    def test_w5_exception_requires_matching_actual_compiler_and_artifact(self):
        base_hash, head_hash = self.prepare_w5_undo_exception()
        for role in ("base", "head"):
            a = self.admissions[role, "go"]
            a["oracle"]["compiler_version"] = "a different paired compiler"
            a["oracle"]["grammar_artifact_sha256"] = "1" * 64
            gate.write_json(self.admission_path(role, "go"), a)
        with mock.patch.object(gate, "GO_1512_BASE_ADMISSION", base_hash), mock.patch.object(gate, "GO_1512_HEAD_ADMISSION", head_hash):
            gate.compare_counters(self.out, self.manifest, self.base, self.head, gate.GO_1512_UNDO_EXCEPTION)
            a = self.admissions["head", "go"]
            a["oracle"]["grammar_artifact_sha256"] = "2" * 64
            gate.write_json(self.admission_path("head", "go"), a)
            with self.assertRaisesRegex(ValueError, "C oracle differs"):
                gate.compare_counters(self.out, self.manifest, self.base, self.head, gate.GO_1512_UNDO_EXCEPTION)

    def test_w5_exception_requires_real_pinned_approval_and_clean_checkout(self):
        with mock.patch.object(gate, "GO_1512_APPROVAL_SHA256", ""):
            with self.assertRaisesRegex(ValueError, "no approved receipt"):
                gate.validate_1512_undo_exception(self.out, gate.GO_1512_BASE, gate.GO_1512_REVIEWED, self.out / "missing")
        path = self.out / "simulated-owner-decision.json"
        path.write_text(json.dumps({"owner_approved": True, "base": gate.GO_1512_BASE, "reviewed_source": gate.GO_1512_REVIEWED, "exception": gate.GO_1512_UNDO_EXCEPTION}))
        with mock.patch.object(gate, "GO_1512_APPROVAL_SHA256", gate.sha(path.read_bytes())), mock.patch.object(gate, "git", return_value=gate.GO_1512_REVIEWED), mock.patch.object(gate.subprocess, "run"), mock.patch.object(gate.subprocess, "check_output", side_effect=[b"!! ignored-user-work\n"]):
            with self.assertRaisesRegex(ValueError, "clean checkout"):
                gate.validate_1512_undo_exception(self.out, gate.GO_1512_BASE, gate.GO_1512_REVIEWED, path)

    def test_b7_exception_requires_approval_and_binds_clean_exact_source(self):
        decision = self.out / "prospective-decision.json"
        decision.write_text(json.dumps(gate.GO_1512_B7_DECISION, separators=(",", ":")) + "\n")
        with mock.patch.object(gate, "GO_1512_B7_OWNER_APPROVED", False):
            with self.assertRaisesRegex(ValueError, "no owner approval"):
                gate.validate_b7_undo_exception(self.out, gate.GO_1512_B7_BASE, gate.GO_1512_B7_REVIEWED, decision)
        with mock.patch.object(gate, "GO_1512_B7_OWNER_APPROVED", True), mock.patch.object(gate, "git", return_value=gate.GO_1512_B7_REVIEWED), mock.patch.object(gate.subprocess, "run"):
            with self.assertRaisesRegex(ValueError, "base mismatch"):
                gate.validate_b7_undo_exception(self.out, "0" * 40, gate.GO_1512_B7_REVIEWED, decision)
            with mock.patch.object(gate.subprocess, "check_output", side_effect=[b"!! ignored\n"]):
                with self.assertRaisesRegex(ValueError, "clean checkout"):
                    gate.validate_b7_undo_exception(self.out, gate.GO_1512_B7_BASE, gate.GO_1512_B7_REVIEWED, decision)
            with mock.patch.object(gate.subprocess, "check_output", side_effect=[b"", b"parser.go\0"]):
                with self.assertRaisesRegex(ValueError, "production inputs changed"):
                    gate.validate_b7_undo_exception(self.out, gate.GO_1512_B7_BASE, gate.GO_1512_B7_REVIEWED, decision)
            with mock.patch.object(gate.subprocess, "check_output", side_effect=[b"", b"scripts/editor_latency_gate.py\0"]):
                self.assertEqual(gate.validate_b7_undo_exception(self.out, gate.GO_1512_B7_BASE, gate.GO_1512_B7_REVIEWED, decision), gate.GO_1512_B7_UNDO_EXCEPTION)
            decision.write_text("tampered")
            with mock.patch.object(gate.subprocess, "check_output", side_effect=[b"", b""]):
                with self.assertRaisesRegex(ValueError, "decision digest mismatch"):
                    gate.validate_b7_undo_exception(self.out, gate.GO_1512_B7_BASE, gate.GO_1512_B7_REVIEWED, decision)
            forged = copy.deepcopy(gate.GO_1512_B7_DECISION)
            forged["row"]["after"] = 34
            decision.write_text(json.dumps(forged, separators=(",", ":")) + "\n")
            with mock.patch.object(gate, "GO_1512_B7_APPROVAL_SHA256", gate.sha(decision.read_bytes())), mock.patch.object(gate.subprocess, "check_output", side_effect=[b"", b""]):
                with self.assertRaisesRegex(ValueError, "decision content mismatch"):
                    gate.validate_b7_undo_exception(self.out, gate.GO_1512_B7_BASE, gate.GO_1512_B7_REVIEWED, decision)

    def test_b7_exception_allows_only_reviewed_counter_row(self):
        base_hash, head_hash = self.prepare_w5_undo_exception()
        with mock.patch.object(gate, "GO_1512_BASE_ADMISSION", base_hash), mock.patch.object(gate, "GO_1512_HEAD_ADMISSION", head_hash):
            with self.assertRaisesRegex(ValueError, "counter gate failed"):
                gate.compare_counters(self.out, self.manifest, self.base, self.head)
            result = gate.compare_counters(self.out, self.manifest, self.base, self.head, gate.GO_1512_B7_UNDO_EXCEPTION)
            self.assertEqual(len(result["applied_exceptions"]), 1)
            a = self.admissions["head", "go"]
            a["cells"][0]["steps"][1]["counters"]["reused_subtrees"] = 34
            gate.write_json(self.admission_path("head", "go"), a)
            with self.assertRaises(ValueError):
                gate.compare_counters(self.out, self.manifest, self.base, self.head, gate.GO_1512_B7_UNDO_EXCEPTION)

    # Subset runs: one language per CI job, with the same checks and thresholds.
    def test_subset_runs_only_named_languages_in_manifest_order(self):
        names = [f["language"] for f in self.m["fixtures"]]
        self.assertEqual(gate.parse_languages(None), None)
        self.assertEqual([f["language"] for f in gate.selected_fixtures(self.m, None)], names)
        self.assertEqual([f["language"] for f in gate.selected_fixtures(self.m, ["powershell", "go"])], ["go", "powershell"])
        for bad in (["nope"], [], ["go", "nope"]):
            with self.assertRaisesRegex(ValueError, "unknown language"):
                gate.selected_fixtures(self.m, bad)
        for bad in ("", "go,", "go,go", "Go", "../go"):
            with self.assertRaises(ValueError):
                gate.parse_languages(bad)
        result = None
        with contextlib.redirect_stdout(io.StringIO()):
            result = gate.compare_timing(self.out, self.manifest, self.base, self.head, languages=["go"])
        self.assertEqual({c["language"] for c in result["cells"]}, {"go"})
        self.assertEqual(len(result["cells"]), 3)
        self.assertEqual({r["language"] for r in result["counter_rows"]}, {"go"})

    def test_subset_receipt_is_marked_and_unrestricted_receipt_is_unchanged(self):
        full = self.compare()
        self.assertEqual(full["schema"], "w5-editor-latency-receipt-v1")
        self.assertNotIn("languages", full)
        self.assertNotIn("complete", full)
        self.assertTrue((self.out / "summary.md").read_text().startswith("W5 editor latency: **passed**"))
        self.assertNotIn("languages", gate.read_json(self.out / "counters.json"))
        with contextlib.redirect_stdout(io.StringIO()):
            part = gate.compare_timing(self.out, self.manifest, self.base, self.head, languages=["python"])
        self.assertEqual(part["schema"], "w5-editor-latency-subset-receipt-v1")
        self.assertIs(part["complete"], False)
        self.assertEqual(part["languages"], ["python"])
        self.assertIn("(subset: python; not a complete receipt)", (self.out / "summary.md").read_text())
        self.assertEqual(gate.read_json(self.out / "counters.json")["languages"], ["python"])

    def test_subset_judges_only_its_languages(self):
        # A regression in another language does not fail this run; one in this language does.
        python = next(f for f in self.m["fixtures"] if f["language"] == "python")
        php = next(f for f in self.m["fixtures"] if f["language"] == "php")
        self.write_bench(php, "head", 1.50)
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(gate.compare_timing(self.out, self.manifest, self.base, self.head, languages=["python"])["status"], "passed")
            self.assertEqual(gate.compare_timing(self.out, self.manifest, self.base, self.head, languages=["php"])["status"], "failed")
        self.assertEqual(self.compare()["status"], "failed")
        self.write_bench(php, "head")
        self.write_bench(python, "head", 1.0501)
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(gate.compare_timing(self.out, self.manifest, self.base, self.head, languages=["python"])["status"], "failed")

    def test_subset_counter_failure_in_own_language_still_fails(self):
        a = self.admissions["head", "java"]
        a["cells"][0]["steps"][0]["counters"]["tokens"] = 103
        gate.write_json(self.admission_path("head", "java"), a)
        with contextlib.redirect_stdout(io.StringIO()):
            gate.compare_counters(self.out, self.manifest, self.base, self.head, languages=["python"])
            with self.assertRaisesRegex(ValueError, "counter gate failed"):
                gate.compare_counters(self.out, self.manifest, self.base, self.head, languages=["java"])

    def test_go_exception_applies_in_go_run_and_must_match_once_there(self):
        base_hash, head_hash = self.prepare_w5_undo_exception()
        with mock.patch.object(gate, "GO_1512_BASE_ADMISSION", base_hash), mock.patch.object(gate, "GO_1512_HEAD_ADMISSION", head_hash):
            result = gate.compare_counters(self.out, self.manifest, self.base, self.head, gate.GO_1512_UNDO_EXCEPTION, languages=["go"])
            self.assertEqual(len(result["applied_exceptions"]), 1)
            # The same owner-approved row is not excused in a run without the exception.
            with self.assertRaisesRegex(ValueError, "counter gate failed"):
                gate.compare_counters(self.out, self.manifest, self.base, self.head, languages=["go"])
            # A run that names the exception but lacks its language cannot match the row.
            with self.assertRaisesRegex(ValueError, "did not match exactly once"):
                gate.compare_counters(self.out, self.manifest, self.base, self.head, gate.GO_1512_UNDO_EXCEPTION, languages=["python"])
            # Other languages are unaffected by the Go row, and the other run still passes.
            gate.compare_counters(self.out, self.manifest, self.base, self.head, languages=["python"])

    def test_campaign_ignores_go_receipts_when_go_is_not_selected(self):
        sentinel = RuntimeError("stopped after validation")
        receipt = self.out / "receipt-file"
        for languages, used in ((["python"], False), (["go"], True), (["go", "python"], True), (None, True)):
            out = self.out / ("campaign-" + "-".join(languages or ["all"]))
            with self.subTest(languages=languages), \
                    mock.patch.object(gate, "git", return_value=self.head), mock.patch.object(gate, "clean_revision"), \
                    mock.patch.object(gate, "check_work_exemptions_history"), mock.patch.object(gate, "run_checked"), \
                    mock.patch.object(gate, "fetch_fixtures", side_effect=sentinel), \
                    mock.patch.object(gate, "validate_1512_undo_exception", return_value=gate.GO_1512_UNDO_EXCEPTION) as validate, \
                    mock.patch.object(gate, "validate_b7_undo_exception", return_value=gate.GO_1512_B7_UNDO_EXCEPTION) as validate_b7:
                with self.assertRaises(RuntimeError):
                    gate.campaign(Path(__file__).resolve().parents[1], self.base, out, receipt, None, languages)
                self.assertEqual(validate.called, used)
                with self.assertRaises(RuntimeError):
                    gate.campaign(Path(__file__).resolve().parents[1], self.base, out.with_name(out.name + "-b7"), None, receipt, languages)
                self.assertEqual(validate_b7.called, used)

    def test_campaign_still_forbids_two_exceptions_in_any_run(self):
        with mock.patch.object(gate, "git", return_value=self.head), mock.patch.object(gate, "clean_revision"):
            with self.assertRaisesRegex(ValueError, "multiple W5 exceptions"):
                gate.campaign(Path(__file__).resolve().parents[1], self.base, self.out / "x", Path("a"), Path("b"), ["python"])

    def test_powershell_approval_is_selected_only_in_its_run(self):
        sentinel = RuntimeError("stopped after selection")
        for languages, used in ((["go"], False), (["powershell"], True), (None, True)):
            with self.subTest(languages=languages), mock.patch.dict(os.environ, {"GTS_W5_PRIVATE_C_CACHE": "1"}), \
                    mock.patch.object(gate, "check_env"), mock.patch.object(gate, "clean_private_inputs"), \
                    mock.patch.object(gate, "git", return_value=self.head), mock.patch.object(gate, "clean_revision"), \
                    mock.patch.object(gate, "select_powershell_approval", return_value=None) as select, \
                    mock.patch.object(gate, "check_work_exemptions_history", side_effect=sentinel):
                with self.assertRaises(RuntimeError):
                    gate.campaign(Path(__file__).resolve().parents[1], self.base, self.out / "ps", None, None, languages)
                self.assertEqual(select.called, used)

    def test_unknown_language_is_a_command_line_error(self):
        script = Path(__file__).resolve().parent / "editor_latency_gate.py"
        for text, message in (("nope", "unknown language"), ("go,nope", "unknown language"), ("go,go", "duplicate language")):
            done = subprocess.run([sys.executable, str(script), "run", "--base", "x", "--output", str(self.out / "never"), "--languages", text], capture_output=True, text=True)
            self.assertEqual(done.returncode, 1, done.stderr)
            self.assertIn("W5 gate failed: ", done.stderr)
            self.assertIn(message, done.stderr)
        self.assertFalse((self.out / "never").exists())

    def test_workflow_languages_match_the_manifest(self):
        path = os.environ.get("GTS_TEST_GATE_WORKFLOW")
        text = Path(path) if path else Path(__file__).resolve().parents[1] / ".github/workflows/ci.yml"
        found = re.search(r"(?ms)^  editor_latency:\n(.*?)(?=^  [A-Za-z_][A-Za-z0-9_-]*:\n)", text.read_text())
        self.assertIsNotNone(found)
        matrix = re.search(r"language: \[([^\]]*)\]", found.group(1))
        self.assertIsNotNone(matrix)
        self.assertEqual([n.strip() for n in matrix.group(1).split(",")], [f["language"] for f in self.m["fixtures"]])


class DetailedArtifactPolicyTests(unittest.TestCase):
    def test_detailed_outputs_stay_local_and_verdicts_remain(self):
        path = os.environ.get("GTS_TEST_GATE_WORKFLOW")
        workflow = Path(path) if path else Path(__file__).resolve().parents[1] / ".github/workflows/ci.yml"
        text = workflow.read_text()
        def section(name):
            found = re.search(r"(?ms)^  " + re.escape(name) + r":\n(.*?)(?=^  [A-Za-z_][A-Za-z0-9_-]*:\n|\Z)", text)
            self.assertIsNotNone(found, name)
            return found.group(1)
        for name in ("race_root_shards", "race_root_isolated", "v1_edit_sessions", "perf-regression"):
            with self.subTest(job=name):
                self.assertNotIn("actions/upload-artifact@", section(name))
        v1 = section("v1_edit_sessions")
        self.assertIn("Last session: route=", v1)
        self.assertIn('exit "$status"', v1)
        self.assertIn('"$evidence/summary.json"', v1)
        self.assertIn("GITHUB_STEP_SUMMARY", section("perf-regression"))
        self.assertIn("actions/upload-artifact@", section("parity_report"))
        self.assertIn("-strict", section("parity_report"))
        build = section("build")
        for gate in ("race_root", "race_packages", "v1_edit_sessions"):
            self.assertIn("- " + gate, build)


if __name__ == "__main__":
    unittest.main()
