#!/usr/bin/env bash
set -uo pipefail

# Run inside the locked C-oracle Docker image. Each fixture gets one process.
#
# GTS_CLIFF_LANGUAGES names the fixtures to run, separated by spaces. It keeps
# its old name, but it holds fixture names: several fixtures can share a
# grammar. Without it, the script runs every fixture in the table in
# cgo_harness/cliff_fixture_table_test.go.
#
# GTS_CLIFF_REVISION, GTS_CLIFF_EVENT, and GTS_CLIFF_ON_DEFAULT_BRANCH, when
# set, go into every report row.
#
# Two files in harness_out/cliffs tell the workflow whether the run is whole:
#   expected.txt          the fixtures this run measures, one per line
#   fixture-table.FAILED  the output of TestCliffFixtureTable, only when it failed
# A third file, summary.md, is for people: a table that puts gotreesitter next to
# the CGo binding and plain C for each fixture.
#
# Use --self-test to verify that zero-match, skipped (including child subtests),
# and failing go test outputs fail closed.

check_test_output() {
  local test_name=$1
  local output=$2
  if grep -Fq "testing: warning: no tests to run" <<< "$output"; then
    echo "${test_name}: matched no tests (fail-closed)" >&2
    return 1
  fi
  if grep -Eq '^[[:space:]]*--- SKIP:' <<< "$output"; then
    echo "${test_name}: test or subtest was skipped (fail-closed)" >&2
    return 1
  fi
  if grep -Eq '^[[:space:]]*--- FAIL:' <<< "$output"; then
    echo "${test_name}: test or subtest failed (fail-closed)" >&2
    return 1
  fi
  if ! grep -Eq "^--- PASS: ${test_name} " <<< "$output"; then
    echo "${test_name}: missing '--- PASS: ${test_name}' line (fail-closed)" >&2
    return 1
  fi
  if [[ "$test_name" == "TestCliffFixtureTable" ]]; then
    if ! grep -Eq '^[[:space:]]+--- PASS: TestCliffFixtureTable/' <<< "$output"; then
      echo "${test_name}: no passing fixture subtests recorded (fail-closed)" >&2
      return 1
    fi
  fi
  return 0
}

check_fixture_table_covers() {
  local table_output=$1
  shift
  local fixture
  for fixture in "$@"; do
    if ! grep -Eq "^[[:space:]]+--- PASS: TestCliffFixtureTable/${fixture} " <<< "$table_output"; then
      echo "TestCliffFixtureTable: missing passing subtest for fixture ${fixture} (fail-closed)" >&2
      return 1
    fi
  done
  return 0
}

if [[ "${1:-}" == "--self-test" ]]; then
  fails=0
  expect() {
    local desc=$1 want=$2 test_name=$3 output=$4
    if check_test_output "$test_name" "$output" >/dev/null 2>&1; then got=0; else got=1; fi
    if [[ "$got" == "$want" ]]; then
      echo "ok   self-test: ${desc}"
    else
      echo "FAIL self-test: ${desc} (exit ${got}, want ${want})" >&2
      fails=1
    fi
  }
  expect "passing fixture table with child subtest is accepted" 0 TestCliffFixtureTable $'=== RUN   TestCliffFixtureTable\n=== RUN   TestCliffFixtureTable/json_sample\n--- PASS: TestCliffFixtureTable (0.02s)\n    --- PASS: TestCliffFixtureTable/json_sample (0.00s)\nPASS'
  expect "passing fixture table with skipped child subtest fails closed" 1 TestCliffFixtureTable $'=== RUN   TestCliffFixtureTable\n=== RUN   TestCliffFixtureTable/json_sample\n--- PASS: TestCliffFixtureTable (0.02s)\n    --- SKIP: TestCliffFixtureTable/json_sample (0.00s)\nPASS'
  expect "passing fixture table with zero child subtests fails closed" 1 TestCliffFixtureTable $'=== RUN   TestCliffFixtureTable\n--- PASS: TestCliffFixtureTable (0.02s)\nPASS'
  expect "zero-match output fails closed" 1 TestCliffFixtureTable $'testing: warning: no tests to run\nPASS'
  expect "skipped top-level test fails closed" 1 TestCliffFixtureNames $'=== RUN   TestCliffFixtureNames\n--- SKIP: TestCliffFixtureNames (0.00s)\nPASS'
  expect "failing test output fails closed" 1 TestCliffReport $'=== RUN   TestCliffReport\n--- FAIL: TestCliffReport (0.10s)\nFAIL'
  expect "missing PASS line fails closed" 1 TestCliffReport $'=== RUN   TestCliffReport\nPASS'
  if check_fixture_table_covers $'--- PASS: TestCliffFixtureTable (0.02s)\n    --- PASS: TestCliffFixtureTable/json_sample (0.00s)' json_sample >/dev/null 2>&1; then
    echo "ok   self-test: per-fixture pass check accepts covered fixture"
  else
    echo "FAIL self-test: per-fixture pass check rejected covered fixture" >&2
    fails=1
  fi
  if ! check_fixture_table_covers $'--- PASS: TestCliffFixtureTable (0.02s)\n    --- PASS: TestCliffFixtureTable/json_sample (0.00s)' json_sample python >/dev/null 2>&1; then
    echo "ok   self-test: per-fixture pass check rejects missing fixture"
  else
    echo "FAIL self-test: per-fixture pass check accepted missing fixture" >&2
    fails=1
  fi
  exit "$fails"
fi

cd /workspace || exit 1
mkdir -p harness_out/cliffs
# Each file describes one run, so drop the last run's copies.
rm -f harness_out/cliffs/expected.txt harness_out/cliffs/fixture-table.FAILED harness_out/cliffs/summary.md
failures=0
# TestCliffFixtureTable checks every fixture against its three manifests in
# about 0.02 s. A failure does not stop the measurement. It leaves a marker, and
# the workflow fails a nightly that has one.
table=$(cd cgo_harness && GOWORK=off \
  go test -tags treesitter_c_parity -run '^TestCliffFixtureTable$' -count=1 -timeout 30m -v 2>&1)
table_status=$?
table_ok=0
if [[ "$table_status" -eq 0 ]] && check_test_output TestCliffFixtureTable "$table"; then
  table_ok=1
else
  echo "TestCliffFixtureTable failed:" >&2
  printf '%s\n' "$table" | tee harness_out/cliffs/fixture-table.FAILED >&2
  failures=1
fi
if [[ -n "${GTS_CLIFF_LANGUAGES:-}" ]]; then
  read -r -a fixtures <<< "$GTS_CLIFF_LANGUAGES"
else
  # The test table is the only list of fixtures, so ask the test for it.
  listing=$(cd cgo_harness && GOWORK=off GTS_CLIFF_LIST=1 \
    go test -tags treesitter_c_parity -run '^TestCliffFixtureNames$' -count=1 -timeout 30m -v 2>&1)
  listing_status=$?
  if [[ "$listing_status" -ne 0 ]] || ! check_test_output TestCliffFixtureNames "$listing"; then
    echo "cannot list the cliff fixtures:" >&2
    printf '%s\n' "$listing" >&2
    exit 1
  fi
  mapfile -t fixtures < <(sed -n 's/^CLIFF_FIXTURE //p' <<< "$listing")
fi
if [[ ${#fixtures[@]} -eq 0 ]]; then
  echo "no cliff fixtures to run" >&2
  exit 1
fi
if [[ "$table_ok" -eq 1 ]]; then
  if check_fixture_table_covers "$table" "${fixtures[@]}"; then
    echo "TestCliffFixtureTable passed."
  else
    printf '%s\n' "$table" | tee harness_out/cliffs/fixture-table.FAILED >&2
    failures=1
  fi
fi
# The workflow compares this list with the report files. Each fixture removes
# its old report first, so one that fails before it writes a report shows as
# missing.
printf '%s\n' "${fixtures[@]}" > harness_out/cliffs/expected.txt
for fixture in "${fixtures[@]}"; do
  rm -f "harness_out/cliffs/$fixture.json"
  report_out=$(
    cd cgo_harness || exit 1
    GOWORK=off GOMAXPROCS=1 \
      GTS_CLIFF_LANGUAGE="$fixture" \
      GTS_CLIFF_REPORT_PATH="/workspace/harness_out/cliffs/$fixture.json" \
      go test -tags treesitter_c_parity -run '^TestCliffReport$' -count=1 -timeout 30m -v 2>&1
  )
  report_status=$?
  printf '%s\n' "$report_out"
  if [[ "$report_status" -ne 0 ]] || ! check_test_output TestCliffReport "$report_out"; then
    failures=1
  fi
  if [[ ! -s "harness_out/cliffs/$fixture.json" ]]; then
    echo "missing cliff report: $fixture" >&2
    failures=1
  fi
done
summary_out=$(cd cgo_harness && GOWORK=off GTS_CLIFF_SUMMARY_DIR=/workspace/harness_out/cliffs \
  go test -tags treesitter_c_parity -run '^TestCliffSummary$' -count=1 -timeout 30m -v 2>&1)
summary_status=$?
if [[ "$summary_status" -eq 0 ]] && check_test_output TestCliffSummary "$summary_out"; then
  cat harness_out/cliffs/summary.md
else
  echo "cannot summarize the cliff reports:" >&2
  printf '%s\n' "$summary_out" >&2
  failures=1
fi
exit "$failures"
