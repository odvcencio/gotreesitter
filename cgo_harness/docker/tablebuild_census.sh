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
# With --strict the run fails unless every row is equal or both-reject and a
# row was written for every grammar; --self-test checks that logic offline.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
LOCK_FILE="$REPO_ROOT/grammars/languages.lock"
OUT="$REPO_ROOT/harness_out/tablebuild_census"
TIMEOUT=1800
STRICT=0
SELF_TEST=0
GRAMMARS=()

usage() {
  cat <<'EOF'
Usage: tablebuild_census.sh [--out DIR] [--timeout SECONDS] [--strict] [--self-test] [grammar...]

  --out DIR        output folder (default: <repo>/harness_out/tablebuild_census)
  --timeout SECS   per-grammar, per-step timeout in seconds (default: 1800)
  --strict         exit 1 unless every row is equal or both-reject and a row
                   was written for every grammar requested
  --self-test      check the --strict logic on synthetic census files
  grammar...       grammars to census, in order (default: every name in
                   grammars/languages.lock)
EOF
}

# strict_check <census.tsv> <expected rows>: succeed only when the census
# holds at least that many rows and every row is equal or both-reject.
# Offending rows are printed.
strict_check() {
  local tsv="$1" expected="$2"
  if [[ ! -f "$tsv" ]]; then
    echo "strict census: no census file at $tsv" >&2
    return 1
  fi
  local total bad
  total="$(awk 'END { print NR+0 }' "$tsv")"
  bad="$(awk -F '\t' '$2 != "equal" && $2 != "both-reject"' "$tsv")"
  if [[ -n "$bad" ]]; then
    echo "strict census: rows that are neither equal nor both-reject:" >&2
    printf '%s\n' "$bad"
  fi
  if [[ "$total" -lt "$expected" ]]; then
    echo "strict census: $total row(s) written for $expected grammar(s)" >&2
  fi
  [[ -z "$bad" && "$total" -ge "$expected" && "$total" -gt 0 ]]
}

# run_self_test: exercise strict_check on synthetic census files in a temp
# folder (no Docker, no network). Print one ok/FAIL line per case and return
# non-zero if any case has the wrong outcome.
run_self_test() {
  local d fails=0
  d="$(mktemp -d)"
  expect() { # description, expected exit, census.tsv, expected rows
    local desc="$1" want="$2" tsv="$3" expected="$4" got
    if strict_check "$tsv" "$expected" >/dev/null 2>&1; then got=0; else got=1; fi
    if [[ "$got" -eq "$want" ]]; then
      echo "ok   self-test: $desc"
    else
      echo "FAIL self-test: $desc (exit $got, want $want)"
      fails=1
    fi
  }
  printf 'json\tequal\t3\t3\t\n' >"$d/all-equal.tsv"
  printf 'go\tequal\t3\t3\t\n' >>"$d/all-equal.tsv"
  printf 'json\tequal\t3\t3\t\n' >"$d/differs.tsv"
  printf 'go\tdiffers\t3\t4\t\n' >>"$d/differs.tsv"
  printf 'json\tequal\t3\t3\t\n' >"$d/crashed.tsv"
  printf 'go\tcensus-crashed\t0\t0\texit=1\n' >>"$d/crashed.tsv"
  printf 'json\tequal\t3\t3\t\n' >"$d/missing.tsv"
  printf 'json\tequal\t3\t3\t\n' >"$d/both-reject.tsv"
  printf 'wat\tboth-reject\t0\t0\t\n' >>"$d/both-reject.tsv"
  : >"$d/empty.tsv"
  expect "all equal passes" 0 "$d/all-equal.tsv" 2
  expect "one differs fails" 1 "$d/differs.tsv" 2
  expect "one census-crashed fails" 1 "$d/crashed.tsv" 2
  expect "a missing row fails" 1 "$d/missing.tsv" 2
  expect "both-reject passes" 0 "$d/both-reject.tsv" 2
  expect "empty file fails" 1 "$d/empty.tsv" 1
  rm -rf "$d"
  [[ "$fails" -eq 0 ]]
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT="$2"; shift 2 ;;
    --out=*) OUT="${1#--out=}"; shift ;;
    --timeout) TIMEOUT="$2"; shift 2 ;;
    --timeout=*) TIMEOUT="${1#--timeout=}"; shift ;;
    --strict) STRICT=1; shift ;;
    --self-test) SELF_TEST=1; shift ;;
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

if [[ "$SELF_TEST" -eq 1 ]]; then
  if run_self_test; then
    exit 0
  fi
  exit 1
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

if [[ "$STRICT" -eq 1 ]]; then
  if ! strict_check "$CENSUS_TSV" "${#GRAMMARS[@]}"; then
    exit 1
  fi
elif [[ "$total" -eq 0 ]]; then
  exit 1
fi
exit 0
