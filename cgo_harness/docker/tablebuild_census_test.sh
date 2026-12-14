#!/usr/bin/env bash
# Regression tests for tablebuild_census.sh / tablebuild_reference.sh
# (A11-01 confined cleanup, A11-12 rejection vs infrastructure failure).
# Everything external is stubbed: a fake `go` (build + test), a fake
# `timeout` that diverts the reference builder to a stub, a fake `git`
# and a fake tree-sitter CLI for direct tablebuild_reference.sh runs.
# No Docker, no network, no real grammar fetches.
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
CENSUS="$SCRIPT_DIR/tablebuild_census.sh"
REFERENCE="$SCRIPT_DIR/tablebuild_reference.sh"
REAL_BASH="$(command -v bash)"
REAL_TIMEOUT="$(command -v timeout)"
export REAL_TIMEOUT

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
STUB_BIN="$TMP/stub-bin"
CLI_ROOT="$TMP/cli-root"
mkdir -p "$STUB_BIN" "$CLI_ROOT/0.27.1/bin"
STUB_LOG="$TMP/stub.log"
: >"$STUB_LOG"
export STUB_BIN STUB_LOG
JSON_COMMIT="$(awk '$1 == "json" { print $3; exit }' "$REPO_ROOT/grammars/languages.lock")"

fails=0
ok() { printf 'ok   %s\n' "$1"; }
fail() {
  printf 'FAIL %s\n' "$1"
  fails=1
}
expect_eq() { # desc want got
  if [[ "$2" == "$3" ]]; then ok "$1"; else fail "$1 (got '$3', want '$2')"; fi
}
expect_file() { # desc path
  if [[ -f "$2" ]]; then ok "$1"; else fail "$1 (missing file: $2)"; fi
}
expect_no_file() { # desc path
  if [[ -e "$2" ]]; then fail "$1 (unexpected file: $2)"; else ok "$1"; fi
}
expect_contains() { # desc needle file
  if grep -Fq -- "$2" "$3" 2>/dev/null; then ok "$1"; else fail "$1 ('$2' not in $3)"; fi
}
expect_not_contains() { # desc needle file
  if grep -Fq -- "$2" "$3" 2>/dev/null; then fail "$1 ('$2' unexpectedly in $3)"; else ok "$1"; fi
}
row_field() { # file column
  local file="$1"
  local col="$2"
  awk -F '\t' -v n="$col" 'NR == 1 { print $n }' "$file" 2>/dev/null
}
row_count() {
  if [[ -f "$1" ]]; then awk 'END { print NR+0 }' "$1"; else echo -1; fi
}

# ---- stubs ---------------------------------------------------------------

{
  printf '#!%s\n' "$REAL_BASH"
  cat <<'EOF'
printf 'go %s\n' "$*" >>"$STUB_LOG"
case "${1:-}" in
  build)
    out=""
    prev=""
    for a in "$@"; do
      if [[ "$prev" == "-o" ]]; then out="$a"; fi
      prev="$a"
    done
    if [[ -n "${STUB_GO_BUILD_FAIL:-}" ]]; then
      echo "stub go build forced failure" >&2
      exit 1
    fi
    [[ -n "$out" ]] || exit 1
    mkdir -p "$(dirname "$out")"
    printf 'stub ts2go\n' >"$out"
    chmod +x "$out"
    exit 0
    ;;
  test)
    printf 'go-test ref=%s grammars=%s out=%s args=%s\n' "${TABLEBUILD_REF:-}" "${TABLEBUILD_CENSUS_GRAMMARS:-}" "${TABLEBUILD_CENSUS_OUT:-}" "$*" >>"$STUB_LOG"
    mode="${STUB_GO_TEST_MODE:-equal}"
    name="${TABLEBUILD_CENSUS_GRAMMARS:-}"
    out="${TABLEBUILD_CENSUS_OUT:-}"
    result="equal"
    case "$mode" in
      equal) ;;
      both-reject) result="both-reject" ;;
      both-reject-bad-counts)
        printf '%s\tboth-reject\t3\t3\tport | generator\n' "$name" >>"$out"
        exit 0
        ;;
      wrong-name) name="wat" ;;
      invalid-result) result="bogus" ;;
      duplicate)
        printf '%s\tequal\t3\t3\t\n' "$name" >>"$out"
        printf '%s\tequal\t3\t3\t\n' "$name" >>"$out"
        exit 0
        ;;
      missing) exit 0 ;;
      nonzero-after-row)
        printf '%s\tequal\t3\t3\t\n' "$name" >>"$out"
        exit 1
        ;;
      empty-result)
        printf '%s\t\tequal\t3\t3\n' "$name" >>"$out"
        exit 0
        ;;
      truncated-row)
        printf '%s\tequal\t3\t3\n' "$name" >>"$out"
        exit 0
        ;;
      extra-column)
        printf '%s\tequal\t3\t3\t\textra\n' "$name" >>"$out"
        exit 0
        ;;
      lex-differs)
        result="lex-differs"
        ;;
      lex-differs-nonzero)
        printf '%s\tlex-differs\t3\t3\tstale detail\n' "$name" >>"$out"
        exit 1
        ;;
      build-error)
        printf '%s\tbuild-error\t0\t0\tbuild: size limit\n' "$name" >>"$out"
        exit 0
        ;;
      equal-zero)
        printf '%s\tequal\t0\t0\t\n' "$name" >>"$out"
        exit 0
        ;;
      equal-overflow-mismatch)
        printf '%s\tequal\t1\t18446744073709551617\t\n' "$name" >>"$out"
        exit 0
        ;;
      both-reject-overflow)
        printf '%s\tboth-reject\t18446744073709551616\t0\tport | generator\n' "$name" >>"$out"
        exit 0
        ;;
      *) echo "stub go: unknown mode $mode" >&2; exit 2 ;;
    esac
    if [[ "$result" == "both-reject" ]]; then
      printf '%s\t%s\t0\t0\t\n' "$name" "$result" >>"$out"
    else
      printf '%s\t%s\t3\t3\t\n' "$name" "$result" >>"$out"
    fi
    exit 0
    ;;
  *) echo "stub go: unexpected args: $*" >&2; exit 2 ;;
esac
EOF
} >"$STUB_BIN/go"

{
  printf '#!%s\n' "$REAL_BASH"
  cat <<'EOF'
for a in "$@"; do
  case "$a" in
    *tablebuild_reference.sh*) exec "$STUB_BIN/reference-stub" "$@" ;;
  esac
done
exec "$REAL_TIMEOUT" "$@"
EOF
} >"$STUB_BIN/timeout"

{
  printf '#!%s\n' "$REAL_BASH"
  cat <<'EOF'
printf 'reference %s\n' "$*" >>"$STUB_LOG"
while [[ $# -gt 0 && "$1" != *tablebuild_reference.sh ]]; do shift; done
shift
name="${1:-}"
out=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) out="$2"; shift 2 ;;
    --out=*) out="${1#--out=}"; shift ;;
    *) shift ;;
  esac
done
mode="${STUB_REF_MODE:-ok}"
dest="$out/$name"
write_manifest() {
  {
    printf 'grammar %s\n' "$name"
    printf 'abi 14\n'
    if [[ -f "$dest/generator-error.txt" ]]; then
      printf 'generator-error %s\n' "$(cat "$dest/generator-error.txt")"
    fi
  } >"$dest/MANIFEST"
}
case "$mode" in
  ok)
    mkdir -p "$dest/src"
    printf '{}\n' >"$dest/src/grammar.json"
    printf '{}\n' >"$dest/src/node-types.json"
    printf 'stub parser\n' >"$dest/parser.c"
    write_manifest
    exit 0
    ;;
  reject)
    mkdir -p "$dest/src"
    printf '{}\n' >"$dest/src/grammar.json"
    printf 'Error: Error when generating parser (stub rejection)\n' >"$dest/generator-error.txt"
    write_manifest
    exit 0
    ;;
  stale-marker-fail)
    mkdir -p "$dest"
    printf 'stale marker\n' >"$dest/generator-error.txt"
    echo "stub reference fetch failed" >&2
    exit 1
    ;;
  signal)
    mkdir -p "$dest"
    printf 'stale marker\n' >"$dest/generator-error.txt"
    kill -SEGV $$
    exit 139
    ;;
  fail)
    echo "stub reference fetch failed" >&2
    exit 1
    ;;
  *) echo "stub reference: unknown mode $mode" >&2; exit 2 ;;
esac
EOF
} >"$STUB_BIN/reference-stub"

{
  printf '#!%s\n' "$REAL_BASH"
  cat <<'EOF'
if [[ "${1:-}" == "init" ]]; then
  last=""
  for a in "$@"; do last="$a"; done
  mkdir -p "$last"
  exit 0
fi
repo="$2"
shift 2
case "${1:-}" in
  remote) exit 0 ;;
  fetch)
    if [[ "${STUB_GIT_MODE:-ok}" == "fail" ]]; then
      echo "stub git fetch failed" >&2
      exit 1
    fi
    mkdir -p "$repo/src"
    printf '{}\n' >"$repo/src/grammar.json"
    printf '{}\n' >"$repo/src/node-types.json"
    printf '#define LANGUAGE_VERSION 14\n' >"$repo/src/parser.c"
    exit 0
    ;;
  checkout) exit 0 ;;
  rev-parse) printf '%s\n' "${STUB_COMMIT:-}"; exit 0 ;;
  *) echo "stub git: unexpected args: $*" >&2; exit 2 ;;
esac
EOF
} >"$STUB_BIN/git"

{
  printf '#!%s\n' "$REAL_BASH"
  cat <<'EOF'
exit 0
EOF
} >"$STUB_BIN/sleep"

{
  printf '#!%s\n' "$REAL_BASH"
  cat <<'EOF'
if [[ "${1:-}" == "--version" ]]; then
  if [[ "${STUB_CLI_MODE:-ok}" == "version-fail" ]]; then
    echo "stub CLI --version failed" >&2
    exit 1
  fi
  echo "tree-sitter 0.27.1 (stub)"
  exit 0
fi
if [[ "${1:-}" != "generate" ]]; then
  echo "stub CLI: unexpected args: $*" >&2
  exit 2
fi
shift
out=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    *) shift ;;
  esac
done
case "${STUB_CLI_MODE:-ok}" in
  ok|version-fail)
    mkdir -p "$out/tree_sitter"
    printf 'stub parser\n' >"$out/parser.c"
    printf 'stub header\n' >"$out/tree_sitter/parser.h"
    printf '{}\n' >"$out/node-types.json"
    exit 0
    ;;
  copy-fail)
    mkdir -p "$out/tree_sitter"
    printf 'stub header\n' >"$out/tree_sitter/parser.h"
    exit 0
    ;;
  reject)
    printf '\033[31mError:\033[0m Error when generating parser\nCaused by: stub grammar rejection\n' >&2
    exit 1
    ;;
  reject-long)
    printf 'Warning: %s\n' "$(printf 'x%.0s' $(seq 1 500))" >&2
    printf '\033[31mError:\033[0m Error when generating parser\nCaused by: stub grammar rejection\n' >&2
    exit 1
    ;;
  unknown-fail)
    echo "stub CLI exploded in an unknown way" >&2
    exit 1
    ;;
  panic)
    printf "thread 'main' panicked at crates/generate/src/lib.rs:1:1:\nindex out of range\n" >&2
    exit 101
    ;;
  panic-no-text)
    echo "stub CLI exited 101" >&2
    exit 101
    ;;
  signal)
    kill -SEGV $$
    exit 139
    ;;
  *) echo "stub CLI: unknown mode" >&2; exit 2 ;;
esac
EOF
} >"$CLI_ROOT/0.27.1/bin/tree-sitter"
chmod +x "$STUB_BIN/go" "$STUB_BIN/timeout" "$STUB_BIN/reference-stub" "$STUB_BIN/git" "$STUB_BIN/sleep" "$CLI_ROOT/0.27.1/bin/tree-sitter"

STUB_REF_MODE="ok"
STUB_GO_TEST_MODE="equal"
STUB_CLI_MODE="ok"
STUB_GIT_MODE="ok"
REF_CLI_ROOT="$CLI_ROOT"
CENSUS_STATUS=0
REF_STATUS=0

invoke_census() {
  : >"$TMP/last.stdout"
  : >"$TMP/last.stderr"
  CENSUS_STATUS=0
  env PATH="$STUB_BIN:$PATH" STUB_LOG="$STUB_LOG" STUB_REF_MODE="$STUB_REF_MODE" STUB_GO_TEST_MODE="$STUB_GO_TEST_MODE" STUB_GO_BUILD_FAIL="${STUB_GO_BUILD_FAIL:-}" ${CENSUS_KEEP:+CENSUS_KEEP="$CENSUS_KEEP"} "$REAL_BASH" "$CENSUS" "$@" >"$TMP/last.stdout" 2>"$TMP/last.stderr" || CENSUS_STATUS=$?
}

invoke_reference() {
  : >"$TMP/last.stdout"
  : >"$TMP/last.stderr"
  REF_STATUS=0
  env PATH="$STUB_BIN:$PATH" TABLEBUILD_CLI_ROOT="$REF_CLI_ROOT" STUB_COMMIT="$JSON_COMMIT" STUB_CLI_MODE="$STUB_CLI_MODE" STUB_GIT_MODE="$STUB_GIT_MODE" "$REAL_BASH" "$REFERENCE" "$@" >"$TMP/last.stdout" 2>"$TMP/last.stderr" || REF_STATUS=$?
}

# ---- census --self-test ---------------------------------------------------

: >"$STUB_LOG"
invoke_census --self-test
if [[ "$CENSUS_STATUS" -eq 0 ]]; then ok "census --self-test passes"; else fail "census --self-test exit $CENSUS_STATUS (stderr: $(tail -n 3 "$TMP/last.stderr"))"; fi
expect_not_contains "census --self-test reports no FAIL" "FAIL self-test" "$TMP/last.stdout"

# ---- invalid selections are rejected before any build or cleanup ---------

CASE_N=0
check_invalid() {
  local desc="$1"
  shift
  CASE_N=$((CASE_N + 1))
  local base="$TMP/invalid$CASE_N"
  local out="$base/out"
  mkdir -p "$base/other" "$out/ref/json" "$out/other"
  printf 'sibling-sentinel\n' >"$base/other/sentinel.txt"
  printf 'traversal-sentinel\n' >"$out/other/sentinel.txt"
  printf 'preexisting-reference\n' >"$out/ref/json/keep.txt"
  : >"$STUB_LOG"
  STUB_REF_MODE="ok"
  STUB_GO_TEST_MODE="equal"
  invoke_census --out "$out" "$@"
  if [[ "$CENSUS_STATUS" -ne 0 ]]; then ok "$desc rejected (exit $CENSUS_STATUS)"; else fail "$desc accepted (exit 0)"; fi
  expect_eq "$desc: no build/reference/go-test ran" "" "$(cat "$STUB_LOG")"
  expect_eq "$desc: sibling sentinel unchanged" "sibling-sentinel" "$(cat "$base/other/sentinel.txt")"
  expect_eq "$desc: traversal sentinel unchanged" "traversal-sentinel" "$(cat "$out/other/sentinel.txt")"
  expect_eq "$desc: pre-existing reference unchanged" "preexisting-reference" "$(cat "$out/ref/json/keep.txt")"
  expect_no_file "$desc: no census.tsv created" "$out/census.tsv"
}

check_invalid "traversal ../other" ../other
check_invalid "dot" .
check_invalid "dotdot" ..
check_invalid "slash name" json/extra
check_invalid "unknown grammar" nosuchgrammar42
check_invalid "mixed valid/invalid" json ../other
check_invalid "after --" -- ../other
check_invalid "duplicate" json json
check_invalid "empty name" ""

# A rejected selection must not even create the output directory.
CASE_N=$((CASE_N + 1))
base="$TMP/invalid$CASE_N"
mkdir -p "$base"
: >"$STUB_LOG"
invoke_census --out "$base/out" ../other
if [[ "$CENSUS_STATUS" -ne 0 ]]; then ok "traversal rejected before creating output"; else fail "traversal accepted (exit 0)"; fi
expect_no_file "output directory not created for invalid selection" "$base/out"
expect_eq "no build/reference/go-test ran (fresh out)" "" "$(cat "$STUB_LOG")"

# ---- a passing json run cleans up only its own private run directory -----

CASE_N=$((CASE_N + 1))
base="$TMP/pass$CASE_N"
out="$base/out"
mkdir -p "$out/ref/json" "$out/other"
printf 'preexisting-reference\n' >"$out/ref/json/keep.txt"
printf 'sibling-sentinel\n' >"$out/other/sentinel.txt"
: >"$STUB_LOG"
STUB_REF_MODE="ok"
STUB_GO_TEST_MODE="equal"
invoke_census --strict --out "$out" json
if [[ "$CENSUS_STATUS" -eq 0 ]]; then ok "strict json run passes"; else fail "strict json run exit $CENSUS_STATUS (stderr: $(tail -n 3 "$TMP/last.stderr"))"; fi
expect_eq "strict json row count" "1" "$(row_count "$out/census.tsv")"
expect_eq "strict json row name" "json" "$(row_field "$out/census.tsv" 1)"
expect_eq "strict json row result" "equal" "$(row_field "$out/census.tsv" 2)"
expect_eq "pre-existing reference preserved" "preexisting-reference" "$(cat "$out/ref/json/keep.txt")"
expect_eq "sibling sentinel preserved" "sibling-sentinel" "$(cat "$out/other/sentinel.txt")"
expect_contains "reference built under a private run directory" "$out/ref/run." "$STUB_LOG"
expect_contains "go test used the private run directory as TABLEBUILD_REF" "ref=$out/ref/run." "$STUB_LOG"
if compgen -G "$out/ref/run.*" >/dev/null; then fail "private run directory left behind after cleanup"; else ok "private run directory cleaned up"; fi
expect_file "stable census.tsv location" "$out/census.tsv"
expect_file "stable per-grammar log location" "$out/logs/json.log"

# CENSUS_KEEP=1 retains the private run directory.
CASE_N=$((CASE_N + 1))
base="$TMP/keep$CASE_N"
out="$base/out"
mkdir -p "$out"
: >"$STUB_LOG"
CENSUS_KEEP=1
invoke_census --out "$out" json
unset CENSUS_KEEP
if [[ "$CENSUS_STATUS" -eq 0 ]]; then ok "CENSUS_KEEP=1 json run passes"; else fail "CENSUS_KEEP=1 json run exit $CENSUS_STATUS"; fi
if compgen -G "$out/ref/run.*" >/dev/null; then ok "CENSUS_KEEP=1 retains the run directory"; else fail "CENSUS_KEEP=1 did not retain the run directory"; fi

# ---- census classification through the stubs ------------------------------

check_row_case() { # desc ref-mode go-mode want-result
  local desc="$1"
  CASE_N=$((CASE_N + 1))
  local base2="$TMP/row$CASE_N"
  local out2="$base2/out"
  mkdir -p "$base2"
  : >"$STUB_LOG"
  STUB_REF_MODE="$2"
  STUB_GO_TEST_MODE="$3"
  invoke_census --out "$out2" json
  expect_eq "$desc: exactly one row" "1" "$(row_count "$out2/census.tsv")"
  expect_eq "$desc: row name" "json" "$(row_field "$out2/census.tsv" 1)"
  expect_eq "$desc: row result" "$4" "$(row_field "$out2/census.tsv" 2)"
}

check_row_case "stale marker with fetch failure" stale-marker-fail equal reference-error
expect_not_contains "stale marker with fetch failure: port-only test not run" "go-test" "$STUB_LOG"
check_row_case "signal termination" signal equal reference-error
check_row_case "plain fetch failure" fail equal reference-error
check_row_case "wrong row name" ok wrong-name census-crashed
check_row_case "duplicate row" ok duplicate census-crashed
check_row_case "missing row" ok missing census-crashed
check_row_case "nonzero test status after row output" ok nonzero-after-row census-crashed
check_row_case "invalid result word" ok invalid-result census-crashed
check_row_case "genuine rejection" reject both-reject both-reject
check_row_case "both-reject in normal mode" ok both-reject census-crashed
check_row_case "both-reject with counts in portonly mode" reject both-reject-bad-counts census-crashed
check_row_case "empty result column" ok empty-result census-crashed
check_row_case "truncated row" ok truncated-row census-crashed
check_row_case "extra column row" ok extra-column census-crashed
check_row_case "genuine lexer mismatch" ok lex-differs lex-differs
check_row_case "lexer mismatch with nonzero test status" ok lex-differs-nonzero census-crashed
check_row_case "port build error" ok build-error build-error
expect_eq "port build error: detail kept" "build: size limit" "$(row_field "$TMP/row$CASE_N/out/census.tsv" 5)"
check_row_case "equal with no records" ok equal-zero census-crashed
check_row_case "equal with counts differing by 2^64" ok equal-overflow-mismatch census-crashed
check_row_case "both-reject with a 2^64 count in portonly mode" reject both-reject-overflow census-crashed

# Strict gate on the malformed empty-result row: must fail (published as
# census-crashed), not pass as an equal JSON row.
CASE_N=$((CASE_N + 1))
base="$TMP/strict-empty$CASE_N"
out="$base/out"
mkdir -p "$base"
: >"$STUB_LOG"
STUB_REF_MODE="ok"
STUB_GO_TEST_MODE="empty-result"
invoke_census --strict --out "$out" json
if [[ "$CENSUS_STATUS" -ne 0 ]]; then ok "strict empty-result run fails (exit $CENSUS_STATUS)"; else fail "strict empty-result run accepted (exit 0)"; fi
expect_eq "strict empty-result: exactly one row" "1" "$(row_count "$out/census.tsv")"
expect_eq "strict empty-result: row name" "json" "$(row_field "$out/census.tsv" 1)"
expect_eq "strict empty-result: row result" "census-crashed" "$(row_field "$out/census.tsv" 2)"

STUB_REF_MODE="ok"
STUB_GO_TEST_MODE="equal"

# ---- direct tablebuild_reference.sh classification --------------------------

check_reference() { # desc cli-mode git-mode cli-root want-zero marker
  local desc="$1"
  CASE_N=$((CASE_N + 1))
  local base3="$TMP/ref$CASE_N"
  local refout="$base3/ref"
  mkdir -p "$refout/json"
  printf 'stale marker\n' >"$refout/json/generator-error.txt"
  STUB_CLI_MODE="$2"
  STUB_GIT_MODE="$3"
  REF_CLI_ROOT="$4"
  invoke_reference json --out "$refout" --min-abi 14
  if [[ "$5" == "zero" ]]; then
    if [[ "$REF_STATUS" -eq 0 ]]; then ok "$desc: exit 0"; else fail "$desc: exit $REF_STATUS, want 0 (stderr: $(tail -n 3 "$TMP/last.stderr"))"; fi
  else
    if [[ "$REF_STATUS" -ne 0 ]]; then ok "$desc: exit $REF_STATUS"; else fail "$desc: exit 0, want failure"; fi
  fi
  if [[ "$6" == "marker" ]]; then
    expect_file "$desc: generator-error.txt written" "$refout/json/generator-error.txt"
    expect_not_contains "$desc: marker is not the stale one" "stale marker" "$refout/json/generator-error.txt"
  else
    expect_no_file "$desc: no generator-error.txt" "$refout/json/generator-error.txt"
  fi
  STUB_CLI_MODE="ok"
  STUB_GIT_MODE="ok"
  REF_CLI_ROOT="$CLI_ROOT"
}

check_reference "generator ok" ok ok "$CLI_ROOT" zero none
expect_file "generator ok: parser.c written" "$TMP/ref$CASE_N/ref/json/parser.c"
check_reference "verified grammar rejection" reject ok "$CLI_ROOT" zero marker
expect_contains "verified rejection: marker carries the diagnostic" "Error when generating parser" "$TMP/ref$CASE_N/ref/json/generator-error.txt"
check_reference "generator panic" panic ok "$CLI_ROOT" zero marker
expect_contains "generator panic: marker carries prefix" "generator-panic:" "$TMP/ref$CASE_N/ref/json/generator-error.txt"
check_reference "exit 101 without panicked-at text" panic-no-text ok "$CLI_ROOT" nonzero none
check_reference "verified rejection after long warnings" reject-long ok "$CLI_ROOT" zero marker
check_reference "unknown CLI failure" unknown-fail ok "$CLI_ROOT" nonzero none
check_reference "CLI signal termination" signal ok "$CLI_ROOT" nonzero none
check_reference "failed copy of generated parser.c" copy-fail ok "$CLI_ROOT" nonzero none
check_reference "fetch failure" ok fail "$CLI_ROOT" nonzero none
check_reference "missing CLI executable" ok ok "$TMP/no-cli" nonzero none
check_reference "CLI --version failure (invalid manifest)" version-fail ok "$CLI_ROOT" nonzero none

# ---- failed refresh preserves the previous reference set -------------------
# Only the stale generator-error.txt marker may be cleared before a
# successful replacement is validated and published.
check_preserved() { # desc cli-mode git-mode
  CASE_N=$((CASE_N + 1))
  local base4="$TMP/preserve$CASE_N"
  local refout4="$base4/ref"
  mkdir -p "$refout4/json/src"
  printf 'old parser\n' >"$refout4/json/parser.c"
  printf 'old manifest\n' >"$refout4/json/MANIFEST"
  printf 'old grammar\n' >"$refout4/json/src/grammar.json"
  printf 'stale marker\n' >"$refout4/json/generator-error.txt"
  STUB_CLI_MODE="$2"
  STUB_GIT_MODE="$3"
  REF_CLI_ROOT="$CLI_ROOT"
  invoke_reference json --out "$refout4" --min-abi 14
  if [[ "$REF_STATUS" -ne 0 ]]; then ok "$1: exit $REF_STATUS"; else fail "$1: exit 0, want failure"; fi
  expect_eq "$1: parser.c preserved" "old parser" "$(cat "$refout4/json/parser.c" 2>/dev/null)"
  expect_eq "$1: MANIFEST preserved" "old manifest" "$(cat "$refout4/json/MANIFEST" 2>/dev/null)"
  expect_eq "$1: grammar.json preserved" "old grammar" "$(cat "$refout4/json/src/grammar.json" 2>/dev/null)"
  expect_no_file "$1: stale marker cleared" "$refout4/json/generator-error.txt"
  STUB_CLI_MODE="ok"
  STUB_GIT_MODE="ok"
  REF_CLI_ROOT="$CLI_ROOT"
}
check_preserved "fetch failure preserves previous reference" ok fail
check_preserved "generator failure preserves previous reference" unknown-fail ok

# A successful refresh replaces the previous reference set.
CASE_N=$((CASE_N + 1))
base="$TMP/replace$CASE_N"
refout="$base/ref"
mkdir -p "$refout/json/src"
printf 'old parser\n' >"$refout/json/parser.c"
printf 'old manifest\n' >"$refout/json/MANIFEST"
printf 'stale marker\n' >"$refout/json/generator-error.txt"
STUB_CLI_MODE="ok"
STUB_GIT_MODE="ok"
REF_CLI_ROOT="$CLI_ROOT"
invoke_reference json --out "$refout" --min-abi 14
if [[ "$REF_STATUS" -eq 0 ]]; then ok "successful refresh: exit 0"; else fail "successful refresh: exit $REF_STATUS, want 0 (stderr: $(tail -n 3 "$TMP/last.stderr"))"; fi
expect_eq "successful refresh: parser.c replaced" "stub parser" "$(cat "$refout/json/parser.c" 2>/dev/null)"
expect_contains "successful refresh: MANIFEST replaced" "grammar json" "$refout/json/MANIFEST"
expect_no_file "successful refresh: no generator-error.txt" "$refout/json/generator-error.txt"
STUB_CLI_MODE="ok"
STUB_GIT_MODE="ok"
REF_CLI_ROOT="$CLI_ROOT"

# FU-079: a symlinked destination must be refused before the stale
# marker cleanup can follow it into the link target.
for git_mode in fail ok; do
  CASE_N=$((CASE_N + 1))
  base="$TMP/destlink$CASE_N-$git_mode"
  refout="$base/ref"
  targetdir="$base/target"
  mkdir -p "$refout" "$targetdir"
  printf 'sentinel marker\n' >"$targetdir/generator-error.txt"
  ln -s "$targetdir" "$refout/json"
  STUB_CLI_MODE="ok"
  STUB_GIT_MODE="$git_mode"
  REF_CLI_ROOT="$CLI_ROOT"
  invoke_reference json --out "$refout" --min-abi 14
  if [[ "$REF_STATUS" -ne 0 ]]; then ok "symlinked destination ($git_mode fetch): exit $REF_STATUS"; else fail "symlinked destination ($git_mode fetch): exit 0, want failure"; fi
  expect_eq "symlinked destination ($git_mode fetch): sentinel survives" "sentinel marker" "$(cat "$targetdir/generator-error.txt" 2>/dev/null)"
done
STUB_CLI_MODE="ok"
STUB_GIT_MODE="ok"
REF_CLI_ROOT="$CLI_ROOT"

# ---- verdict ----------------------------------------------------------------

if [[ "$fails" -ne 0 ]]; then
  echo "FAIL tablebuild_census_test: failures above"
  exit 1
fi
echo "PASS tablebuild_census_test: all cases passed"
exit 0
