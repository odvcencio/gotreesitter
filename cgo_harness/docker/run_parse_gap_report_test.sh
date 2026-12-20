#!/usr/bin/env bash
# Tests for run_parse_gap_report.sh wrapper semantics (A11-45, A11-52,
# A11-31): the generated inner command must fail fast when the compile
# preflight fails, propagate report failure, and only set
# GOT_PARSE_PHASE_TIMING when phase timing is enabled.
#
# The Docker runner is stubbed via RUN_PARSE_GAP_RUNNER and the `go`
# binary inside the inner command is stubbed via PATH, so no Docker or
# network access is needed.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
WRAPPER="$REPO_ROOT/cgo_harness/docker/run_parse_gap_report.sh"

mkdir -p "$REPO_ROOT/harness_out"
TMP="$(mktemp -d "$REPO_ROOT/harness_out/parse-gap-wrapper-test-XXXXXX")"
cleanup() {
  if [[ -n "${TMP:-}" ]]; then
    rm -rf "$TMP"
  fi
}
trap cleanup EXIT

mkdir -p "$TMP/bin" "$TMP/work"

cat >"$TMP/bin/go" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$1" >>"${GO_LOG:?}"
if [[ "$1" == "test" && -n "${STUB_COMPILE_FAIL:-}" ]]; then
  exit 3
fi
if [[ "$1" == "run" && -n "${STUB_REPORT_FAIL:-}" ]]; then
  exit 4
fi
exit 0
EOF
chmod +x "$TMP/bin/go"

cat >"$TMP/stub_runner.sh" <<'EOF'
#!/usr/bin/env bash
set -uo pipefail
inner=""
prev=""
for arg in "$@"; do
  if [[ "$prev" == "--" ]]; then
    inner="$arg"
    break
  fi
  prev="$arg"
done
if [[ -z "$inner" ]]; then
  echo "stub runner: no inner command argument" >&2
  exit 99
fi
mkdir -p "${CAPTURE_DIR:?}"
printf '%s' "$inner" >"$CAPTURE_DIR/inner_cmd.txt"
transformed="$(printf '%s' "$inner" | sed "s|cd /workspace/cgo_harness|cd ${STUB_WORK:?}|g; s|/usr/bin/time -v||g")"
PATH="${STUB_BIN:?}:$PATH" bash -c "$transformed"
EOF
chmod +x "$TMP/stub_runner.sh"

FAILURES=0

fail() {
  echo "FAIL: $1" >&2
  FAILURES=$((FAILURES + 1))
}

pass() {
  echo "PASS: $1"
}

count_cmd() {
  local log="$1" word="$2"
  if [[ -f "$log" ]]; then
    grep -c "^${word}\$" "$log" || true
  else
    echo 0
  fi
}

invoke_wrapper() {
  local name="$1"
  shift
  mkdir -p "$TMP/capture-$name"
  GO_LOG="$TMP/go-$name.log" \
    CAPTURE_DIR="$TMP/capture-$name" \
    STUB_WORK="$TMP/work" \
    STUB_BIN="$TMP/bin" \
    RUN_PARSE_GAP_RUNNER="$TMP/stub_runner.sh" \
    "$WRAPPER" --no-build --report-timeout 0 --out-root "$TMP/out-$name" "$@" \
    >"$TMP/wrapper-$name.log" 2>&1
}

# Case 1: compile preflight fails, report would succeed. The report must
# never run and the wrapper must fail.
: >"$TMP/go-compile-fail.log"
status=0
STUB_COMPILE_FAIL=1 invoke_wrapper compile-fail || status=$?
if [[ $status -eq 0 ]]; then
  fail "compile-fail: wrapper exited 0, want nonzero"
else
  pass "compile-fail: wrapper exited nonzero ($status)"
fi
if [[ "$(count_cmd "$TMP/go-compile-fail.log" test)" == "1" ]]; then
  pass "compile-fail: compile preflight ran once"
else
  fail "compile-fail: compile preflight count = $(count_cmd "$TMP/go-compile-fail.log" test), want 1; log: $(cat "$TMP/go-compile-fail.log" 2>/dev/null)"
fi
if [[ "$(count_cmd "$TMP/go-compile-fail.log" run)" == "0" ]]; then
  pass "compile-fail: report invocation count is 0"
else
  fail "compile-fail: report ran after failed preflight (count=$(count_cmd "$TMP/go-compile-fail.log" run))"
fi
if grep -q "set -euo pipefail" "$TMP/capture-compile-fail/inner_cmd.txt" 2>/dev/null; then
  pass "compile-fail: inner command sets -euo pipefail"
else
  fail "compile-fail: inner command missing set -euo pipefail"
fi
if grep -q "GOT_PARSE_PHASE_TIMING='0'" "$TMP/capture-compile-fail/inner_cmd.txt" 2>/dev/null; then
  fail "compile-fail: inner command sets GOT_PARSE_PHASE_TIMING='0' when disabled"
else
  pass "compile-fail: disabled phase timing omits GOT_PARSE_PHASE_TIMING assignment"
fi

# Case 2: compile succeeds, report fails. Both run once, wrapper fails.
unset STUB_COMPILE_FAIL
status=0
STUB_REPORT_FAIL=1 invoke_wrapper report-fail || status=$?
if [[ $status -eq 0 ]]; then
  fail "report-fail: wrapper exited 0, want nonzero"
else
  pass "report-fail: wrapper exited nonzero ($status)"
fi
if [[ "$(count_cmd "$TMP/go-report-fail.log" test)" == "1" && "$(count_cmd "$TMP/go-report-fail.log" run)" == "1" ]]; then
  pass "report-fail: compile and report each ran once"
else
  fail "report-fail: counts test=$(count_cmd "$TMP/go-report-fail.log" test) run=$(count_cmd "$TMP/go-report-fail.log" run), want 1 and 1"
fi
unset STUB_REPORT_FAIL

# Case 3: both succeed.
status=0
invoke_wrapper success || status=$?
if [[ $status -ne 0 ]]; then
  fail "success: wrapper exited $status, want 0; log: $(cat "$TMP/wrapper-success.log")"
else
  pass "success: wrapper exited 0"
fi
if [[ "$(count_cmd "$TMP/go-success.log" test)" == "1" && "$(count_cmd "$TMP/go-success.log" run)" == "1" ]]; then
  pass "success: compile and report each ran once"
else
  fail "success: counts test=$(count_cmd "$TMP/go-success.log" test) run=$(count_cmd "$TMP/go-success.log" run), want 1 and 1"
fi

# Case 4: --phase-timing enables the env assignment in the inner command.
status=0
invoke_wrapper phase-timing --phase-timing || status=$?
if [[ $status -ne 0 ]]; then
  fail "phase-timing: wrapper exited $status, want 0; log: $(cat "$TMP/wrapper-phase-timing.log")"
elif grep -q "GOT_PARSE_PHASE_TIMING='1'" "$TMP/capture-phase-timing/inner_cmd.txt" 2>/dev/null; then
  pass "phase-timing: inner command sets GOT_PARSE_PHASE_TIMING='1'"
else
  fail "phase-timing: inner command missing GOT_PARSE_PHASE_TIMING='1'"
fi

# Case 5: retired modes are rejected before any inner command runs.
status=0
invoke_wrapper retired-mode --modes go_no_tree || status=$?
if [[ $status -eq 0 ]]; then
  fail "retired-mode: wrapper exited 0, want nonzero"
elif grep -q "unavailable" "$TMP/wrapper-retired-mode.log"; then
  pass "retired-mode: wrapper rejected go_no_tree as unavailable"
else
  fail "retired-mode: wrapper log missing unavailable diagnostic: $(cat "$TMP/wrapper-retired-mode.log")"
fi
if [[ "$(count_cmd "$TMP/go-retired-mode.log" run)" == "0" ]]; then
  pass "retired-mode: inner go invocations did not run"
else
  fail "retired-mode: inner go command ran despite rejection"
fi

# Case 6: unsupported instrumentation is rejected before running.
status=0
invoke_wrapper instrumentation --equiv-counters || status=$?
if [[ $status -eq 0 ]]; then
  fail "instrumentation: wrapper exited 0, want nonzero"
elif grep -q "unsupported instrumentation" "$TMP/wrapper-instrumentation.log"; then
  pass "instrumentation: wrapper rejected --equiv-counters as unsupported"
else
  fail "instrumentation: wrapper log missing unsupported diagnostic: $(cat "$TMP/wrapper-instrumentation.log")"
fi

# Case 7: --reduce-timing and --action-timing are rejected before running.
status=0
invoke_wrapper reduce-timing --reduce-timing || status=$?
if [[ $status -ne 2 ]]; then
  fail "reduce-timing: wrapper exited $status, want 2; log: $(cat "$TMP/wrapper-reduce-timing.log")"
elif grep -q "unsupported instrumentation" "$TMP/wrapper-reduce-timing.log"; then
  pass "reduce-timing: wrapper rejected --reduce-timing as unsupported"
else
  fail "reduce-timing: wrapper log missing unsupported diagnostic: $(cat "$TMP/wrapper-reduce-timing.log")"
fi
if [[ "$(count_cmd "$TMP/go-reduce-timing.log" run)" == "0" ]]; then
  pass "reduce-timing: inner go invocations did not run"
else
  fail "reduce-timing: inner go command ran despite rejection"
fi
status=0
invoke_wrapper action-timing --action-timing || status=$?
if [[ $status -ne 2 ]]; then
  fail "action-timing: wrapper exited $status, want 2; log: $(cat "$TMP/wrapper-action-timing.log")"
elif grep -q "unsupported instrumentation" "$TMP/wrapper-action-timing.log"; then
  pass "action-timing: wrapper rejected --action-timing as unsupported"
else
  fail "action-timing: wrapper log missing unsupported diagnostic: $(cat "$TMP/wrapper-action-timing.log")"
fi
if [[ "$(count_cmd "$TMP/go-action-timing.log" run)" == "0" ]]; then
  pass "action-timing: inner go invocations did not run"
else
  fail "action-timing: inner go command ran despite rejection"
fi

if [[ $FAILURES -gt 0 ]]; then
  echo "run_parse_gap_report_test: $FAILURES failure(s)" >&2
  exit 1
fi
echo "run_parse_gap_report_test: PASS"
