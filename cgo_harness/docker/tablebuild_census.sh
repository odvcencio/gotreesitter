#!/usr/bin/env bash
set -euo pipefail

# Census, for every grammar in a run, whether internal/tablebuild builds
# exactly the tables that the pinned generator (tree-sitter CLI 0.27.1)
# writes to parser.c: sections L4 and L5, and the lex functions behind them.
# TestCensus in internal/tablebuild/census_test.go does the comparing, one
# grammar per invocation; this script builds the reference set, runs the
# test, and collects one tab-separated row per grammar in census.tsv:
#
#   <name>  <result>  <port records>  <reference records>  <detail>
#
# with result one of equal, differs, lex-differs, build-error,
# reference-error, census-crashed, both-reject or port-accepts (the last
# two when the pinned generator rejects the grammar and TestCensusPortOnly
# runs the port alone on the pinned grammar.json). References are built
# with --min-abi 14, so an ABI 13 (or lower) pinned parser.c is regenerated
# at ABI 14 on both sides. The reference set of a grammar is
# deleted after its row, unless CENSUS_KEEP=1. census.tsv is rewritten by
# each run. Run it inside the parity container:
#
#   bash cgo_harness/docker/run_parity_in_docker.sh --wall-timeout 12h -- "cd /workspace && bash cgo_harness/docker/tablebuild_census.sh"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
LOCK_FILE="$REPO_ROOT/grammars/languages.lock"
OUT="$REPO_ROOT/harness_out/tablebuild_census"
TIMEOUT=1800
GRAMMARS=()

usage() {
  cat <<'EOF'
Usage: tablebuild_census.sh [--out DIR] [--timeout SECONDS] [grammar...]

  --out DIR        output folder (default: <repo>/harness_out/tablebuild_census)
  --timeout SECS   per-grammar, per-step timeout in seconds (default: 1800)
  grammar...       grammars to census, in order (default: every name in
                   grammars/languages.lock)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT="$2"; shift 2 ;;
    --out=*) OUT="${1#--out=}"; shift ;;
    --timeout) TIMEOUT="$2"; shift 2 ;;
    --timeout=*) TIMEOUT="${1#--timeout=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    --) shift; while [[ $# -gt 0 ]]; do GRAMMARS+=("$1"); shift; done ;;
    -*) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
    *) GRAMMARS+=("$1"); shift ;;
  esac
done
case "$TIMEOUT" in
  *[!0-9]*|"") echo "bad --timeout: $TIMEOUT" >&2; exit 2 ;;
esac
if [[ "$OUT" != /* ]]; then
  OUT="$PWD/$OUT"
fi

if [[ ${#GRAMMARS[@]} -eq 0 ]]; then
  if [[ ! -f "$LOCK_FILE" ]]; then
    echo "no lock file at $LOCK_FILE" >&2
    exit 1
  fi
  while IFS= read -r name; do
    [[ -n "$name" ]] && GRAMMARS+=("$name")
  done < <(awk 'NF && $1 !~ /^#/ { print $1 }' "$LOCK_FILE")
fi

mkdir -p "$OUT/bin" "$OUT/logs" "$OUT/ref"
CENSUS_TSV="$OUT/census.tsv"
: >"$CENSUS_TSV"

# -buildvcs=false: the container's git rejects the bind-mounted checkout.
(cd "$REPO_ROOT" && go build -buildvcs=false -o "$OUT/bin/ts2go" ./cmd/ts2go)
export TABLEBUILD_TS2GO="$OUT/bin/ts2go"

append_row() {
  printf '%s\t%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" "$5" >>"$CENSUS_TSV"
}

count_rows() {
  awk -F '\t' -v n="$1" '$1 == n { c++ } END { print c+0 }' "$CENSUS_TSV"
}

cleanup_ref() {
  if [[ "${CENSUS_KEEP:-}" != "1" ]]; then
    rm -rf "$OUT/ref/$1"
  fi
}

if [[ ${#GRAMMARS[@]} -gt 0 ]]; then
  for name in "${GRAMMARS[@]}"; do
    ref_log="$OUT/logs/$name.reference.log"
    ref_status=0
    timeout "$TIMEOUT" bash "$REPO_ROOT/cgo_harness/docker/tablebuild_reference.sh" "$name" --out "$OUT/ref" --min-abi 14 >"$ref_log" 2>&1 || ref_status=$?
    if [[ -f "$OUT/ref/$name/generator-error.txt" ]]; then
      before="$(count_rows "$name")"
      status=0
      (cd "$REPO_ROOT" && timeout "$TIMEOUT" env TABLEBUILD_REF="$OUT/ref" TABLEBUILD_CENSUS_GRAMMARS="$name" TABLEBUILD_CENSUS_OUT="$CENSUS_TSV" go test ./internal/tablebuild -run '^TestCensusPortOnly$' -count=1 -timeout "${TIMEOUT}s") >"$OUT/logs/$name.portonly.log" 2>&1 || status=$?
      if [[ "$(count_rows "$name")" -le "$before" ]]; then
        append_row "$name" census-crashed 0 0 "exit=$status"
      fi
      cleanup_ref "$name"
      continue
    fi
    if [[ "$ref_status" -ne 0 ]]; then
      last="$(tail -n 1 "$ref_log" 2>/dev/null | tr '\t\r' '  ' || true)"
      append_row "$name" reference-error 0 0 "$last"
      cleanup_ref "$name"
      continue
    fi

    before="$(count_rows "$name")"
    status=0
    (cd "$REPO_ROOT" && timeout "$TIMEOUT" env TABLEBUILD_REF="$OUT/ref" TABLEBUILD_CENSUS_GRAMMARS="$name" TABLEBUILD_CENSUS_OUT="$CENSUS_TSV" go test ./internal/tablebuild -run '^TestCensus$' -count=1 -timeout "${TIMEOUT}s") >"$OUT/logs/$name.log" 2>&1 || status=$?
    if [[ "$(count_rows "$name")" -le "$before" ]]; then
      append_row "$name" census-crashed 0 0 "exit=$status"
    fi
    cleanup_ref "$name"
  done
fi

total="$(awk 'END { print NR+0 }' "$CENSUS_TSV")"
for result in equal differs lex-differs build-error reference-error census-crashed both-reject port-accepts; do
  count="$(awk -F '\t' -v r="$result" '$2 == r { c++ } END { print c+0 }' "$CENSUS_TSV")"
  printf '%s\t%s\n' "$result" "$count"
done
echo "census.tsv: $CENSUS_TSV"

if [[ "$total" -eq 0 ]]; then
  exit 1
fi
exit 0
