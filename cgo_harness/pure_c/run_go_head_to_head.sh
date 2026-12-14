#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

# Pure-Go synthetic benchmarks live in the bench package, not the root.
GO_PACKAGE="./roottest/bench"
EXPECTED_GO_BENCHMARKS=(
  BenchmarkGoParseFull
  BenchmarkGoParseIncrementalSingleByteEdit
  BenchmarkGoParseIncrementalRandomSingleByteEdit
  BenchmarkGoParseIncrementalNoEdit
)

go_bench_ns() {
  local file="$1" bench="$2"
  awk -v b="$bench" '
    {
      name = $1
      sub(/-[0-9]+$/, "", name)
      if (name == b) {
        for (i = 1; i < NF; i++) {
          if ($(i + 1) == "ns/op") {
            print $i
            exit
          }
        }
      }
    }
  ' "$file"
}

validate_go_bench_output() {
  local file="$1"
  shift
  if [[ ! -s "$file" ]]; then
    echo "missing benchmark output: $file is empty (expected: $*)" >&2
    return 1
  fi
  local bench value
  for bench in "$@"; do
    value="$(go_bench_ns "$file" "$bench")"
    if [[ -z "$value" ]]; then
      echo "missing benchmark row: $bench in $file" >&2
      return 1
    fi
    if ! awk -v v="$value" 'BEGIN { exit !(v + 0 > 0) }'; then
      echo "non-positive benchmark measurement: $bench ns/op=$value in $file" >&2
      return 1
    fi
  done
}

validate_pure_c_bench_output() {
  local file="$1"
  shift
  if [[ ! -s "$file" ]]; then
    echo "missing benchmark output: pure-C output $file is empty (expected: $*)" >&2
    return 1
  fi
  local key value
  for key in "$@"; do
    value="$(awk -F= -v k="$key" '$1 == k { print $2; exit }' "$file")"
    if [[ -z "$value" ]]; then
      echo "missing benchmark row: pure-C $key in $file" >&2
      return 1
    fi
    if ! awk -v v="$value" 'BEGIN { exit !(v + 0 > 0) }'; then
      echo "non-positive benchmark measurement: pure-C $key=$value in $file" >&2
      return 1
    fi
  done
}

main() {
  local func_count="${1:-500}"
  local full_iters="${2:-2000}"
  local inc_iters="${3:-20000}"
  # Install the cleanup trap before either mktemp so a failure creating
  # the second temp file still removes the first one.
  go_out_file=""
  pure_c_out_file=""
  trap 'for out_file in "$go_out_file" "$pure_c_out_file"; do if [[ -n "$out_file" ]]; then rm -f -- "$out_file"; fi; done' EXIT
  go_out_file="$(mktemp "${TMPDIR:-/tmp}/gts-go-head-to-head.XXXXXX")"
  pure_c_out_file="$(mktemp "${TMPDIR:-/tmp}/gts-pure-c-head-to-head.XXXXXX")"

  echo "== gotreesitter (pure Go) =="
  if ! (
    cd "$REPO_ROOT"
    GOT_BENCH_FUNC_COUNT="$func_count" \
      go test "$GO_PACKAGE" -run '^$' \
        -bench '^(BenchmarkGoParseFull|BenchmarkGoParseIncrementalSingleByteEdit|BenchmarkGoParseIncrementalRandomSingleByteEdit|BenchmarkGoParseIncrementalNoEdit)$' \
        -benchmem -count=1
  ) >"$go_out_file"; then
    echo "pure-Go benchmark command failed (package $GO_PACKAGE, func_count=$func_count)" >&2
    cat -- "$go_out_file" >&2
    exit 1
  fi
  if ! validate_go_bench_output "$go_out_file" "${EXPECTED_GO_BENCHMARKS[@]}"; then
    cat -- "$go_out_file" >&2
    exit 1
  fi
  cat "$go_out_file"

  echo
  echo "== tree-sitter C runtime (pure C, no cgo) =="
  # Capture the pure-C exit code so a failure exits with it, not 1.
  pure_c_status=0
  "$SCRIPT_DIR/run_go_benchmark.sh" "$func_count" "$full_iters" "$inc_iters" >"$pure_c_out_file" || pure_c_status=$?
  if [[ "$pure_c_status" -ne 0 ]]; then
    echo "pure-C benchmark command failed (func_count=$func_count)" >&2
    cat -- "$pure_c_out_file" >&2
    exit "$pure_c_status"
  fi
  if ! validate_pure_c_bench_output "$pure_c_out_file" \
      "pure_c_full_ns_op" \
      "pure_c_inc_edit_ns_op" \
      "pure_c_inc_edit_random_ns_op" \
      "pure_c_inc_noedit_ns_op"; then
    cat -- "$pure_c_out_file" >&2
    exit 1
  fi
  cat "$pure_c_out_file"
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  main "$@"
fi
