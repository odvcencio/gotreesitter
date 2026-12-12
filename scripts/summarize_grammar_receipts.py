#!/usr/bin/env python3
"""Write the O4 one-table summary and aggregate local Docker CPU metrics."""

import argparse
import json
from collections import Counter
from pathlib import Path


def load_receipts(report_dir: Path):
    receipts = []
    for path in sorted(report_dir.glob("*.json")):
        try:
            receipt = json.loads(path.read_text())
        except (OSError, json.JSONDecodeError):
            continue
        if receipt.get("schema") == "gts-grammar-receipt/v1":
            receipts.append(receipt)
    return receipts


def receipt_coverage(receipts, expected_matrix):
    expected = [entry["grammar"] for entry in json.loads(expected_matrix)["include"]]
    if not expected or len(expected) != len(set(expected)):
        raise ValueError("expected matrix must contain unique grammar names and must not be empty")
    actual = Counter(receipt["grammar"]["name"] for receipt in receipts)
    return {
        "expected_count": len(expected),
        "missing": sorted(set(expected) - actual.keys()),
        "unexpected": sorted(actual.keys() - set(expected)),
        "duplicates": sorted(name for name, count in actual.items() if count != 1),
    }


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--report-dir", required=True, type=Path)
    parser.add_argument("--expected-matrix", help="planner matrix JSON; require exactly one receipt per selected grammar")
    args = parser.parse_args()
    report_dir = args.report_dir
    receipts = load_receipts(report_dir)
    coverage = receipt_coverage(receipts, args.expected_matrix) if args.expected_matrix else None
    route_counts = Counter(receipt["compact_route"]["status"] for receipt in receipts)
    cohort_counts = Counter(receipt["cohort"] for receipt in receipts)
    fresh_pass = sum(receipt["fresh_parity"]["status"] == "pass" for receipt in receipts)
    incremental_pass = sum(receipt["incremental_parity"]["status"] == "pass" for receipt in receipts)
    both_parity_pass = sum(
        receipt["fresh_parity"]["status"] == "pass" and receipt["incremental_parity"]["status"] == "pass"
        for receipt in receipts
    )
    invariant_pass = sum(receipt["invariant_gate"]["status"] == "pass" for receipt in receipts)
    timeout_count = sum(receipt.get("execution", {}).get("status") == "timeout" for receipt in receipts)
    c_incremental_diagnostics = [
        (receipt["grammar"]["name"], step["site"], step["c_incremental_failure"])
        for receipt in receipts
        for step in receipt["incremental_parity"].get("steps", [])
        if step.get("c_incremental_failure")
    ]
    d8_clean_steps = 0
    d8_err_reuse_steps = 0
    d8_unlabeled_steps = 0
    d8_permissible_c_splits = 0
    d8_required_failures = 0
    for receipt in receipts:
        for step in receipt["incremental_parity"].get("steps", []) or []:
            comparison = step.get("d8_comparison", "")
            if comparison == "clean":
                d8_clean_steps += 1
            elif comparison == "err_reuse":
                d8_err_reuse_steps += 1
                if step.get("pass") and step.get("c_incremental_failure"):
                    d8_permissible_c_splits += 1
                if not step.get("d8_pass", True):
                    d8_required_failures += 1
            else:
                d8_unlabeled_steps += 1
    error_lines = (report_dir / "generator-errors.txt").read_text(errors="replace").splitlines() if (report_dir / "generator-errors.txt").exists() else []
    receipt_names = {receipt.get("grammar", {}).get("name") for receipt in receipts}
    error_count = len({
        line.split("\t", 1)[0].split(":", 1)[0]
        for line in error_lines
        if line.strip() and line.split("\t", 1)[0].split(":", 1)[0] not in receipt_names
    })

    lines = [
        "# O4 grammar receipt run",
        "",
        f"Receipts: {len(receipts)} (target {coverage['expected_count'] if coverage else 207}). These record current state; they do not graduate grammars.",
        f"Fresh locked-C parity: {fresh_pass}/{len(receipts)} pass; incremental locked-C parity: {incremental_pass}/{len(receipts)} pass; both: {both_parity_pass}/{len(receipts)} pass.",
        f"Invariant gate: {invariant_pass}/{len(receipts)} pass.",
        f"Recorded timeouts: {timeout_count}; generator errors: {error_count}.",
        f"Separate C incremental diagnostics: {len(c_incremental_diagnostics)} steps. D8 evaluated {d8_clean_steps} clean-comparison steps and {d8_err_reuse_steps} ErrReuse-comparison steps ({d8_unlabeled_steps} steps without a recorded D8 comparison): {d8_permissible_c_splits} permissible C incremental/fresh splits on passing ErrReuse steps are diagnostic evidence, while {d8_required_failures} ErrReuse steps failed a required comparison.",
        "",
        "Compact route counts: " + ", ".join(f"{name}={route_counts[name]}" for name in ("accepted", "declined", "forest_route", "unavailable")),
        "Cohort counts: " + ", ".join(f"{name}={cohort_counts[name]}" for name in ("1a", "1b", "2", "3", "4-A", "4-B", "4-C", "4-D", "4-E", "4-F", "Lean 4")),
        "",
        "| Grammar | Cohort | Route today | Decline reason | Parity pass/fail | Invariant pass/fail |",
        "| --- | --- | --- | --- | --- | --- |",
    ]
    coverage_errors = []
    if coverage:
        for key in ("missing", "unexpected", "duplicates"):
            if coverage[key]:
                coverage_errors.append(f"{key}: {', '.join(coverage[key])}")
        lines[3:3] = ["Receipt coverage: " + ("; ".join(coverage_errors) if coverage_errors else "complete") + "."]
    for receipt in receipts:
        route = receipt["compact_route"]
        reason = route.get("decline_reason", "") or "; ".join(route.get("decline_reasons", []))
        execution_status = receipt.get("execution", {}).get("status")
        if execution_status == "timeout":
            parity = invariant = f"timeout ({receipt['execution'].get('time_limit', 'limit unspecified')})"
        else:
            fresh_status = receipt["fresh_parity"]["status"]
            incremental_status = receipt["incremental_parity"]["status"]
            if fresh_status == "pass" and incremental_status == "pass":
                parity = "pass"
            elif "unavailable" in (fresh_status, incremental_status):
                parity = "unavailable"
            else:
                parity = "fail"
            invariant = receipt["invariant_gate"]["status"]
        escaped_reason = reason.replace("|", "\\|")
        lines.append(f"| {receipt['grammar']['name']} | {receipt['cohort']} | {route['status']} | {escaped_reason} | {parity} | {invariant} |")
    (report_dir / "summary.md").write_text("\n".join(lines) + "\n")

    failures = {}
    for receipt in receipts:
        grammar = receipt["grammar"]["name"]
        for section in ("fresh_parity", "incremental_parity"):
            result = receipt[section]
            if result["status"] == "pass":
                continue
            candidates = [result.get("first_failure")]
            candidates.extend(file.get("first_divergence") for file in result.get("files", []))
            candidates.extend(step.get("first_failure") for step in result.get("steps", []))
            candidates = [failure for failure in candidates if failure]
            if not candidates:
                candidates = [{"category": "unspecified", "error": "failed without a first failure record"}]
            seen = set()
            for failure in candidates:
                category = failure.get("category", "unspecified")
                identity = (grammar, section, category)
                if identity in seen:
                    continue
                seen.add(identity)
                failures.setdefault(category, []).append((grammar, section, failure))
    finding_lines = ["# Receipt parity failures", ""]
    if not failures:
        finding_lines.append("No fresh or incremental locked-C parity failures were recorded.")
    else:
        finding_lines.append("Failures are grouped by recorded class. This list is evidence only; it does not decide whether a failure is already tracked.")
        for category in sorted(failures):
            finding_lines.extend(["", f"## {category}", ""])
            for grammar, section, failure in failures[category]:
                details = failure.get("path", "")
                if failure.get("error"):
                    details = (details + ": " if details else "") + failure["error"]
                values = ""
                if failure.get("go_value") or failure.get("c_value"):
                    values = f" (Go `{failure.get('go_value', '')}`, C `{failure.get('c_value', '')}`)"
                finding_lines.append(f"- `{grammar}` {section}: {details}{values}")
    (report_dir / "parity-failures.md").write_text("\n".join(finding_lines) + "\n")
    diagnostic_lines = ["# C incremental diagnostics", "", "These differences are diagnostic evidence separate from the D8 verdict: on an ErrReuse step a C incremental/fresh split is permissible when Go matches each C counterpart, and on a clean step it does not override Go incremental = Go fresh = fresh C.", ""]
    for grammar, site, failure in c_incremental_diagnostics:
        diagnostic_lines.append(f"- `{grammar}` {site}: {failure['category']} (C incremental `{failure.get('go_value', '')}`, C fresh `{failure.get('c_value', '')}`) {failure.get('error', '')}")
    if not c_incremental_diagnostics:
        diagnostic_lines.append("No C incremental diagnostics were recorded.")
    (report_dir / "c-incremental-diagnostics.md").write_text("\n".join(diagnostic_lines) + "\n")

    user_seconds = system_seconds = generator_elapsed_seconds = 0.0
    timed = 0
    for path in report_dir.glob(".*.time"):
        values = {}
        for line in path.read_text(errors="replace").splitlines():
            if "=" in line:
                key, value = line.split("=", 1)
                try:
                    values[key] = float(value)
                except ValueError:
                    continue
        if "receipt_user_seconds" in values and "receipt_system_seconds" in values:
            user_seconds += values["receipt_user_seconds"]
            system_seconds += values["receipt_system_seconds"]
            generator_elapsed_seconds += values.get("receipt_elapsed_seconds", 0.0)
            timed += 1
    runner_elapsed_seconds = 0.0
    runner_timed = 0
    for path in report_dir.glob(".*.runner-time"):
        for line in path.read_text(errors="replace").splitlines():
            if line.startswith("runner_elapsed_seconds="):
                try:
                    runner_elapsed_seconds += float(line.split("=", 1)[1])
                    runner_timed += 1
                except ValueError:
                    pass
    metrics = {
        "receipt_count": len(receipts),
        "timed_grammar_count": timed,
        "generator_user_cpu_seconds": round(user_seconds, 3),
        "generator_system_cpu_seconds": round(system_seconds, 3),
        "generator_total_cpu_seconds": round(user_seconds + system_seconds, 3),
        "generator_total_cpu_hours": round((user_seconds + system_seconds) / 3600, 4),
        "generator_elapsed_seconds": round(generator_elapsed_seconds, 3),
        "runner_timed_grammar_count": runner_timed,
        "runner_elapsed_seconds": round(runner_elapsed_seconds, 3),
        "runner_elapsed_hours": round(runner_elapsed_seconds / 3600, 4),
        "full_run_elapsed_seconds": int((report_dir / ".run-wall-seconds").read_text()) if (report_dir / ".run-wall-seconds").exists() else None,
        "route_counts": dict(route_counts),
        "cohort_counts": dict(cohort_counts),
        "fresh_parity_pass": fresh_pass,
        "incremental_parity_pass": incremental_pass,
        "fresh_and_incremental_parity_pass": both_parity_pass,
        "invariant_pass": invariant_pass,
        "timeout_count": timeout_count,
        "generator_error_count": error_count,
        "c_incremental_diagnostic_steps": len(c_incremental_diagnostics),
        "d8_clean_steps": d8_clean_steps,
        "d8_err_reuse_steps": d8_err_reuse_steps,
        "d8_unlabeled_steps": d8_unlabeled_steps,
        "d8_permissible_c_splits": d8_permissible_c_splits,
        "d8_required_failures": d8_required_failures,
    }
    if coverage:
        metrics["coverage"] = coverage
    (report_dir / "run-metrics.json").write_text(json.dumps(metrics, indent=2) + "\n")
    summary_path = report_dir / "summary.md"
    summary_path.write_text(
        summary_path.read_text()
        + f"\nGenerator CPU: {metrics['generator_total_cpu_seconds']:.3f} s ({metrics['generator_total_cpu_hours']:.4f} h).\n"
        + f"Summed per-grammar runner time: {metrics['runner_elapsed_seconds']:.3f} s ({metrics['runner_elapsed_hours']:.4f} h; {runner_timed} timed attempts for {len(receipts)} receipts).\n"
        + (f"Full local batch wall time: {metrics['full_run_elapsed_seconds']} s.\n" if metrics["full_run_elapsed_seconds"] is not None else "")
    )
    if coverage_errors:
        raise SystemExit("incomplete grammar receipts: " + "; ".join(coverage_errors))


if __name__ == "__main__":
    main()
