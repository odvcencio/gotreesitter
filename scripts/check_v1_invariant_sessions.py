#!/usr/bin/env python3
"""Join the public and pinned-C oracle receipts of a v1 edit-session run.

Usage: check_v1_invariant_sessions.py <evidence-directory> [--public-only]

The evidence directory is the one scripts/run_v1_invariant_sessions.sh
fills: languages.txt, status.tsv, one invariant-0-<language>.log per
language, source-before.json, root.test and counters.json. The oracle
stage adds oracle-status.tsv and one oracle-<language>.log per language.

For every expected language there must be exactly one successful public
receipt. When the shipped certificate enables ErrReuse for the language
there must also be exactly one successful oracle receipt, matching the
public receipt's language, source digest and edit-session digest, with
both pinned-C comparisons completed for every applicable error step.
--public-only skips the oracle half (the session script's own stage,
before the oracle stage has run); the workflow job then requires this
joined validation before it can succeed.

Validation failures are collected as problems, never raised as assertions.
The summary is always written to summary.json in the evidence directory.
"""

import hashlib
import json
from pathlib import Path
import re
import sys

PUBLIC_TEST = "TestV1InvariantGateR4EditSession"
ORACLE_TEST = "TestV1InvariantD8Oracle"
SESSION_STEPS = 72
HEX64 = re.compile(r"^[0-9a-f]{64}$")


def _receipts(text, route):
    """All key=value receipt dictionaries with the given route value."""
    out = []
    for line in text.splitlines():
        fields = {}
        for token in line.split():
            if "=" in token:
                key, value = token.split("=", 1)
                fields[key] = value
        if fields.get("route") == route and "language" in fields:
            out.append(fields)
    return out


def _step_set(raw):
    if raw in (None, "", "-"):
        return set()
    return {int(part) for part in raw.split(",") if part}


def _int_field(receipt, name, problems, who):
    raw = receipt.get(name)
    try:
        return int(raw)
    except (TypeError, ValueError):
        problems.append(f"{who}: receipt field {name}={raw!r} is not an integer")
        return -1


def _check_test_log(text, test_name, code, who, problems):
    if code != 0:
        problems.append(f"{who}: process exit code {code}, want 0")
    if not re.search(r"^PASS$", text, re.M):
        problems.append(f"{who}: log has no PASS line")
    if f"--- PASS: {test_name}" not in text:
        problems.append(f"{who}: log has no --- PASS line for {test_name}")
    if "--- FAIL:" in text:
        problems.append(f"{who}: log contains a FAIL line")
    if "--- SKIP:" in text:
        problems.append(f"{who}: log contains a SKIP line")


def _check_common(receipt, language, who, problems):
    if receipt.get("language") != language:
        problems.append(f"{who}: receipt language={receipt.get('language')!r}, want {language!r}")
    for name in ("source_sha256", "session_sha256"):
        if not HEX64.match(receipt.get(name) or ""):
            problems.append(f"{who}: receipt {name}={receipt.get(name)!r} is not a SHA-256 digest")
    if receipt.get("err_reuse_cert") not in ("true", "false"):
        problems.append(f"{who}: receipt err_reuse_cert must be true or false, "
                        f"have {receipt.get('err_reuse_cert')!r}")
    for name, want in (("session_steps", SESSION_STEPS), ("completed_steps", SESSION_STEPS)):
        if _int_field(receipt, name, problems, who) != want:
            problems.append(f"{who}: receipt {name} must be {want}")
    _int_field(receipt, "sample_bytes", problems, who)
    if not receipt.get("fixture"):
        problems.append(f"{who}: receipt has no fixture")
    go_steps = _step_set(receipt.get("go_error_steps"))
    if _int_field(receipt, "go_error_step_count", problems, who) != len(go_steps):
        problems.append(f"{who}: go_error_step_count does not match go_error_steps")
    return go_steps


def _read_status(path, problems, who):
    rows = []
    if not path.exists():
        problems.append(f"{who}: {path.name} is missing")
        return rows
    for line in path.read_text().splitlines():
        if line:
            rows.append(line.split("\t"))
    return rows


def validate_evidence(out, require_oracle=True, current_go_files=None):
    """Validate an evidence directory; return (summary, problems)."""
    out = Path(out)
    problems = []

    languages = []
    lang_path = out / "languages.txt"
    if lang_path.exists():
        languages = [ln for ln in lang_path.read_text().splitlines() if ln]
    else:
        problems.append("languages.txt is missing")
    expected = {("0", lang) for lang in languages}

    before = {}
    before_path = out / "source-before.json"
    if before_path.exists():
        before = json.loads(before_path.read_text())
    else:
        problems.append("source-before.json is missing")
    if current_go_files is None:
        current_go_files = {
            str(p): hashlib.sha256(p.read_bytes()).hexdigest()
            for p in sorted(Path(".").rglob("*.go")) if p.is_file()
        }
    source_unchanged = before.get("go_files") == current_go_files
    if not source_unchanged:
        problems.append("Go source files changed during the run")

    # Public receipts.
    codes = {}
    seen = set()
    for row in _read_status(out / "status.tsv", problems, "public sessions"):
        if len(row) != 3:
            problems.append(f"public sessions: malformed status row {row!r}")
            continue
        route, language, code = row
        key = (route, language)
        if key not in expected:
            problems.append(f"public sessions: unexpected status row {row!r}")
            continue
        if key in seen:
            problems.append(f"public sessions: duplicate status row for {language}")
            continue
        seen.add(key)
        try:
            codes[key] = int(code)
        except ValueError:
            problems.append(f"public sessions: status row {row!r} has a non-integer exit code")
    for key in sorted(expected - seen):
        problems.append(f"public sessions: missing status row for {key[1]}")

    public = {}
    rejected = []
    for language in languages:
        who = f"public session {language}"
        text = ""
        log_path = out / f"invariant-0-{language}.log"
        if log_path.exists():
            text = log_path.read_text()
        else:
            problems.append(f"{who}: log is missing")
        if ("0", language) in codes:
            _check_test_log(text, PUBLIC_TEST, codes[("0", language)], who, problems)
        receipts = _receipts(text, "public")
        if len(receipts) != 1:
            problems.append(f"{who}: want exactly one public receipt, have {len(receipts)}")
            rejected.append(language)
            continue
        receipt = receipts[0]
        n_go = len(problems)
        go_steps = _check_common(receipt, language, who, problems)
        try:
            allocs = float(receipt.get("no_edit_allocs"))
        except (TypeError, ValueError):
            allocs = -1
        if allocs != 0:
            problems.append(f"{who}: no_edit_allocs={receipt.get('no_edit_allocs')!r}, want 0")
        splits = _int_field(receipt, "d8_error_splits", problems, who)
        if receipt.get("err_reuse_cert") == "false" and splits != 0:
            problems.append(f"{who}: a non-ErrReuse language has {splits} D8 error splits")
        public[language] = (receipt, go_steps)
        if len(problems) > n_go:
            rejected.append(language)

    # Oracle receipts (joined mode only).
    oracle_codes = {}
    oracle_seen = set()
    if require_oracle:
        for row in _read_status(out / "oracle-status.tsv", problems, "oracle sessions"):
            if len(row) != 2:
                problems.append(f"oracle sessions: malformed status row {row!r}")
                continue
            language, code = row
            if language not in languages:
                problems.append(f"oracle sessions: unexpected status row {row!r}")
                continue
            if language in oracle_seen:
                problems.append(f"oracle sessions: duplicate status row for {language}")
                continue
            oracle_seen.add(language)
            try:
                oracle_codes[language] = int(code)
            except ValueError:
                problems.append(f"oracle sessions: status row {row!r} has a non-integer exit code")

    oracle_passed = 0
    for language in languages:
        if language not in public:
            continue
        receipt, go_steps = public[language]
        err_reuse = receipt.get("err_reuse_cert") == "true"
        if not require_oracle or not err_reuse:
            # A non-ErrReuse language needs no oracle receipt. If one is
            # present its required set must still be the explicit zero set.
            if require_oracle and language in oracle_seen:
                _validate_oracle(out, language, receipt, go_steps, oracle_codes,
                                 problems, expect_comparisons=False)
            continue
        if language not in oracle_seen:
            problems.append(f"oracle session {language}: receipt is missing for an ErrReuse language")
            continue
        before_count = len(problems)
        _validate_oracle(out, language, receipt, go_steps, oracle_codes,
                         problems, expect_comparisons=True)
        if len(problems) == before_count:
            oracle_passed += 1
    # Recompute the comparison total from validated oracle receipts.
    if require_oracle:
        oracle_comparisons = 0
        for language, (receipt, _go) in public.items():
            if receipt.get("err_reuse_cert") != "true" or language not in oracle_seen:
                continue
            text = (out / f"oracle-{language}.log").read_text() \
                if (out / f"oracle-{language}.log").exists() else ""
            receipts = _receipts(text, "oracle")
            if len(receipts) == 1:
                try:
                    oracle_comparisons += int(receipts[0].get("incr_comparisons", 0))
                    oracle_comparisons += int(receipts[0].get("fresh_comparisons", 0))
                except ValueError:
                    pass

    required_oracle = sum(
        1 for receipt, _ in public.values()
        if receipt.get("err_reuse_cert") == "true") if require_oracle else 0
    passed_sessions = len(public) - len(rejected)
    complete = not problems and seen == expected and (
        not require_oracle or oracle_passed == required_oracle)
    summary = {
        "passed": complete,
        "source_sha": before.get("source_sha"),
        "languages": len(languages),
        "required_sessions": len(expected),
        "passed_sessions": passed_sessions,
        "completed_edit_steps": SESSION_STEPS * passed_sessions,
        "no_edit_allocations_in_passed_sessions": 0,
        "source_unchanged": source_unchanged,
        "required_oracle_sessions": required_oracle,
        "passed_oracle_sessions": oracle_passed,
        "oracle_comparisons": oracle_comparisons,
        "rejected": [{"route": 0, "language": lang, "exit_code": codes.get(("0", lang), -1)}
                     for lang in rejected],
        "missing": [list(x) for x in sorted(expected - seen)],
        "binary_sha256": hashlib.sha256((out / "root.test").read_bytes()).hexdigest()
        if (out / "root.test").exists() else None,
        "counter_sha256": hashlib.sha256((out / "counters.json").read_bytes()).hexdigest()
        if (out / "counters.json").exists() else None,
        "timing_claim": False,
    }
    if summary["binary_sha256"] is None:
        problems.append("root.test is missing from the evidence directory")
        summary["passed"] = False
    if summary["counter_sha256"] is None:
        problems.append("counters.json is missing from the evidence directory")
        summary["passed"] = False
    return summary, problems


def _validate_oracle(out, language, public_receipt, public_go_steps, oracle_codes,
                     problems, expect_comparisons):
    who = f"oracle session {language}"
    text = ""
    log_path = out / f"oracle-{language}.log"
    if log_path.exists():
        text = log_path.read_text()
    else:
        problems.append(f"{who}: log is missing")
        return
    if language in oracle_codes:
        _check_test_log(text, ORACLE_TEST, oracle_codes[language], who, problems)
    receipts = _receipts(text, "oracle")
    if len(receipts) != 1:
        problems.append(f"{who}: want exactly one oracle receipt, have {len(receipts)}")
        return
    receipt = receipts[0]
    go_steps = _check_common(receipt, language, who, problems)
    for name in ("source_sha256", "session_sha256"):
        if receipt.get(name) != public_receipt.get(name):
            problems.append(f"{who}: {name} does not match the public receipt")
    if receipt.get("fixture") != public_receipt.get("fixture"):
        problems.append(f"{who}: fixture does not match the public receipt")
    if receipt.get("sample_bytes") != public_receipt.get("sample_bytes"):
        problems.append(f"{who}: sample_bytes does not match the public receipt")
    if receipt.get("err_reuse_cert") != public_receipt.get("err_reuse_cert"):
        problems.append(f"{who}: err_reuse_cert does not match the public receipt")
    if not public_go_steps <= go_steps:
        problems.append(f"{who}: oracle receipt misses Go-reported error steps "
                        f"{sorted(public_go_steps - go_steps)}")
    if _int_field(receipt, "mismatches", problems, who) != 0:
        problems.append(f"{who}: oracle mismatches must be 0")
    if _int_field(receipt, "unexpected_fresh_fallbacks", problems, who) != 0:
        problems.append(f"{who}: oracle fresh fallbacks must be 0")
    required = _step_set(receipt.get("required_steps"))
    if _int_field(receipt, "required_step_count", problems, who) != len(required):
        problems.append(f"{who}: required_step_count does not match required_steps")
    incr = _step_set(receipt.get("incr_compared_steps"))
    fresh = _step_set(receipt.get("fresh_compared_steps"))
    if _int_field(receipt, "incr_comparisons", problems, who) != len(incr):
        problems.append(f"{who}: incr_comparisons does not match incr_compared_steps")
    if _int_field(receipt, "fresh_comparisons", problems, who) != len(fresh):
        problems.append(f"{who}: fresh_comparisons does not match fresh_compared_steps")
    if expect_comparisons:
        if not public_go_steps <= required:
            problems.append(f"{who}: required steps miss Go-reported error steps "
                            f"{sorted(public_go_steps - required)}")
        if incr != required:
            problems.append(f"{who}: incremental comparisons {sorted(incr)} do not cover "
                            f"the required steps {sorted(required)}")
        if fresh != required:
            problems.append(f"{who}: fresh comparisons {sorted(fresh)} do not cover "
                            f"the required steps {sorted(required)}")
    elif required or incr or fresh:
        problems.append(f"{who}: a non-ErrReuse oracle receipt must record zero required comparisons")


def main(argv):
    require_oracle = True
    args = []
    for arg in argv:
        if arg == "--public-only":
            require_oracle = False
        elif arg.startswith("--"):
            print(f"unknown option {arg}", file=sys.stderr)
            return 2
        else:
            args.append(arg)
    if len(args) != 1:
        print("usage: check_v1_invariant_sessions.py <evidence-directory> [--public-only]",
              file=sys.stderr)
        return 2
    out = Path(args[0])
    summary, problems = validate_evidence(out, require_oracle=require_oracle)
    (out / "summary.json").write_text(json.dumps(summary, indent=2) + "\n")
    print(json.dumps({k: v for k, v in summary.items()
                      if k not in ("rejected", "missing")}, sort_keys=True))
    if problems:
        for problem in problems:
            print(f"check_v1_invariant_sessions: {problem}", file=sys.stderr)
    if not summary["passed"]:
        print("v1 edit-session gate incomplete or failed; inspect summary.json "
              "and per-language logs", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
