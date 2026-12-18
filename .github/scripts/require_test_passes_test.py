#!/usr/bin/env python3
"""Contract tests for require_test_passes.py.

Run with: python3 .github/scripts/require_test_passes_test.py
"""

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().with_name("require_test_passes.py")
PKG = "example.com/pkg"


def json_event(action, test, package=PKG):
    return json.dumps(
        {"Action": action, "Package": package, "Test": test, "Elapsed": 0.01}
    )


def json_passes(*names, package=PKG):
    return "\n".join(json_event("pass", name, package) for name in names) + "\n"


def text_passes(*names):
    lines = []
    for name in names:
        lines.append(f"=== RUN   {name}")
        lines.append(f"--- PASS: {name} (0.01s)")
    return "\n".join(lines) + "\n"


class RequireTestPassesTest(unittest.TestCase):
    def run_script(self, mode, content, args):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "input.txt"
            if content is not None:
                path.write_text(content, encoding="utf-8")
            return subprocess.run(
                [sys.executable, str(SCRIPT), mode, str(path), *args],
                capture_output=True,
                text=True,
                check=False,
            )

    def assert_passes(self, mode, content, args):
        result = self.run_script(mode, content, args)
        self.assertEqual(
            result.returncode, 0, result.stdout + result.stderr
        )

    def assert_missing(self, mode, content, args, *names):
        result = self.run_script(mode, content, args)
        self.assertNotEqual(
            result.returncode, 0, result.stdout + result.stderr
        )
        output = result.stdout + result.stderr
        for name in names:
            self.assertIn(name, output)
            self.assertIn("::error::", output)

    # JSON mode.

    def test_json_all_pass(self):
        content = json_passes("TestFoo", "TestBar")
        self.assert_passes(
            "--json", content, [f"{PKG}:TestFoo", f"{PKG}:TestBar"]
        )

    def test_json_one_missing(self):
        content = json_passes("TestFoo")
        self.assert_missing(
            "--json", content, [f"{PKG}:TestFoo", f"{PKG}:TestBar"], "TestBar"
        )

    def test_json_skipped_is_not_a_pass(self):
        content = json_passes("TestFoo") + json_event("skip", "TestBar") + "\n"
        self.assert_missing(
            "--json", content, [f"{PKG}:TestFoo", f"{PKG}:TestBar"], "TestBar"
        )

    def test_json_failed_is_not_a_pass(self):
        content = json_passes("TestFoo") + json_event("fail", "TestBar") + "\n"
        self.assert_missing(
            "--json", content, [f"{PKG}:TestFoo", f"{PKG}:TestBar"], "TestBar"
        )

    def test_json_pass_in_another_package_does_not_count(self):
        content = json_passes("TestFoo", "TestBar", package="example.com/other")
        self.assert_missing(
            "--json", content, [f"{PKG}:TestFoo", f"{PKG}:TestBar"], "TestBar"
        )

    def test_json_only_subtest_passed(self):
        content = (
            json_passes("TestFoo")
            + json_event("pass", "TestBar/sub")
            + "\n"
        )
        self.assert_missing(
            "--json", content, [f"{PKG}:TestFoo", f"{PKG}:TestBar"], "TestBar"
        )

    def test_json_explicit_subtest_name_is_not_top_level(self):
        content = json_passes("Parent", "Parent/sub")
        self.assert_passes("--json", content, [f"{PKG}:Parent"])
        self.assert_missing(
            "--json", content, [f"{PKG}:Parent/sub"], "Parent/sub"
        )

    def test_json_unreadable_file(self):
        self.assert_missing(
            "--json", None, [f"{PKG}:TestFoo"], "TestFoo"
        )

    def test_json_no_names(self):
        result = self.run_script("--json", json_passes("TestFoo"), [])
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)

    # Text mode.

    def test_text_all_pass(self):
        content = text_passes("TestFoo", "TestBar")
        self.assert_passes("--text", content, ["TestFoo", "TestBar"])

    def test_text_one_missing(self):
        content = text_passes("TestFoo")
        self.assert_missing("--text", content, ["TestFoo", "TestBar"], "TestBar")

    def test_text_skipped_is_not_a_pass(self):
        content = text_passes("TestFoo") + "--- SKIP: TestBar (0.00s)\n"
        self.assert_missing("--text", content, ["TestFoo", "TestBar"], "TestBar")

    def test_text_failed_is_not_a_pass(self):
        content = text_passes("TestFoo") + "--- FAIL: TestBar (0.01s)\n"
        self.assert_missing("--text", content, ["TestFoo", "TestBar"], "TestBar")

    def test_text_only_subtest_passed(self):
        content = (
            text_passes("TestFoo")
            + "    --- PASS: TestBar/sub (0.00s)\n"
            + "    --- PASS: TestBar (0.00s)\n"
        )
        self.assert_missing("--text", content, ["TestFoo", "TestBar"], "TestBar")

    def test_text_explicit_subtest_name_is_not_top_level(self):
        content = text_passes("Parent") + "--- PASS: Parent/sub (0.00s)\n"
        self.assert_passes("--text", content, ["Parent"])
        self.assert_missing("--text", content, ["Parent/sub"], "Parent/sub")

    def test_text_unreadable_file(self):
        self.assert_missing("--text", None, ["TestFoo"], "TestFoo")

    def test_text_no_names(self):
        result = self.run_script("--text", text_passes("TestFoo"), [])
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)

    # --min-passes, JSON mode.

    def test_json_min_passes_met_without_names(self):
        content = json_passes("TestFoo", "ExampleBar")
        self.assert_passes("--json", content, ["--min-passes", "2"])

    def test_json_min_passes_not_met(self):
        content = json_passes("TestFoo")
        result = self.run_script("--json", content, ["--min-passes", "2"])
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("::error::1 top-level passes", result.stdout)

    def test_json_min_passes_empty_run(self):
        result = self.run_script("--json", "", ["--min-passes", "1"])
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("::error::0 top-level passes", result.stdout)

    def test_json_min_passes_skips_and_failures_do_not_count(self):
        content = (
            json_event("skip", "TestFoo")
            + "\n"
            + json_event("fail", "TestBar")
            + "\n"
        )
        result = self.run_script("--json", content, ["--min-passes", "1"])
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)

    def test_json_min_passes_subtests_do_not_count(self):
        content = (
            json_event("pass", "TestFoo/a")
            + "\n"
            + json_event("pass", "TestFoo/b")
            + "\n"
        )
        result = self.run_script("--json", content, ["--min-passes", "1"])
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)

    def test_json_min_passes_counts_a_test_once(self):
        content = json_passes("TestFoo") + json_passes("TestFoo")
        result = self.run_script("--json", content, ["--min-passes", "2"])
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)

    def test_json_min_passes_counts_packages_separately(self):
        content = json_passes("TestFoo") + json_passes(
            "TestFoo", package="example.com/other"
        )
        self.assert_passes("--json", content, ["--min-passes", "2"])

    def test_json_min_passes_with_names_checks_both(self):
        content = json_passes("TestFoo", "TestBar")
        self.assert_passes(
            "--json", content, ["--min-passes", "2", f"{PKG}:TestFoo"]
        )
        self.assert_missing(
            "--json", content, ["--min-passes", "2", f"{PKG}:TestBaz"], "TestBaz"
        )
        result = self.run_script(
            "--json", content, ["--min-passes", "3", f"{PKG}:TestFoo"]
        )
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)

    def test_json_min_passes_unreadable_file(self):
        result = self.run_script("--json", None, ["--min-passes", "1"])
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("::error::", result.stdout)

    def test_min_passes_rejects_zero(self):
        result = self.run_script(
            "--json", json_passes("TestFoo"), ["--min-passes", "0"]
        )
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)

    # --min-passes, text mode.

    def test_text_min_passes_met_without_names(self):
        content = text_passes("TestFoo", "TestBar")
        self.assert_passes("--text", content, ["--min-passes", "2"])

    def test_text_min_passes_not_met(self):
        content = text_passes("TestFoo")
        result = self.run_script("--text", content, ["--min-passes", "2"])
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("::error::1 top-level passes", result.stdout)

    def test_text_min_passes_skips_failures_and_subtests_do_not_count(self):
        content = (
            "=== RUN   TestFoo\n"
            "--- SKIP: TestFoo (0.00s)\n"
            "=== RUN   TestBar\n"
            "    --- PASS: TestBar/sub (0.00s)\n"
            "--- FAIL: TestBar (0.01s)\n"
            "ok  \texample.com/pkg\t0.01s\n"
        )
        result = self.run_script("--text", content, ["--min-passes", "1"])
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("::error::0 top-level passes", result.stdout)

    def test_text_min_passes_with_names_checks_both(self):
        content = text_passes("TestFoo", "TestBar")
        self.assert_passes("--text", content, ["--min-passes", "2", "TestFoo"])
        self.assert_missing(
            "--text", content, ["--min-passes", "2", "TestBaz"], "TestBaz"
        )

    def test_json_min_passes_package_pass_without_test_does_not_count(self):
        # go test -json for a pattern that selects nothing: only
        # package-level events, which have no Test field.
        content = (
            json.dumps({"Action": "start", "Package": PKG})
            + "\n"
            + json.dumps(
                {
                    "Action": "output",
                    "Package": PKG,
                    "Output": "testing: warning: no tests to run\n",
                }
            )
            + "\n"
            + json.dumps({"Action": "pass", "Package": PKG, "Elapsed": 0.01})
            + "\n"
        )
        result = self.run_script("--json", content, ["--min-passes", "1"])
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("::error::0 top-level passes", result.stdout)

    def test_text_min_passes_no_tests_to_run(self):
        content = (
            "testing: warning: no tests to run\n"
            "PASS\n"
            "ok  \texample.com/pkg\t0.01s [no tests to run]\n"
        )
        result = self.run_script("--text", content, ["--min-passes", "1"])
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("::error::0 top-level passes", result.stdout)

    def test_min_passes_flag_cannot_be_abbreviated(self):
        result = self.run_script("--json", json_passes("TestFoo"), ["--min", "1"])
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)


if __name__ == "__main__":
    unittest.main()
