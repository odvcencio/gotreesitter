#!/usr/bin/env bash
# Regression tests for the synthetic Go benchmark drivers
# (run_go_head_to_head.sh and run_claim_suite.sh).
#
# Both drivers are copied into a stub tree whose `go` and pure-C benchmark
# are fakes, so no real benchmark (or network/C-oracle work) runs. The
# stubs record argv, cwd, and GOT_BENCH_FUNC_COUNT and emit scripted
# benchmark rows. Assertions cover:
#   - pure-Go benchmarks run from ./roottest/bench (not the repo root)
#   - the CGo arm stays in the harness module on `.`
#   - FUNC_COUNT propagates to both arms (500 default, 2000 non-default)
#   - empty output, a missing row, a zero measurement, and a failing
#     command are all rejected before the next arm starts
#   - the Go and pure-C synthetic generators share prelude/function format
set -uo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "$script_dir/../.." && pwd)"
test_root="$(mktemp -d "${TMPDIR:-/tmp}/gts-go-driver-test.XXXXXX")"
cleanup() { rm -rf -- "$test_root"; }
trap cleanup EXIT

fail() { printf 'not ok - %s\n' "$1" >&2; exit 1; }
pass() { printf 'ok - %s\n' "$1"; }

assert_contains() {
  grep -F -- "$1" "$2" >/dev/null || fail "expected '$1' in $2 (content: $(head -c 400 "$2" 2>/dev/null))"
}
assert_not_contains() {
  if grep -F -- "$1" "$2" >/dev/null; then
    fail "unexpected '$1' in $2 (content: $(head -c 400 "$2" 2>/dev/null))"
  fi
}
assert_missing_or_empty() {
  [[ ! -s "$1" ]] || fail "expected $1 to be absent/empty, content: $(cat "$1")"
}

stub_repo="$test_root/repo"
stub_pure_c="$stub_repo/cgo_harness/pure_c"
mkdir -p "$stub_pure_c" "$test_root/bin"
cp "$script_dir/run_claim_suite.sh" "$script_dir/run_go_head_to_head.sh" "$stub_pure_c/"
chmod +x "$stub_pure_c/run_claim_suite.sh" "$stub_pure_c/run_go_head_to_head.sh"

# Fake pure-C driver: records its arguments, emits parseable ns/op rows.
# FAKE_C_SCENARIO=zero makes only the pure-C arm emit a zero full-parse row.
# FAKE_C_SCENARIO=fail makes the pure-C arm print a captured marker to stdout
# and exit 2, like a failing pure-C benchmark command.
cat >"$stub_pure_c/run_go_benchmark.sh" <<'EOF'
#!/usr/bin/env bash
printf 'args=%s\n' "$*" >>"${FAKE_C_LOG:-/dev/null}"
if [[ "${FAKE_C_SCENARIO:-}" == "zero" ]]; then
  printf 'pure_c_full_ns_op=0\n'
  printf 'pure_c_inc_edit_ns_op=200\n'
  printf 'pure_c_inc_edit_random_ns_op=300\n'
  printf 'pure_c_inc_noedit_ns_op=400\n'
  exit 0
fi
if [[ "${FAKE_C_SCENARIO:-}" == "empty" ]]; then
  exit 0
fi
if [[ "${FAKE_C_SCENARIO:-}" == "fail" ]]; then
  printf 'stub pure-C failure output\n'
  exit 2
fi
printf 'pure_c_full_ns_op=100\n'
printf 'pure_c_inc_edit_ns_op=200\n'
printf 'pure_c_inc_edit_random_ns_op=300\n'
printf 'pure_c_inc_noedit_ns_op=400\n'
EOF
chmod +x "$stub_pure_c/run_go_benchmark.sh"

# Stub go: logs cwd/env/argv, handles `go version`, emits scripted rows.
cat >"$test_root/bin/go" <<'EOF'
#!/usr/bin/env bash
printf 'cwd=%s func_count=%s args=%s\n' "$PWD" "${GOT_BENCH_FUNC_COUNT:-}" "$*" >>"${GO_STUB_LOG:-/dev/null}"
if [[ "${1:-}" == "version" ]]; then
  echo "go version stub"
  exit 0
fi
is_cgo_arm=0
if [[ "$*" == *"treesitter_c_bench"* ]]; then
  is_cgo_arm=1
fi
# GO_STUB_SCENARIO_CGO overrides the scenario for the cgo arm only, so a
# test can make only that arm emit a zero row while the Go arm stays complete.
scenario="${GO_STUB_SCENARIO:-complete}"
if [[ "$is_cgo_arm" == "1" && -n "${GO_STUB_SCENARIO_CGO:-}" ]]; then
  scenario="$GO_STUB_SCENARIO_CGO"
fi
case "$scenario" in
  fail)
    echo "stub go failure" >&2
    exit 1
    ;;
  fail_output)
    printf '%s\n' '--- FAIL: BenchmarkGoParseFull'
    exit 1
    ;;
  empty)
    exit 0
    ;;
esac
if [[ "$is_cgo_arm" == "1" ]]; then
  names=(
    "BenchmarkCTreeSitterGoParseFull"
    "BenchmarkCTreeSitterGoParseIncrementalSingleByteEdit"
    "BenchmarkCTreeSitterGoParseIncrementalRandomSingleByteEdit"
    "BenchmarkCTreeSitterGoParseIncrementalNoEdit"
  )
else
  names=(
    "BenchmarkGoParseFull"
    "BenchmarkGoParseIncrementalSingleByteEdit"
    "BenchmarkGoParseIncrementalRandomSingleByteEdit"
    "BenchmarkGoParseIncrementalNoEdit"
  )
fi
for i in "${!names[@]}"; do
  # "missing" omits the no-edit row; "zero" emits a zero full-parse row.
  if [[ "$scenario" == "missing" && $i -eq 3 ]]; then
    continue
  fi
  ns=1000
  if [[ "$scenario" == "zero" && $i -eq 0 ]]; then
    ns=0
  fi
  printf '%s-8\t%s\tns/op\t10\tB/op\t1\tallocs/op\n' "${names[$i]}" "$ns"
done
EOF
chmod +x "$test_root/bin/go"
export PATH="$test_root/bin:$PATH"

GO_STUB_LOG="$test_root/go.log"
FAKE_C_LOG="$test_root/c.log"
export GO_STUB_LOG FAKE_C_LOG
reset_logs() {
  rm -f "$GO_STUB_LOG" "$FAKE_C_LOG"
  : >"$GO_STUB_LOG"
  : >"$FAKE_C_LOG"
}
bench_invocations() {
  grep -c 'args=test ' "$GO_STUB_LOG" || true
}

# --- run_go_head_to_head.sh --------------------------------------------------
head_driver="$stub_pure_c/run_go_head_to_head.sh"

reset_logs
GO_STUB_SCENARIO=complete bash "$head_driver" 2000 >"$test_root/head2000.out" 2>"$test_root/head2000.err" \
  || fail "head-to-head complete/2000 exited non-zero: $(cat "$test_root/head2000.err")"
assert_contains "args=test ./roottest/bench" "$GO_STUB_LOG"
assert_contains "func_count=2000" "$GO_STUB_LOG"
assert_contains "cwd=$stub_repo func_count=2000 args=test ./roottest/bench" "$GO_STUB_LOG"
assert_contains "args=2000 " "$FAKE_C_LOG"
assert_contains "BenchmarkGoParseFull-8" "$test_root/head2000.out"
assert_contains "BenchmarkGoParseIncrementalNoEdit-8" "$test_root/head2000.out"
pass 'head-to-head runs ./roottest/bench from the repo root and propagates 2000 functions to Go and C arms'

# On success the pure-C rows must reach stdout after the Go rows: dropping
# the final cat of the pure-C output file must fail this check.
assert_contains "pure_c_full_ns_op=100" "$test_root/head2000.out"
assert_contains "pure_c_inc_noedit_ns_op=400" "$test_root/head2000.out"
awk '/^BenchmarkGoParseIncrementalNoEdit-8/ { go_row = NR } /^pure_c_full_ns_op=/ && pure_c_row == 0 { pure_c_row = NR } END { exit !(go_row > 0 && pure_c_row > go_row) }' "$test_root/head2000.out" \
  || fail "head-to-head did not print pure-C rows to stdout after the Go rows: $(cat "$test_root/head2000.out")"
pass 'head-to-head prints the pure-C rows to stdout after the Go rows on success'

reset_logs
GO_STUB_SCENARIO=complete bash "$head_driver" >"$test_root/head500.out" 2>"$test_root/head500.err" \
  || fail "head-to-head complete/default exited non-zero: $(cat "$test_root/head500.err")"
assert_contains "func_count=500" "$GO_STUB_LOG"
assert_contains "args=500 " "$FAKE_C_LOG"
pass 'head-to-head propagates the 500-function default to both arms'

for scenario in empty missing zero fail; do
  reset_logs
  if GO_STUB_SCENARIO="$scenario" bash "$head_driver" 500 >"$test_root/head-$scenario.out" 2>"$test_root/head-$scenario.err"; then
    fail "head-to-head accepted scenario=$scenario"
  fi
  assert_missing_or_empty "$FAKE_C_LOG"
  # For missing/zero the captured Go rows (with their -8 suffix, which the
  # validator's own message lacks) must be printed to stderr, not stdout:
  # dropping the cat of the captured Go output after validation fails
  # must fail these checks.
  case "$scenario" in
    empty) assert_contains "BenchmarkGoParseFull" "$test_root/head-$scenario.err" ;;
    missing)
      assert_contains "BenchmarkGoParseIncrementalNoEdit" "$test_root/head-$scenario.err"
      assert_contains "BenchmarkGoParseFull-8" "$test_root/head-$scenario.err"
      assert_not_contains "BenchmarkGoParseFull-8" "$test_root/head-$scenario.out"
      ;;
    zero)
      assert_contains "BenchmarkGoParseFull-8" "$test_root/head-$scenario.err"
      assert_not_contains "BenchmarkGoParseFull-8" "$test_root/head-$scenario.out"
      ;;
    fail) assert_contains "failed" "$test_root/head-$scenario.err" ;;
  esac
  pass "head-to-head rejects $scenario Go output before the C arm"
done

# A Go command failure must surface the captured go test output on stderr
# (the exit trap deletes the temp file, so without printing it the user
# would only see the driver's own one-line message).
reset_logs
if GO_STUB_SCENARIO=fail_output bash "$head_driver" 500 >"$test_root/head-fail-output.out" 2>"$test_root/head-fail-output.err"; then
  fail "head-to-head accepted scenario=fail_output"
fi
assert_contains "--- FAIL: BenchmarkGoParseFull" "$test_root/head-fail-output.err"
assert_missing_or_empty "$FAKE_C_LOG"
pass 'head-to-head prints captured Go failure output to stderr before exiting'

# A zero-ns pure-C row must fail the head-to-head driver and name the pure-C arm.
reset_logs
if GO_STUB_SCENARIO=complete FAKE_C_SCENARIO=zero bash "$head_driver" 500 >"$test_root/head-purec-zero.out" 2>"$test_root/head-purec-zero.err"; then
  fail "head-to-head accepted a zero-ns pure-C row"
fi
assert_contains "non-positive benchmark measurement: pure-C pure_c_full_ns_op=0" "$test_root/head-purec-zero.err"
pass 'head-to-head rejects a zero-ns pure-C row and names the pure-C arm'

# A pure-C arm that prints no rows must be rejected as missing pure-C output.
reset_logs
if GO_STUB_SCENARIO=complete FAKE_C_SCENARIO=empty bash "$head_driver" 500 >"$test_root/head-purec-empty.out" 2>"$test_root/head-purec-empty.err"; then
  fail "head-to-head accepted a pure-C arm that prints no rows"
fi
assert_contains "missing benchmark output: pure-C output" "$test_root/head-purec-empty.err"
assert_contains "pure_c_full_ns_op" "$test_root/head-purec-empty.err"
assert_not_contains "pure_c_full_ns_op=" "$test_root/head-purec-empty.out"
pass 'head-to-head rejects a pure-C arm that prints no rows'

# A failing pure-C command must surface its captured output on stderr (the
# exit trap deletes the temp file) and the driver must exit with the
# command's own exit code (2), not 1.
reset_logs
if GO_STUB_SCENARIO=complete FAKE_C_SCENARIO=fail bash "$head_driver" 500 >"$test_root/head-purec-fail.out" 2>"$test_root/head-purec-fail.err"; then
  fail "head-to-head accepted a failing pure-C command"
else
  pure_c_fail_code=$?
  [[ "$pure_c_fail_code" == "2" ]] || fail "head-to-head exited $pure_c_fail_code for a failing pure-C command, want 2: $(cat "$test_root/head-purec-fail.err")"
fi
assert_contains "pure-C benchmark command failed" "$test_root/head-purec-fail.err"
assert_contains "stub pure-C failure output" "$test_root/head-purec-fail.err"
assert_not_contains "stub pure-C failure output" "$test_root/head-purec-fail.out"
pass 'head-to-head prints captured pure-C failure output to stderr and exits with the pure-C exit code'

# A failing run must not leave its temp files behind in TMPDIR.
reset_logs
head_tmpdir="$test_root/head-tmpdir"
mkdir -p "$head_tmpdir"
if TMPDIR="$head_tmpdir" GO_STUB_SCENARIO=fail bash "$head_driver" 500 >"$test_root/head-tmpdir.out" 2>"$test_root/head-tmpdir.err"; then
  fail "head-to-head accepted scenario=fail for the TMPDIR cleanup check"
fi
leftover_tmp_files="$(ls -A "$head_tmpdir")"
[[ -z "$leftover_tmp_files" ]] || fail "failing head-to-head run left temp files in TMPDIR ($head_tmpdir): $leftover_tmp_files"
pass 'head-to-head failing run leaves no temp files behind in TMPDIR'

# The cleanup trap must be installed before the second mktemp: a stub
# mktemp that fails on its second call must not leave the first temp
# file behind. The call counter lives under $test_root, not in the
# fresh TMPDIR being checked.
real_mktemp="$(command -v mktemp)"
[[ -n "$real_mktemp" ]] || fail "real mktemp not found via command -v mktemp"
mktemp_stub_bin="$test_root/mktemp-stub-bin"
mktemp_counter_file="$test_root/mktemp-counter.txt"
mktemp_tmpdir="$test_root/head-mktemp-tmpdir"
mkdir -p "$mktemp_stub_bin" "$mktemp_tmpdir"
printf '0\n' >"$mktemp_counter_file"
cat >"$mktemp_stub_bin/mktemp" <<'EOF'
#!/usr/bin/env bash
mktemp_count="$(cat "$MKTEMP_STUB_COUNTER_FILE")"
mktemp_count=$((mktemp_count + 1))
printf '%s\n' "$mktemp_count" >"$MKTEMP_STUB_COUNTER_FILE"
if [[ "$mktemp_count" -ge 2 ]]; then
  exit 1
fi
exec "$MKTEMP_STUB_REAL_MKTEMP" "$@"
EOF
chmod +x "$mktemp_stub_bin/mktemp"
if MKTEMP_STUB_COUNTER_FILE="$mktemp_counter_file" MKTEMP_STUB_REAL_MKTEMP="$real_mktemp" TMPDIR="$mktemp_tmpdir" PATH="$mktemp_stub_bin:$PATH" GO_STUB_SCENARIO=complete bash "$head_driver" 500 >"$test_root/head-mktemp.out" 2>"$test_root/head-mktemp.err"; then
  fail "head-to-head accepted a failing second mktemp: $(cat "$test_root/head-mktemp.err")"
fi
leftover_mktemp_files="$(ls -A "$mktemp_tmpdir")"
[[ -z "$leftover_mktemp_files" ]] || fail "head-to-head left temp files in TMPDIR ($mktemp_tmpdir) when the second mktemp failed: $leftover_mktemp_files"
pass 'head-to-head removes the first temp file when the second mktemp fails and leaves TMPDIR empty'

# --- run_claim_suite.sh --------------------------------------------------------
claim_driver="$stub_pure_c/run_claim_suite.sh"

reset_logs
claim_out="$test_root/claim2000"
if ! RUNS=1 SIZES=2000 OUT_DIR="$claim_out" GO_STUB_SCENARIO=complete bash "$claim_driver" >"$test_root/claim2000.out" 2>"$test_root/claim2000.err"; then
  fail "claim suite complete/2000 exited non-zero: $(cat "$test_root/claim2000.err")"
fi
assert_contains "args=test ./roottest/bench" "$GO_STUB_LOG"
assert_contains "func_count=2000 args=test ./roottest/bench" "$GO_STUB_LOG"
assert_contains "func_count=2000" "$GO_STUB_LOG"
assert_contains "treesitter_c_bench" "$GO_STUB_LOG"
assert_contains "cwd=$stub_repo/cgo_harness" "$GO_STUB_LOG"
assert_contains "args=2000 " "$FAKE_C_LOG"
data_tsv="$(find "$claim_out" -name data.tsv | head -n1)"
[[ -n "$data_tsv" && -f "$data_tsv" ]] || fail "claim suite produced no data.tsv under $claim_out"
assert_contains "gotreesitter" "$data_tsv"
assert_contains "inc_noedit" "$data_tsv"
pass 'claim suite runs ./roottest/bench, keeps the harness CGo arm, and propagates 2000'

for scenario in empty missing zero fail; do
  reset_logs
  claim_out="$test_root/claim-$scenario"
  if RUNS=1 SIZES=500 OUT_DIR="$claim_out" GO_STUB_SCENARIO="$scenario" bash "$claim_driver" >"$test_root/claim-$scenario.out" 2>"$test_root/claim-$scenario.err"; then
    fail "claim suite accepted scenario=$scenario"
  fi
  assert_missing_or_empty "$FAKE_C_LOG"
  [[ "$(bench_invocations)" == "1" ]] \
    || fail "claim suite scenario=$scenario ran $(bench_invocations) go test invocations, want 1 (rejected before other arms): $(cat "$GO_STUB_LOG")"
  pass "claim suite rejects $scenario Go output before the other arms"
done

# Only the cgo arm prints a zero-ns row (GO_STUB_SCENARIO_CGO=zero while the
# Go arm stays complete): the suite must fail and name the cgo arm.
reset_logs
claim_out="$test_root/claim-cgo-zero"
if RUNS=1 SIZES=500 OUT_DIR="$claim_out" GO_STUB_SCENARIO=complete GO_STUB_SCENARIO_CGO=zero bash "$claim_driver" >"$test_root/claim-cgo-zero.out" 2>"$test_root/claim-cgo-zero.err"; then
  fail "claim suite accepted a zero-ns cgo row"
fi
assert_contains "non-positive benchmark measurement: cgo" "$test_root/claim-cgo-zero.err"
assert_contains "BenchmarkCTreeSitterGoParseFull" "$test_root/claim-cgo-zero.err"
assert_missing_or_empty "$FAKE_C_LOG"
[[ "$(bench_invocations)" == "2" ]] \
  || fail "claim suite cgo-zero ran $(bench_invocations) go test invocations, want 2 (Go arm then failing cgo arm): $(cat "$GO_STUB_LOG")"
pass 'claim suite rejects a zero-ns cgo row and names the cgo arm'

# Only the pure-C arm prints a zero-ns row (FAKE_C_SCENARIO=zero while both
# go arms stay complete): the suite must fail and name the pure-C arm.
reset_logs
claim_out="$test_root/claim-purec-zero"
if RUNS=1 SIZES=500 OUT_DIR="$claim_out" GO_STUB_SCENARIO=complete FAKE_C_SCENARIO=zero bash "$claim_driver" >"$test_root/claim-purec-zero.out" 2>"$test_root/claim-purec-zero.err"; then
  fail "claim suite accepted a zero-ns pure-C row"
fi
assert_contains "non-positive benchmark measurement: pure_c pure_c_full_ns_op=0" "$test_root/claim-purec-zero.err"
[[ "$(bench_invocations)" == "2" ]] \
  || fail "claim suite pure-C-zero ran $(bench_invocations) go test invocations, want 2 (Go and cgo arms complete): $(cat "$GO_STUB_LOG")"
pass 'claim suite rejects a zero-ns pure-C row and names the pure-C arm'

# --- Synthetic generator identity ----------------------------------------------
go_gen="$repo_root/roottest/bench/benchmark_test.go"
c_gen="$script_dir/go_benchmark.c"
for needle in 'package main' 'func f%d() int { v := %d; return v }'; do
  assert_contains "$needle" "$go_gen"
  assert_contains "$needle" "$c_gen"
done
# The exact prelude escapes must match across the two generators.
assert_contains 'package main\n\n' "$go_gen"
assert_contains 'package main\n\n' "$c_gen"
assert_contains 'return v }\n' "$go_gen"
assert_contains 'return v }\n' "$c_gen"
pass 'Go and pure-C synthetic generators share package prelude and function format'

echo "PASS: go_driver_test.sh"
