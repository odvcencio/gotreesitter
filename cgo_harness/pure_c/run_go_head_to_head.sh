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

main() {
  local func_count="${1:-500}"
  local full_iters="${2:-2000}"
  local inc_iters="${3:-20000}"
  go_out_file="$(mktemp "${TMPDIR:-/tmp}/gts-go-head-to-head.XXXXXX")"
  trap 'rm -f -- "$go_out_file"' EXIT

  echo "== gotreesitter (pure Go) =="
  if ! (
    cd "$REPO_ROOT"
    GOT_BENCH_FUNC_COUNT="$func_count" \
      go test "$GO_PACKAGE" -run '^$' \
        -bench '^(BenchmarkGoParseFull|BenchmarkGoParseIncrementalSingleByteEdit|BenchmarkGoParseIncrementalRandomSingleByteEdit|BenchmarkGoParseIncrementalNoEdit)$' \
        -benchmem -count=1
  ) >"$go_out_file"; then
    echo "pure-Go benchmark command failed (package $GO_PACKAGE, func_count=$func_count)" >&2
    exit 1
  fi
  validate_go_bench_output "$go_out_file" "${EXPECTED_GO_BENCHMARKS[@]}"
  cat "$go_out_file"

  echo
  echo "== tree-sitter C runtime (pure C, no cgo) =="
  "$SCRIPT_DIR/run_go_benchmark.sh" "$func_count" "$full_iters" "$inc_iters"
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  main "$@"
fi
