#!/usr/bin/env python3
"""Tests for check_v1_invariant_sessions.py receipt validation."""

import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location(
    "check_v1_invariant_sessions", HERE / "check_v1_invariant_sessions.py")
checker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(checker)

SRC_SHA = "a" * 64
SESSION_SHA = "b" * 64


def public_receipt(language="bicep", **over):
    fields = {
        "language": language,
        "route": "public",
        "fixture": "r4",
        "sample_bytes": "100",
        "source_sha256": SRC_SHA,
        "session_sha256": SESSION_SHA,
        "session_steps": "72",
        "completed_steps": "72",
        "no_edit_allocs": "0",
        "err_reuse_cert": "true",
        "go_error_step_count": "1",
        "go_error_steps": "23",
        "d8_error_splits": "1",
    }
    fields.update(over)
    return " ".join(f"{k}={v}" for k, v in fields.items())


def oracle_receipt(language="bicep", **over):
    fields = {
        "language": language,
        "route": "oracle",
        "fixture": "r4",
        "sample_bytes": "100",
        "source_sha256": SRC_SHA,
        "session_sha256": SESSION_SHA,
        "session_steps": "72",
        "completed_steps": "72",
        "err_reuse_cert": "true",
        "go_error_step_count": "1",
        "go_error_steps": "23",
        "required_step_count": "1",
        "required_steps": "23",
        "incr_compared_steps": "23",
        "fresh_compared_steps": "23",
        "incr_comparisons": "1",
        "fresh_comparisons": "1",
        "mismatches": "0",
        "unexpected_fresh_fallbacks": "0",
    }
    fields.update(over)
    return " ".join(f"{k}={v}" for k, v in fields.items())


def public_log(receipt, extra=""):
    return (f"=== RUN TestV1InvariantGateR4EditSession\n"
            f"    gate_test.go:1: {receipt}\n{extra}"
            f"--- PASS: TestV1InvariantGateR4EditSession (1.00s)\nPASS\n")


def oracle_log(receipt, extra=""):
    return (f"=== RUN TestV1InvariantD8Oracle\n"
            f"    oracle_test.go:1: {receipt}\n{extra}"
            f"--- PASS: TestV1InvariantD8Oracle (1.00s)\nPASS\n")


class TestV1InvariantReceipts(unittest.TestCase):
    def build(self, root, languages, public_logs, public_codes=None,
              oracle_logs=None, oracle_codes=None, extra_status_rows=(),
              dup_status=False):
        root = Path(root)
        (root / "languages.txt").write_text("\n".join(languages) + "\n")
        (root / "source-before.json").write_text(
            json.dumps({"source_sha": "test-sha", "go_files": {}}) + "\n")
        (root / "root.test").write_bytes(b"fake-root-binary")
        (root / "counters.json").write_text("{}\n")
        public_codes = public_codes or {}
        rows = []
        for lang in languages:
            (root / f"invariant-0-{lang}.log").write_text(public_logs[lang])
            rows.append(("0", lang, str(public_codes.get(lang, 0))))
        if dup_status:
            rows.append(rows[0])
        for row in extra_status_rows:
            rows.append(row)
        (root / "status.tsv").write_text(
            "".join("\t".join(r) + "\n" for r in rows))
        if oracle_logs is not None:
            oracle_codes = oracle_codes or {}
            orows = []
            for lang in languages:
                if lang in oracle_logs:
                    (root / f"oracle-{lang}.log").write_text(oracle_logs[lang])
                    orows.append((lang, str(oracle_codes.get(lang, 0))))
            (root / "oracle-status.tsv").write_text(
                "".join("\t".join(r) + "\n" for r in orows))
        return root

    def validate(self, root, require_oracle=True):
        summary, problems = checker.validate_evidence(
            Path(root), require_oracle=require_oracle, current_go_files={})
        return summary, problems

    def check(self, build_kw, want_pass, needle=""):
        with tempfile.TemporaryDirectory() as td:
            root = self.build(td, **build_kw)
            summary, problems = self.validate(root)
            if want_pass:
                self.assertTrue(summary["passed"], problems)
                self.assertEqual(problems, [])
            else:
                self.assertFalse(summary["passed"], summary)
                self.assertTrue(problems)
                self.assertTrue(any(needle in p for p in problems),
                                f"{needle!r} not in {problems}")

    def test_matched_receipts_pass(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt())},
            oracle_logs={"bicep": oracle_log(oracle_receipt())},
        ), True)

    def test_old_format_receipt_without_oracle_rejected(self):
        # The base acceptance expression accepted this receipt with no
        # pinned-C comparison at all; the joined validator must reject it.
        old_receipt = ("language=bicep fixture=r4 sample_bytes=100 "
                       "session_steps=72 no_edit_allocs=0 d8_error_splits=1")
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(old_receipt)},
            oracle_logs={},
        ), False, "bicep")

    def test_missing_oracle_rejected(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt())},
            oracle_logs={},
        ), False, "oracle")

    def test_missing_comparison_rejected(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt())},
            oracle_logs={"bicep": oracle_log(oracle_receipt(
                fresh_compared_steps="-", fresh_comparisons="0"))},
        ), False, "bicep")

    def test_mismatched_session_identity_rejected(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt())},
            oracle_logs={"bicep": oracle_log(oracle_receipt(
                session_sha256="c" * 64))},
        ), False, "session")

    def test_duplicate_status_row_rejected(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt())},
            oracle_logs={"bicep": oracle_log(oracle_receipt())},
            dup_status=True,
        ), False, "bicep")

    def test_duplicate_receipt_rejected(self):
        log = public_log(public_receipt() + "\n    gate_test.go:2: " + public_receipt())
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": log},
            oracle_logs={"bicep": oracle_log(oracle_receipt())},
        ), False, "bicep")

    def test_skipped_test_rejected(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(
                public_receipt(), extra="--- SKIP: TestV1InvariantGateR4EditSession (0.00s)\n")},
            oracle_logs={"bicep": oracle_log(oracle_receipt())},
        ), False, "bicep")

    def test_incorrect_counts_rejected(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt(session_steps="71"))},
            oracle_logs={"bicep": oracle_log(oracle_receipt())},
        ), False, "bicep")

    def test_nonzero_status_rejected(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt())},
            public_codes={"bicep": 1},
            oracle_logs={"bicep": oracle_log(oracle_receipt())},
        ), False, "bicep")

    def test_oracle_missing_go_error_step_rejected(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt(
                go_error_steps="23,24", go_error_step_count="2"))},
            oracle_logs={"bicep": oracle_log(oracle_receipt())},
        ), False, "bicep")

    def test_oracle_extra_c_error_steps_pass(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt())},
            oracle_logs={"bicep": oracle_log(oracle_receipt(
                required_steps="23,24", required_step_count="2",
                incr_compared_steps="23,24", fresh_compared_steps="23,24",
                incr_comparisons="2", fresh_comparisons="2"))},
        ), True)

    def test_zero_applicable_steps_pass(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt(
                go_error_steps="-", go_error_step_count="0",
                d8_error_splits="0"))},
            oracle_logs={"bicep": oracle_log(oracle_receipt(
                go_error_steps="-", go_error_step_count="0",
                required_steps="-", required_step_count="0",
                incr_compared_steps="-", fresh_compared_steps="-",
                incr_comparisons="0", fresh_comparisons="0"))},
        ), True)

    def test_non_errreuse_without_oracle_passes(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt(
                err_reuse_cert="false", d8_error_splits="0"))},
            oracle_logs={},
        ), True)

    def test_non_errreuse_split_rejected(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt(
                err_reuse_cert="false", d8_error_splits="1"))},
            oracle_logs={},
        ), False, "bicep")

    def test_unexpected_status_row_rejected(self):
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(public_receipt())},
            oracle_logs={"bicep": oracle_log(oracle_receipt())},
            extra_status_rows=[("0", "zzz", "0")],
        ), False, "zzz")

    def test_malformed_receipt_rejected(self):
        fields = public_receipt().split()
        fields = [f for f in fields if not f.startswith("session_sha256=")]
        self.check(dict(
            languages=["bicep"],
            public_logs={"bicep": public_log(" ".join(fields))},
            oracle_logs={"bicep": oracle_log(oracle_receipt())},
        ), False, "bicep")


if __name__ == "__main__":
    unittest.main(verbosity=2)
