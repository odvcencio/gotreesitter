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
  grep -F -- "$1" "$2" >/dev/null || fail "missing '$1' in $2"
}
assert_not_contains() {
  if grep -F -- "$1" "$2" >/dev/null; then
    fail "unexpected '$1' in $2"
  fi
}

# --- Static admission surface (also the pre-fix failure tripwire) -----------
[[ -f "$driver" ]] || fail "driver missing: $driver"
assert_contains 'GO_PACKAGE="./roottest/bench"' "$driver"
assert_contains 'go test -c -o "$GO_BIN" "$GO_PACKAGE"' "$driver"
assert_not_contains 'go test -c -o "$GO_BIN" .' "$driver"
assert_contains 'go test $GO_PACKAGE -run' "$driver"
# Docker preflight must target the same package variable, not the root.
grep -F 'go test' "$driver" | grep -F './roottest/bench' >/dev/null \
  || grep -F '$GO_PACKAGE' "$driver" >/dev/null \
  || fail "Docker preflight does not use ./roottest/bench"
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

echo "PASS: run_canonical_go_full_parse_test.sh"
