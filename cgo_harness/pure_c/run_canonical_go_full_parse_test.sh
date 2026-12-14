#!/usr/bin/env bash
# Literal needles and variables consumed by the sourced driver are intentional.
# shellcheck disable=SC2016,SC2034,SC2030,SC2031
# Regression tests for run_canonical_go_full_parse.sh admission checks.
# Covers: production package selection, exact benchmark/preflight presence,
# mandatory multi_iters/op metric (absent, insufficient, complete), retired
# backends, and the synthetic complete admission row used by
# verify_go_workload_floor. No engine, Docker, or network work is started:
# the driver is sourced (its main guard keeps it inert) and its admission
# helpers are called directly against stub binaries and synthetic rows.
set -uo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
driver="$script_dir/run_canonical_go_full_parse.sh"
test_root="$(mktemp -d "${TMPDIR:-/tmp}/gts-canonical-driver-test.XXXXXX")"
cleanup() { rm -rf -- "$test_root"; }
trap cleanup EXIT

fail() { printf 'not ok - %s\n' "$1" >&2; exit 1; }
pass() { printf 'ok - %s\n' "$1"; }

assert_contains() {
  grep -F -- "$1" "$2" >/dev/null || fail "missing '$1' in $2 (content: $(head -c 400 "$2" 2>/dev/null))"
}
assert_not_contains() {
  if grep -F -- "$1" "$2" >/dev/null; then
    fail "unexpected '$1' in $2 (content: $(head -c 400 "$2" 2>/dev/null))"
  fi
}

# --- Static admission surface (also the pre-fix failure tripwire) -----------
[[ -f "$driver" ]] || fail "driver missing: $driver"
assert_contains 'GO_PACKAGE="./roottest/bench"' "$driver"
assert_contains 'go test -c -o "$GO_BIN" "$GO_PACKAGE"' "$driver"
assert_not_contains 'go test -c -o "$GO_BIN" .' "$driver"
assert_contains 'go test $GO_PACKAGE -run' "$driver"
# Docker preflight must target the same package variable, not the root.
# Check the Docker invocation line itself (not any $GO_PACKAGE mention in
# the file, which made the previous OR-fallback check unable to fail):
# the line after run_parity_in_docker.sh must run `go test $GO_PACKAGE`.
awk '/run_parity_in_docker\.sh/ { getline; print }' "$driver" | grep -F 'go test $GO_PACKAGE' >/dev/null \
  || fail "Docker preflight does not use \$GO_PACKAGE"
# The driver must be sourcable without running its main body.
assert_contains 'BASH_SOURCE[0]' "$driver"
pass 'production package is ./roottest/bench for build and Docker preflight'

# --- Source the driver helpers ----------------------------------------------
# shellcheck disable=SC1090
source "$driver"
GO_BENCHMARK="BenchmarkGoParseWarmRealDFA"
GO_PREFLIGHT="TestGoFullParseBenchmarkFixturesParseClean"
OUT_DIR="$test_root/out"
mkdir -p "$OUT_DIR"
declare -A FIXTURE_MIN_MAX_STACKS=(["rewrite"]=8)
declare -A FIXTURE_MIN_MULTI_ITERS=(["rewrite"]=500)
declare -A FIXTURE_MIN_MULTI_TOKENS=(["rewrite"]=400)

# --- Retired backends are rejected explicitly --------------------------------
for backend in candidate selected-store; do
  err="$test_root/retired-$backend.err"
  if (GO_BACKEND="$backend"; validate_go_backend) 2>"$err"; then
    fail "retired backend $backend was accepted by validate_go_backend"
  fi
  assert_contains "retired" "$err"
  assert_contains "$backend" "$err"
done
(GO_BACKEND="production"; validate_go_backend) \
  || fail "production backend rejected by validate_go_backend"
pass 'candidate and selected-store are rejected as retired; production admitted'

# Integration: invoking the driver with a retired backend dies before it
# creates an output directory or starts expensive work.
retired_out="$test_root/retired-out"
retired_err="$test_root/retired-driver.err"
if bash "$driver" --go-backend candidate --out "$retired_out" 2>"$retired_err"; then
  fail "driver accepted --go-backend candidate"
fi
assert_contains "retired" "$retired_err"
[[ ! -e "$retired_out" ]] || fail "driver created output dir before rejecting retired backend"
pass 'driver rejects retired backend before starting work'

# --- Empty --go-backend is rejected -----------------------------------------
err="$test_root/empty-backend.err"
if (GO_BACKEND=""; validate_go_backend) 2>"$err"; then
  fail "empty go backend was accepted by validate_go_backend"
fi
assert_contains "empty" "$err"
assert_contains "go backend" "$err"
(unset GO_BACKEND; validate_go_backend) \
  || fail "unset go backend (production default) rejected by validate_go_backend"
pass 'empty go backend rejected; production default admitted'

# Integration: --go-backend '' dies with exit 2 before creating output.
empty_out="$test_root/empty-backend-out"
empty_err="$test_root/empty-backend-driver.err"
if bash "$driver" --go-backend '' --out "$empty_out" >"$test_root/empty-backend-driver.out" 2>"$empty_err"; then
  fail "driver accepted --go-backend ''"
else
  empty_code=$?
  [[ "$empty_code" == "2" ]] || fail "driver --go-backend '' exited $empty_code, want 2: $(cat "$empty_err")"
fi
assert_contains "empty" "$empty_err"
[[ ! -e "$empty_out" ]] || fail "driver created output dir before rejecting empty backend"
pass 'driver rejects empty --go-backend value with exit 2 before starting work'

# --- Exact benchmark / preflight presence in the test binary -----------------
fake_bin="$test_root/fake.test"
cat >"$fake_bin" <<'EOF'
#!/usr/bin/env bash
for arg in "$@"; do
  case "$arg" in
    *BenchmarkGoParseWarmRealDFA*)
      [[ "${FAKE_BENCH_PRESENT:-1}" == "1" ]] && echo "BenchmarkGoParseWarmRealDFA"
      exit 0
      ;;
    *TestGoFullParseBenchmarkFixturesParseClean*)
      if [[ "$*" == *"-test.list"* ]]; then
        [[ "${FAKE_PREFLIGHT_PRESENT:-1}" == "1" ]] && echo "TestGoFullParseBenchmarkFixturesParseClean"
        exit 0
      fi
      echo "preflight ran"
      exit "${FAKE_PREFLIGHT_EXIT:-0}"
      ;;
  esac
done
exit 0
EOF
chmod +x "$fake_bin"

# Present entries pass; the preflight actually runs.
(export FAKE_BENCH_PRESENT=1; require_test_binary_entry "$fake_bin" "BenchmarkGoParseWarmRealDFA" "$test_root/list-bench.txt") \
  || fail "present benchmark entry rejected"
(export FAKE_PREFLIGHT_PRESENT=1; require_test_binary_entry "$fake_bin" "TestGoFullParseBenchmarkFixturesParseClean" "$test_root/list-pre.txt") \
  || fail "present preflight entry rejected"
(export FAKE_PREFLIGHT_EXIT=0; run_go_preflight "$fake_bin" "TestGoFullParseBenchmarkFixturesParseClean" "$test_root/preflight-ok.txt") \
  || fail "passing preflight rejected"
pass 'exact benchmark and preflight entries verified and preflight runs'

# Missing benchmark entry fails.
err="$test_root/missing-bench.err"
if (export FAKE_BENCH_PRESENT=0; require_test_binary_entry "$fake_bin" "BenchmarkGoParseWarmRealDFA" "$test_root/list-bench2.txt") 2>"$err"; then
  fail "missing benchmark entry was admitted"
fi
assert_contains "BenchmarkGoParseWarmRealDFA" "$err"
pass 'missing benchmark entry rejected'

# Missing preflight entry fails (a bare -test.run would silently pass).
err="$test_root/missing-preflight.err"
if (export FAKE_PREFLIGHT_PRESENT=0; require_test_binary_entry "$fake_bin" "TestGoFullParseBenchmarkFixturesParseClean" "$test_root/list-pre2.txt") 2>"$err"; then
  fail "missing preflight entry was admitted"
fi
assert_contains "TestGoFullParseBenchmarkFixturesParseClean" "$err"
pass 'missing preflight entry rejected'

# A preflight that runs but fails is rejected.
err="$test_root/preflight-fail.err"
if (export FAKE_PREFLIGHT_EXIT=1; run_go_preflight "$fake_bin" "TestGoFullParseBenchmarkFixturesParseClean" "$test_root/preflight-fail.txt") 2>"$err"; then
  fail "failing preflight was admitted"
fi
pass 'failing preflight rejected'

# --- Mandatory multi_iters/op admission --------------------------------------
# Absent metric: benchmark row carries multi_tokens/op but no multi_iters/op.
raw_absent="$test_root/raw-absent.txt"
cat >"$raw_absent" <<'EOF'
BenchmarkGoParseWarmRealDFA/rewrite-1	12345	ns/op	100	B/op	2	allocs/op	8	max_stacks	400	multi_tokens/op
EOF
err="$test_root/absent-metric.err"
if (require_multi_iters_metric "rewrite" "$raw_absent" 500) 2>"$err"; then
  fail "absent multi_iters/op was admitted"
fi
assert_contains "multi_iters/op" "$err"
assert_contains "blocked" "$err"
pass 'absent multi_iters/op blocked with explicit admission error'

# Insufficient metric: present but below the frozen 500 floor.
raw_low="$test_root/raw-low.txt"
cat >"$raw_low" <<'EOF'
BenchmarkGoParseWarmRealDFA/rewrite-1	12345	ns/op	100	B/op	2	allocs/op	499	multi_iters/op	400	multi_tokens/op
EOF
err="$test_root/low-metric.err"
if (require_multi_iters_metric "rewrite" "$raw_low" 500) 2>"$err"; then
  fail "insufficient multi_iters/op (499 < 500) was admitted"
fi
assert_contains "499" "$err"
pass 'insufficient multi_iters/op rejected'

# Complete metric: exactly at the floor.
raw_ok="$test_root/raw-ok.txt"
cat >"$raw_ok" <<'EOF'
BenchmarkGoParseWarmRealDFA/rewrite-1	12345	ns/op	100	B/op	2	allocs/op	500	multi_iters/op	400	multi_tokens/op
EOF
require_multi_iters_metric "rewrite" "$raw_ok" 500 \
  || fail "complete multi_iters/op (500) rejected"
pass 'complete multi_iters/op admitted'

# --- Synthetic admission rows through verify_go_workload_floor ---------------
# Columns: sequence fixture cycle position backend sample ns_op B_op
#   allocs_op MB_s max_stacks peak_depth tokens_op multi_iters_op
#   multi_tokens_op nodes_op arena_B_op normalization_runs_op
#   forest_fast_path constructed_final max_rss_kb
write_samples() {
  local multi_iters="$1"
  printf 'sequence\tfixture\tcycle\tposition\tbackend\tsample\tns_op\tB_op\tallocs_op\tMB_s\tmax_stacks\tpeak_depth\ttokens_op\tmulti_iters_op\tmulti_tokens_op\tnodes_op\tarena_B_op\tnormalization_runs_op\tforest_fast_path\tconstructed_final\tmax_rss_kb\n' \
    >"$OUT_DIR/samples.tsv"
  printf '1\trewrite\t1\t1\tgo\t1\t12345\t100\t2\t10\t8\t3\t900\t%s\t400\t50\t600\t0\t0\t0\t1000\n' "$multi_iters" \
    >>"$OUT_DIR/samples.tsv"
}

write_samples 500
verify_go_workload_floor "rewrite" \
  || fail "complete synthetic admission row (500/400) rejected"
pass 'complete synthetic admission row admitted'

write_samples NA
err="$test_root/row-absent.err"
if (verify_go_workload_floor "rewrite") 2>"$err"; then
  fail "synthetic row with absent multi_iters_op (NA) was admitted"
fi
assert_contains "multi_iters" "$err"
pass 'synthetic row with absent multi_iters_op rejected'

write_samples 499
err="$test_root/row-low.err"
if (verify_go_workload_floor "rewrite") 2>"$err"; then
  fail "synthetic row with insufficient multi_iters_op (499) was admitted"
fi
pass 'synthetic row with insufficient multi_iters_op rejected'

# --- Scripted-stub runs of the driver's main ----------------------------------
# Stub git/go/docker (plus lscpu/taskset existence stubs) and a fake test
# binary on a temporary PATH inside the test temp folder. The real fixture
# assets and tools (gzip, sha256sum, stat, realpath, awk) are used unchanged
# so main reaches the real preflight checks.
main_bin="$test_root/main-bin"
mkdir -p "$main_bin"
main_fake_bin="$test_root/main-fake.test"
cat >"$main_fake_bin" <<'EOF'
#!/usr/bin/env bash
if [[ "$*" == *"-test.list"* ]]; then
  if [[ "$*" == *"BenchmarkGoParseWarmRealDFA"* ]]; then
    [[ "${FAKE_BENCH_PRESENT:-1}" == "1" ]] && echo "BenchmarkGoParseWarmRealDFA"
    exit 0
  fi
  if [[ "$*" == *"TestGoFullParseBenchmarkFixturesParseClean"* ]]; then
    [[ "${FAKE_PREFLIGHT_PRESENT:-1}" == "1" ]] && echo "TestGoFullParseBenchmarkFixturesParseClean"
    exit 0
  fi
fi
if [[ "$*" == *"-test.bench"* ]]; then
  if [[ "${FAKE_PROBE_WITH_MULTI_ITERS:-0}" == "1" ]]; then
    printf 'BenchmarkGoParseWarmRealDFA/rewrite-1\t12345\tns/op\t100\tB/op\t2\tallocs/op\t8\tmax_stacks\t500\tmulti_iters/op\t400\tmulti_tokens/op\n'
  else
    printf 'BenchmarkGoParseWarmRealDFA/rewrite-1\t12345\tns/op\t100\tB/op\t2\tallocs/op\t8\tmax_stacks\t400\tmulti_tokens/op\n'
  fi
  exit 0
fi
echo "preflight ran"
exit "${FAKE_PREFLIGHT_EXIT:-0}"
EOF
chmod +x "$main_fake_bin"

cat >"$main_bin/go" <<'EOF'
#!/usr/bin/env bash
printf 'go args=%s cwd=%s\n' "$*" "$PWD" >>"${STUB_LOG:-/dev/null}"
if [[ "${1:-}" == "version" ]]; then
  if [[ "${2:-}" == "-m" && -n "${FAKE_GO_VERSION_M_EXIT:-}" ]]; then
    echo "stub go version -m failure" >&2
    exit "$FAKE_GO_VERSION_M_EXIT"
  fi
  echo "go version stub"
  exit 0
fi
out=""
prev=""
for arg in "$@"; do
  if [[ "$prev" == "-o" ]]; then
    out="$arg"
  fi
  prev="$arg"
done
if [[ -n "$out" ]]; then
  cp -- "$FAKE_TEST_BINARY" "$out"
  chmod +x "$out"
  exit 0
fi
printf 'stub go: unexpected args: %s\n' "$*" >&2
exit 1
EOF
chmod +x "$main_bin/go"

cat >"$main_bin/git" <<'EOF'
#!/usr/bin/env bash
printf 'git args=%s\n' "$*" >>"${STUB_LOG:-/dev/null}"
case "$*" in
  *status*) exit 0 ;;
  *rev-parse*) echo "0000000000000000000000000000000000000000"; exit 0 ;;
esac
printf 'stub git: unexpected args: %s\n' "$*" >&2
exit 1
EOF
chmod +x "$main_bin/git"

cat >"$main_bin/docker" <<'EOF'
#!/usr/bin/env bash
printf 'docker args=%s\n' "$*" >>"${STUB_LOG:-/dev/null}"
echo "stub docker must not be reached in these early-stop cases" >&2
exit 1
EOF
chmod +x "$main_bin/docker"

for stub_tool in lscpu taskset; do
  cat >"$main_bin/$stub_tool" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
  chmod +x "$main_bin/$stub_tool"
done

# Main with a complete benchmark/preflight listing and a probe row without
# multi_iters/op must exit 2 at the probe, before cgo/static admission.
main_out="$test_root/main-out"
main_err="$test_root/main.err"
main_stub_log="$test_root/main-stub.log"
: >"$main_stub_log"
if env -i PATH="$main_bin:$PATH" HOME="$test_root" TMPDIR="$test_root" STUB_LOG="$main_stub_log" FAKE_TEST_BINARY="$main_fake_bin" FAKE_BENCH_PRESENT=1 FAKE_PREFLIGHT_PRESENT=1 FAKE_PREFLIGHT_EXIT=0 bash "$driver" --out "$main_out" >"$test_root/main.out" 2>"$main_err"; then
  fail "scripted-stub main run succeeded, want exit 2 (publication blocked): $(cat "$main_err")"
else
  main_code=$?
  [[ "$main_code" == "2" ]] || fail "scripted-stub main run exited $main_code, want 2: $(cat "$main_err")"
fi
# Assert the exact missing-metric text: the probe-run-failed message also
# contains "publication blocked" and "multi_iters/op", so those needles
# alone cannot tell the two stop points apart. On failure the helpers
# above print the captured driver stderr (main.err), so e.g. a missing
# host tool is visible in the log.
assert_contains "does not emit multi_iters/op" "$main_err"
assert_contains "test -c -o" "$main_stub_log"
[[ -f "$main_out/preflight/go_multi_iters_probe.txt" ]] || fail "main run did not reach the multi_iters probe: $(cat "$main_err")"
[[ ! -e "$main_out/preflight/cgo_static_deep_admission.txt" ]] || fail "main run created cgo_static_deep_admission.txt before stopping at the probe: $(cat "$main_err")"
for early_file in "$main_out"/preflight/static_*.txt; do
  [[ ! -e "$early_file" ]] || fail "main run created $early_file before stopping at the probe: $(cat "$main_err")"
done
pass 'scripted-stub main stops at the multi_iters probe with exit 2 before cgo/static admission'

# Main whose fake test binary does not list the preflight test must fail at
# that listing check, before the probe.
main2_out="$test_root/main-missing-preflight-out"
main2_err="$test_root/main-missing-preflight.err"
if env -i PATH="$main_bin:$PATH" HOME="$test_root" TMPDIR="$test_root" STUB_LOG="$main_stub_log" FAKE_TEST_BINARY="$main_fake_bin" FAKE_BENCH_PRESENT=1 FAKE_PREFLIGHT_PRESENT=0 FAKE_PREFLIGHT_EXIT=0 bash "$driver" --out "$main2_out" >"$test_root/main-missing-preflight.out" 2>"$main2_err"; then
  fail "scripted-stub main run without preflight listing succeeded"
else
  main2_code=$?
  [[ "$main2_code" == "2" ]] || fail "scripted-stub main run (missing preflight) exited $main2_code, want 2: $(cat "$main2_err")"
fi
assert_contains "TestGoFullParseBenchmarkFixturesParseClean" "$main2_err"
assert_contains "does not contain" "$main2_err"
[[ ! -e "$main2_out/preflight/go_multi_iters_probe.txt" ]] || fail "main run reached the probe despite the missing preflight listing"
[[ ! -e "$main2_out/preflight/cgo_static_deep_admission.txt" ]] || fail "main run created cgo_static_deep_admission.txt despite the missing preflight listing"
pass 'scripted-stub main fails when the fake test binary does not list the preflight test'

# Passing probe: with a fake probe row carrying a sufficient
# multi_iters/op (500, exactly the rewrite floor), the driver must get
# past the probe. The first command after require_multi_iters_metric
# in the driver is the stubbed `go version -m "$GO_BIN"` step, which
# is only reached once the probe has passed, so its presence in the
# stub log proves the driver got past the probe. In this case only,
# the go stub exits 7 for `version -m` (FAKE_GO_VERSION_M_EXIT=7), so
# the run stops there with exit 7, before the Docker cgo/static
# admission step, and cgo_static_deep_admission.txt is not created.
main3_out="$test_root/main-passing-probe-out"
main3_err="$test_root/main-passing-probe.err"
main3_stub_log="$test_root/main-passing-probe-stub.log"
: >"$main3_stub_log"
if env -i PATH="$main_bin:$PATH" HOME="$test_root" TMPDIR="$test_root" STUB_LOG="$main3_stub_log" FAKE_TEST_BINARY="$main_fake_bin" FAKE_BENCH_PRESENT=1 FAKE_PREFLIGHT_PRESENT=1 FAKE_PREFLIGHT_EXIT=0 FAKE_PROBE_WITH_MULTI_ITERS=1 FAKE_GO_VERSION_M_EXIT=7 bash "$driver" --out "$main3_out" >"$test_root/main-passing-probe.out" 2>"$main3_err"; then
  fail "scripted-stub passing-probe main run succeeded, want exit 7 at the stubbed go version -m step: $(cat "$main3_err")"
else
  main3_code=$?
  [[ "$main3_code" == "7" ]] || fail "scripted-stub passing-probe main run exited $main3_code, want 7 at the stubbed go version -m step: $(cat "$main3_err")"
fi
assert_not_contains "does not emit multi_iters/op" "$main3_err"
assert_not_contains "probe run failed" "$main3_err"
assert_contains "go args=version -m" "$main3_stub_log"
[[ ! -e "$main3_out/preflight/cgo_static_deep_admission.txt" ]] || fail "passing-probe main run created cgo_static_deep_admission.txt despite stopping at the stubbed go version -m step: $(cat "$main3_err")"
pass 'scripted-stub main passes the multi_iters probe with a sufficient multi_iters/op row and stops with exit 7 at the stubbed go version -m step before docker and cgo/static admission'

echo "PASS: run_canonical_go_full_parse_test.sh"
