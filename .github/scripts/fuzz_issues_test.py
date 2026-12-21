#!/usr/bin/env python3
"""Regression tests for the nightly fuzz issue tracker."""
import contextlib
import importlib.util
import io
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from types import SimpleNamespace
from unittest.mock import patch

SCRIPT = Path(__file__).with_name("fuzz_issues.py").resolve()
MODULE = "github.com/odvcencio/gotreesitter"
spec = importlib.util.spec_from_file_location("fuzz_issues", SCRIPT)
fuzz_issues = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fuzz_issues)


class FuzzIssuesTests(unittest.TestCase):
    def collect(self, root, package, relative_path):
        log = root / "fuzz.log"
        output = root / "result.json"
        log.write_text(f"--- FAIL: FuzzCollision (1s)\nFailing input written to {relative_path}\n")
        subprocess.run(
            [sys.executable, str(SCRIPT), "collect", "--log", str(log), "--package", package,
             "--target", "FuzzCollision", "--exit-code", "1", "--out", str(output)],
            cwd=root, text=True, capture_output=True, check=True,
        )
        return json.loads(output.read_text())

    def test_open_issues_paginates_and_filters_pull_requests(self):
        issue = {"number": 12, "title": "fuzz-nightly: package#Target", "body": "body"}
        later = {"number": 14, "title": "other"}
        pages = [[issue], [{"number": 13, "pull_request": {}}, later]]
        response = subprocess.CompletedProcess([], 0, stdout=json.dumps(pages))
        with patch.object(fuzz_issues.subprocess, "run", return_value=response) as run:
            issues = fuzz_issues.Gh("owner/repo", False, None).open_issues()

        self.assertEqual(issues, [issue, later])
        run.assert_called_once_with(
            ["gh", "api", "--paginate", "--slurp",
             "repos/owner/repo/issues?state=open&labels=fuzz-nightly&per_page=100"],
            text=True, check=True, capture_output=True,
        )

    def test_render_body_selects_pinned_runner_by_package_and_target(self):
        target = "FuzzTokenInvariantTypeScriptNumericFreshParity"
        package = f"{MODULE}/roottest/parse"

        def report(package):
            return fuzz_issues.render_body({
                "package": package, "target": target, "message": "failure", "files": [],
            }, 0, "abc123", "https://example.invalid/run")

        runner = f"bash cgo_harness/docker/run_admission_fuzz.sh {target}"
        self.assertIn(f"\n{runner} seeds\n", report(package))
        self.assertIn(f"\n{runner} 30s\n", report(package))
        self.assertIn(f"go test -run='^{target}$' {MODULE}/other", report(f"{MODULE}/other"))

    def test_collision_resolves_only_under_reporting_package(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            relative_path = "testdata/fuzz/FuzzCollision/crasher"
            for package, contents in (("alpha", "alpha input"), ("beta", "beta input")):
                corpus = root / package / relative_path
                corpus.parent.mkdir(parents=True)
                corpus.write_text(contents)

            result = self.collect(root, f"{MODULE}/beta", relative_path)
            self.assertEqual(len(result["files"]), 1)
            self.assertEqual(result["files"][0]["text"], "beta input")
            result = self.collect(root, "./beta", relative_path)
            self.assertEqual(result["files"][0]["text"], "beta input")

            other = "testdata/fuzz/FuzzOther/crasher"
            (root / "beta" / other).parent.mkdir(parents=True)
            (root / "beta" / other).write_text("other target")
            self.assertEqual(self.collect(root, "./beta", other)["files"], [])

            (root / "beta" / relative_path).unlink()
            result = self.collect(root, f"{MODULE}/beta", relative_path)
            self.assertEqual(result["files"], [])

    def test_root_relative_package_and_unknown_package_resolution(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            path = "testdata/fuzz/FuzzCollision/root-crasher"
            corpus = root / path
            corpus.parent.mkdir(parents=True)
            corpus.write_text("root input")

            result = self.collect(root, MODULE, path)
            self.assertEqual(result["files"][0]["text"], "root input")
            result = self.collect(root, "./", path)
            self.assertEqual(result["files"][0]["text"], "root input")
            result = self.collect(root, "unknown.example/beta", path)
            self.assertEqual(result["files"], [])

    def sync(self, green, *args):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            results = root / "results"
            results.mkdir()
            (results / "result.json").write_text(json.dumps({
                "package": f"{MODULE}/beta", "target": "FuzzCollision", "outcome": "pass",
            }))
            issues = root / "issues.json"
            target = f"{MODULE}/beta#FuzzCollision"
            issues.write_text(json.dumps([{
                "number": 7,
                "title": f"fuzz-nightly: {target}",
                "body": f"<!-- fuzz-nightly target={target} green={green} -->",
            }]))
            return subprocess.run(
                [sys.executable, str(SCRIPT), "sync", "--results", str(results), "--dry-run",
                 "--issues-json", str(issues), *args],
                cwd=root, text=True, capture_output=True,
            )

    def run_sync(self, outcome, body, discovered=None, close_after=3):
        target = f"{MODULE}/beta#FuzzCollision"
        issue = {"number": 7, "title": f"fuzz-nightly: {target}", "body": body}

        result = {
            "package": f"{MODULE}/beta", "target": "FuzzCollision", "outcome": outcome,
            "message": "failure", "files": [],
        }
        args = SimpleNamespace(
            repo="owner/repo", dry_run=False, issues_json=None, results="results",
            discovered_json=json.dumps(discovered) if discovered is not None else "",
            run_url="https://example.invalid/run", close_after=close_after, sha="abc123",
        )
        with patch.object(fuzz_issues, "Gh") as gh, contextlib.redirect_stdout(io.StringIO()):
            gh.return_value.open_issues.return_value = [issue]
            with patch.object(fuzz_issues, "load_results", return_value=[result]):
                self.assertEqual(fuzz_issues.cmd_sync(args), 0)
        return [(call.args, call.kwargs.get("stdin")) for call in gh.return_value.run.call_args_list]

    def test_passing_night_updates_generated_green_line_and_preserves_body(self):
        target = f"{MODULE}/beta#FuzzCollision"
        body = (
            f"{fuzz_issues.marker(target, 0)}\n"
            "- Green nights since last failure: 0\n\n"
            "Custom body text.\n\nReproduce (copy the input)\n\nInput:\n\ncrasher:\n"
            "```\n- Green nights since last failure: 0\n```\n"
        )
        calls = self.run_sync("pass", body, close_after=1)
        edit = next(stdin for args, stdin in calls if args[:2] == ("issue", "edit"))
        self.assertIn(fuzz_issues.marker(target, 1), edit)
        self.assertIn("- Green nights since last failure: 1", edit)
        self.assertIn("Custom body text.", edit)
        self.assertIn("```\n- Green nights since last failure: 0\n```", edit)
        self.assertEqual(edit.count("- Green nights since last failure:"), 2)
        without_counter = body.replace("- Green nights since last failure: 0\n", "", 1)
        expected = without_counter.replace("green=0", "green=1", 1)
        self.assertEqual(fuzz_issues.update_green_body(without_counter, target, 1), expected)

    def test_repeated_failure_after_two_greens_resets_streak(self):
        target = f"{MODULE}/beta#FuzzCollision"
        body = f"{fuzz_issues.marker(target, 2)}\n- Green nights since last failure: 2\n"
        calls = self.run_sync("fail", body)
        edit = next(stdin for args, stdin in calls if args[:2] == ("issue", "edit"))
        self.assertIn(fuzz_issues.marker(target, 0), edit)
        self.assertIn("- Green nights since last failure: 0", edit)
        self.assertTrue(any("Green streak reset to 0" in (stdin or "") for _, stdin in calls))

    def test_error_outcome_does_not_change_issue(self):
        target = f"{MODULE}/beta#FuzzCollision"
        calls = self.run_sync("error", f"{fuzz_issues.marker(target, 2)}\n")
        self.assertEqual(calls, [])

    def test_discovered_json_closes_removed_target(self):
        target = f"{MODULE}/beta#FuzzCollision"
        calls = self.run_sync("error", f"{fuzz_issues.marker(target, 0)}\n", discovered=[
            {"package": f"{MODULE}/other", "target": "FuzzOther"},
        ])
        self.assertTrue(any(args[:2] == ("issue", "close") for args, _ in calls))

    def test_close_after_must_be_positive_before_dry_run_operations(self):
        for threshold in ("0", "-1"):
            with self.subTest(threshold=threshold):
                completed = self.sync(0, "--close-after", threshold)
                self.assertEqual(completed.returncode, 2)
                self.assertIn("must be a positive integer", completed.stderr)
                self.assertNotIn("DRY gh", completed.stdout)

    def test_dry_run_keeps_default_close_streak_at_three(self):
        for green in range(3):
            with self.subTest(green=green):
                completed = self.sync(green)
                self.assertEqual(completed.returncode, 0, completed.stderr)
                self.assertIn(f"green {green + 1}/3", completed.stdout)
                self.assertEqual("DRY gh issue close" in completed.stdout, green == 2)
                self.assertIn("DRY gh issue edit", completed.stdout)


if __name__ == "__main__":
    unittest.main()
