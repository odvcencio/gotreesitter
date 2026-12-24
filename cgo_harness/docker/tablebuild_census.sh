#!/usr/bin/env bash
set -euo pipefail

# Census, for every grammar in a run, whether internal/tablebuild builds
# exactly the tables that the pinned generator (tree-sitter CLI 0.27.1)
# writes to parser.c: symbols, aliases and fields (L1, L2), parse tables (L4),
# lexers (L5), and the lex functions behind them.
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
# at ABI 14 on both sides. Each reference set is built in a fresh private
# run directory created with mktemp -d beneath OUT/ref and deleted after
# its row, unless CENSUS_KEEP=1; directories that were already there are
# never used or removed. Requested names are validated against
# grammars/languages.lock (exact membership, one safe filename component,
# no duplicates) before any output is created or any build runs.
# census.tsv is rewritten by each run. Run it inside the parity container:
#
#   bash cgo_harness/docker/run_parity_in_docker.sh --wall-timeout 12h -- "cd /workspace && bash cgo_harness/docker/tablebuild_census.sh"
# With --strict the run fails unless every row is equal or both-reject and
# exactly one row was written for every requested grammar, by name;
# --self-test checks that logic offline.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
LOCK_FILE="$REPO_ROOT/grammars/languages.lock"
OUT="$REPO_ROOT/harness_out/tablebuild_census"
TIMEOUT=1800
STRICT=0
SELF_TEST=0
GRAMMARS=()
declare -A LOCKED_GRAMMARS=()
LOCK_LIST=()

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

# load_locked_grammars: read the lock's first-column names into the
# LOCKED_GRAMMARS set (and LOCK_LIST, in file order) before any output
# file is created.
load_locked_grammars() {
  if [[ ! -f "$LOCK_FILE" ]]; then
    echo "no lock file at $LOCK_FILE" >&2
    return 1
  fi
  local name
  while IFS= read -r name; do
    [[ -n "$name" ]] || continue
    LOCKED_GRAMMARS["$name"]=1
    LOCK_LIST+=("$name")
  done < <(awk 'NF && $1 !~ /^#/ { print $1 }' "$LOCK_FILE")
  if [[ ${#LOCK_LIST[@]} -eq 0 ]]; then
    echo "no grammars named in $LOCK_FILE" >&2
    return 1
  fi
}

# safe_grammar_name: succeed only for a single safe filename component:
# not empty, "." or "..", and no path separators or other unsafe bytes.
safe_grammar_name() {
  case "$1" in
    ""|.|..) return 1 ;;
  esac
  [[ "$1" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]
}

# validate_grammars: every requested grammar (the GRAMMARS array, however
# it was supplied, including after --) must be a safe name present in the
# lock, with no duplicates.
validate_grammars() {
  local -A seen=()
  local name
  for name in "${GRAMMARS[@]}"; do
    if ! safe_grammar_name "$name"; then
      echo "invalid grammar name: '$name'" >&2
      return 1
    fi
    if [[ -z "${LOCKED_GRAMMARS[$name]:-}" ]]; then
      echo "unknown grammar '$name': not in $LOCK_FILE" >&2
      return 1
    fi
    if [[ -n "${seen[$name]:-}" ]]; then
      echo "duplicate grammar: '$name'" >&2
      return 1
    fi
    seen["$name"]=1
  done
}

valid_census_result() {
  case "$1" in
    equal|differs|lex-differs|build-error|reference-error|census-crashed|both-reject|port-accepts) return 0 ;;
    *) return 1 ;;
  esac
}

# normalize_count <digits>: print digits without leading zeros ("0" if
# all zero). Call only after a ^[0-9]+$ check; never arithmetic on the
# value, which would wrap counts >= 2^64.
normalize_count() {
  local s="$1"
  while [[ "$s" == 0?* ]]; do s="${s#0}"; done
  printf '%s' "$s"
}

# parse_census_row <line>: split one census TSV line on single tabs,
# preserving empty fields. (Bash read with IFS tab collapses adjacent,
# leading and trailing IFS whitespace, so it would read the malformed
# row json<tab><tab>equal<tab>3<tab>3 as name=json result=equal.) Sets
# census_row_name, census_row_result, census_row_port, census_row_ref,
# census_row_detail and census_row_nf. A line with no tab is one field;
# a trailing tab yields a final empty field.
parse_census_row() {
  local rest="$1"
  local -a fields=()
  while [[ "$rest" == *$'\t'* ]]; do
    fields+=("${rest%%$'\t'*}")
    rest="${rest#*$'\t'}"
  done
  fields+=("$rest")
  census_row_nf=${#fields[@]}
  census_row_name="${fields[0]}"
  census_row_result="${fields[1]:-}"
  census_row_port="${fields[2]:-}"
  census_row_ref="${fields[3]:-}"
  census_row_detail="${fields[4]:-}"
}

# strict_check <census.tsv> <grammar...>: succeed only when the census
# holds exactly one well-formed five-column row per named grammar (no
# missing, duplicate or unexpected names, no empty fields collapsed by
# the reader) and every row is equal with a non-zero, matching
# record count, or both-reject (which legitimately carries 0 0).
# Offending rows are printed.
strict_check() {
  local tsv="$1"
  shift
  local expected=("$@")
  if [[ ! -f "$tsv" ]]; then
    echo "strict census: no census file at $tsv" >&2
    return 1
  fi
  if [[ ${#expected[@]} -eq 0 ]]; then
    echo "strict census: no grammars requested" >&2
    return 1
  fi
  local -A expected_counts=() seen_counts=()
  local name
  for name in "${expected[@]}"; do
    expected_counts["$name"]=$(( ${expected_counts[$name]:-0} + 1 ))
  done
  local total=0 bad=0
  local bad_rows=""
  local line=""
  while IFS= read -r line || [[ -n "$line" ]]; do
    total=$((total + 1))
    parse_census_row "$line"
    if [[ -z "$census_row_name" ]]; then
      bad=1
      bad_rows+="row $total: <no name>"$'\n'
      continue
    fi
    seen_counts["$census_row_name"]=$(( ${seen_counts[$census_row_name]:-0} + 1 ))
    if [[ "$census_row_nf" -ne 5 ]]; then
      bad=1
      bad_rows+="row for '${census_row_name}': malformed row (${census_row_nf} column(s), want 5)"$'\n'
      continue
    fi
    if [[ ! "$census_row_port" =~ ^[0-9]+$ ]] || [[ ! "$census_row_ref" =~ ^[0-9]+$ ]]; then
      bad=1
      bad_rows+="row for '${census_row_name}': non-numeric record counts (${census_row_port:-<none>}, ${census_row_ref:-<none>})"$'\n'
      continue
    fi
    if [[ "$census_row_result" != "equal" && "$census_row_result" != "both-reject" ]]; then
      bad=1
      bad_rows+="row for '${census_row_name}': ${census_row_result:-<no result>}"$'\n'
    fi
    if [[ "$census_row_result" == "equal" ]]; then
      if [[ "$(normalize_count "$census_row_port")" == "0" || "$(normalize_count "$census_row_port")" != "$(normalize_count "$census_row_ref")" ]]; then
        bad=1
        bad_rows+="row for '${census_row_name}': equal with no or mismatched records (${census_row_port}, ${census_row_ref})"$'\n'
      fi
    fi
    if [[ "$census_row_result" == "both-reject" ]]; then
      if [[ "$(normalize_count "$census_row_port")" != "0" || "$(normalize_count "$census_row_ref")" != "0" ]]; then
        bad=1
        bad_rows+="row for '${census_row_name}': both-reject with record counts (${census_row_port}, ${census_row_ref}), want 0 0"$'\n'
      fi
    fi
  done <"$tsv"
  if [[ -n "$bad_rows" ]]; then
    echo "strict census: rows that are neither equal nor both-reject:" >&2
    printf '%s' "$bad_rows" >&2
  fi
  if [[ "$total" -ne "${#expected[@]}" ]]; then
    echo "strict census: $total row(s) written for ${#expected[@]} grammar(s)" >&2
    bad=1
  fi
  for name in "${expected[@]}"; do
    if [[ "${seen_counts[$name]:-0}" -ne 1 ]]; then
      echo "strict census: grammar '$name' has ${seen_counts[$name]:-0} row(s), want exactly 1" >&2
      bad=1
    fi
    if [[ "${expected_counts[$name]:-0}" -ne 1 ]]; then
      echo "strict census: grammar '$name' requested ${expected_counts[$name]:-0} times, want exactly 1" >&2
      bad=1
    fi
  done
  for name in "${!seen_counts[@]}"; do
    if [[ -z "${expected_counts[$name]:-}" ]]; then
      echo "strict census: unexpected row for '$name'" >&2
      bad=1
    fi
  done
  [[ "$bad" -eq 0 && "$total" -gt 0 ]]
}

# census_mode_for_ref <reference exit status> <generator-error.txt path>:
# echo reference-error when the reference builder failed, whatever marker
# it left behind; portonly when it succeeded and left the verified
# generator-rejection marker; normal otherwise. The exit status is
# evaluated before the marker is read, so a stale marker from a failed
# run can never masquerade as a grammar rejection.
census_mode_for_ref() {
  if [[ "$1" -ne 0 ]]; then
    echo "reference-error"
  elif [[ -f "$2" ]]; then
    echo "portonly"
  else
    echo "normal"
  fi
}

# row_file_is_valid <name> <row file> <go test exit status> [mode]:
# succeed only when the test exited zero and the row file holds
# exactly one well-formed five-column row that names the requested
# grammar and carries a valid census result in column two. An equal
# row must carry a non-zero record count matching on both sides; a
# both-reject row legitimately carries 0 0 and is accepted only in
# portonly mode (the only mode that runs TestCensusPortOnly).
row_file_is_valid() {
  local name="$1" file="$2" status="$3" mode="${4:-normal}"
  [[ "$status" -eq 0 ]] || return 1
  [[ -f "$file" ]] || return 1
  local lines line=""
  lines="$(awk 'END { print NR+0 }' "$file")"
  [[ "$lines" -eq 1 ]] || return 1
  IFS= read -r line <"$file" || [[ -n "$line" ]] || return 1
  parse_census_row "$line"
  [[ "$census_row_nf" -eq 5 ]] || return 1
  [[ "$census_row_name" == "$name" ]] || return 1
  [[ "$census_row_port" =~ ^[0-9]+$ ]] || return 1
  [[ "$census_row_ref" =~ ^[0-9]+$ ]] || return 1
  valid_census_result "$census_row_result" || return 1
  if [[ "$census_row_result" == "equal" ]]; then
    [[ "$(normalize_count "$census_row_port")" != "0" ]] || return 1
    [[ "$(normalize_count "$census_row_port")" == "$(normalize_count "$census_row_ref")" ]] || return 1
  fi
  if [[ "$census_row_result" == "both-reject" ]]; then
    [[ "$mode" == "portonly" ]] || return 1
    [[ "$(normalize_count "$census_row_port")" == "0" ]] || return 1
    [[ "$(normalize_count "$census_row_ref")" == "0" ]] || return 1
  fi
}

# census_row_for_test_run <name> <row file> <go test exit status> [mode]: echo
# the one row the driver publishes for a grammar: the validated row-file
# content, or a single census-crashed fallback when the producing command
# or its row cannot be trusted. Return non-zero on the fallback path.
census_row_for_test_run() {
  local name="$1" file="$2" status="$3" mode="${4:-normal}"
  if row_file_is_valid "$name" "$file" "$status" "$mode"; then
    printf '%s\n' "$(cat "$file")"
    return 0
  fi
  local detail="exit=$status"
  if [[ "$status" -eq 0 ]]; then
    detail="exit=$status invalid-row"
  fi
  printf '%s\t%s\t%s\t%s\t%s\n' "$name" "census-crashed" 0 0 "$detail"
  return 1
}

# run_self_test: exercise strict_check, census_mode_for_ref and
# census_row_for_test_run on synthetic inputs in a temp folder (no
# Docker, no network). Print one ok/FAIL line per case and return
# non-zero if any case has the wrong outcome.
run_self_test() {
  local d fails=0
  d="$(mktemp -d)"
  expect() { # description, expected exit, census.tsv, expected grammars...
    local desc="$1" want="$2" tsv="$3" got
    shift 3
    if strict_check "$tsv" "$@" >/dev/null 2>&1; then got=0; else got=1; fi
    if [[ "$got" -eq "$want" ]]; then
      echo "ok   self-test: $desc"
    else
      echo "FAIL self-test: $desc (exit $got, want $want)"
      fails=1
    fi
  }
  expect_mode() { # description, expected mode, reference status, marker=yes|no
    local desc="$1" want="$2" status="$3" marker="$4" got
    if [[ "$marker" == "yes" ]]; then
      : >"$d/marker.txt"
    else
      rm -f "$d/marker.txt"
    fi
    got="$(census_mode_for_ref "$status" "$d/marker.txt")"
    if [[ "$got" == "$want" ]]; then
      echo "ok   self-test: $desc"
    else
      echo "FAIL self-test: $desc (got $got, want $want)"
      fails=1
    fi
  }
  expect_row() { # description, expected result, grammar, row file, test status[, mode]
    local desc="$1" want="$2" name="$3" file="$4" status="$5" mode="${6:-normal}" row got_name got_result
    row="$(census_row_for_test_run "$name" "$file" "$status" "$mode" || true)"
    got_name="$(printf '%s' "$row" | awk -F '\t' '{ print $1 }')"
    got_result="$(printf '%s' "$row" | awk -F '\t' '{ print $2 }')"
    if [[ "$got_name" == "$name" && "$got_result" == "$want" ]]; then
      echo "ok   self-test: $desc"
    else
      echo "FAIL self-test: $desc (got $got_name/$got_result, want $name/$want)"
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
  printf 'json\tequal\t3\t3\t\n' >"$d/duplicate.tsv"
  printf 'json\tequal\t3\t3\t\n' >>"$d/duplicate.tsv"
  printf 'json\tequal\t3\t3\t\n' >"$d/wrongname.tsv"
  printf 'wat\tequal\t3\t3\t\n' >>"$d/wrongname.tsv"
  printf 'json\tequal\t3\t3\t\n' >"$d/extra.tsv"
  printf 'go\tequal\t3\t3\t\n' >>"$d/extra.tsv"
  printf 'wat\tequal\t3\t3\t\n' >>"$d/extra.tsv"
  printf 'json\tequal\t3\t3\t\n' >"$d/both-reject.tsv"
  printf 'wat\tboth-reject\t0\t0\t\n' >>"$d/both-reject.tsv"
  : >"$d/empty.tsv"
  printf 'json\tequal\t3\t3\t\n' >"$d/equal.row"
  printf 'json\tboth-reject\t0\t0\tport | generator\n' >"$d/bothreject.row"
  printf 'json\tequal\t3\t3\t\n' >"$d/both-reject-counts.tsv"
  printf 'wat\tboth-reject\t3\t3\t\n' >>"$d/both-reject-counts.tsv"
  printf 'json\tboth-reject\t3\t3\tport | generator\n' >"$d/bothreject-counts.row"
  printf 'go\tequal\t3\t3\t\n' >"$d/wrongname.row"
  printf 'json\tequal\t3\t3\t\n' >"$d/duplicate.row"
  printf 'json\tequal\t3\t3\t\n' >>"$d/duplicate.row"
  : >"$d/missing.row"
  printf 'json\tbogus-result\t3\t3\t\n' >"$d/bogus.row"
  printf 'json\t\tequal\t3\t3\n' >"$d/empty-result.row"
  printf 'json\t\tequal\t3\t3\n' >"$d/empty-result.tsv"
  printf 'json\tequal\t3\t3\n' >"$d/truncated.row"
  printf 'json\tequal\t3\t3\n' >"$d/truncated.tsv"
  printf 'json\tequal\t3\t3\t\textra\n' >"$d/extra-column.row"
  printf 'json\tequal\t3\t3\t\textra\n' >"$d/extra-column.tsv"
  printf 'json\tlex-differs\t3\t3\tlex detail\n' >"$d/lexdiffers.row"
  printf '\n' >"$d/blankline.tsv"
  printf '\n' >"$d/blank.row"
  printf 'json\tequal\tx\t3\t\n' >"$d/nonnumeric.tsv"
  printf 'json\tequal\tx\t3\t\n' >"$d/nonnumeric.row"
  printf 'json\tequal\t0\t0\t\n' >"$d/equal-zero.tsv"
  printf 'json\tequal\t3\t4\t\n' >"$d/equal-mismatch.tsv"
  printf 'json\tequal\t0\t0\t\n' >"$d/equal-zero.row"
  printf 'json\tequal\t3\t4\t\n' >"$d/equal-mismatch.row"
  printf 'json\tequal\t1\t18446744073709551617\t\n' >"$d/equal-overflow-mismatch.tsv"
  printf 'json\tboth-reject\t18446744073709551616\t0\t\n' >"$d/both-reject-overflow.tsv"
  printf 'json\tequal\t1\t18446744073709551617\t\n' >"$d/equal-overflow-mismatch.row"
  printf 'json\tboth-reject\t18446744073709551616\t0\tport | generator\n' >"$d/bothreject-overflow.row"
  printf 'json\tbuild-error\t0\t0\tbuild: size limit\n' >"$d/build-error.row"
  expect "all equal passes" 0 "$d/all-equal.tsv" json go
  expect "one differs fails" 1 "$d/differs.tsv" json go
  expect "one census-crashed fails" 1 "$d/crashed.tsv" json go
  expect "a missing row fails" 1 "$d/missing.tsv" json go
  expect "a duplicate row concealing a missing grammar fails" 1 "$d/duplicate.tsv" json go
  expect "a wrong row name fails" 1 "$d/wrongname.tsv" json go
  expect "an extra row fails" 1 "$d/extra.tsv" json go
  expect "both-reject passes" 0 "$d/both-reject.tsv" json wat
  expect "a both-reject row with counts fails" 1 "$d/both-reject-counts.tsv" json wat
  expect "empty file fails" 1 "$d/empty.tsv" json
  expect "an empty result column fails" 1 "$d/empty-result.tsv" json
  expect "a truncated row fails" 1 "$d/truncated.tsv" json
  expect "an extra-column row fails" 1 "$d/extra-column.tsv" json
  expect "a blank line fails" 1 "$d/blankline.tsv" json
  expect "a non-numeric record count fails" 1 "$d/nonnumeric.tsv" json
  expect "an equal row with no records fails" 1 "$d/equal-zero.tsv" json
  expect "an equal row with mismatched counts fails" 1 "$d/equal-mismatch.tsv" json
  expect "an equal row with counts differing by 2^64 fails" 1 "$d/equal-overflow-mismatch.tsv" json
  expect "a both-reject row with a 2^64 count fails" 1 "$d/both-reject-overflow.tsv" json
  expect_mode "stale marker with fetch failure is reference-error" reference-error 1 yes
  expect_mode "signal termination is reference-error" reference-error 139 yes
  expect_mode "timeout is reference-error" reference-error 124 no
  expect_mode "genuine rejection is portonly" portonly 0 yes
  expect_mode "equality path is normal" normal 0 no
  expect_row "equality row is published" equal json "$d/equal.row" 0
  expect_row "genuine rejection row is published" both-reject json "$d/bothreject.row" 0 portonly
  expect_row "both-reject with counts is not published" census-crashed json "$d/bothreject-counts.row" 0 portonly
  expect_row "both-reject in normal mode is not published" census-crashed json "$d/bothreject.row" 0 normal
  expect_row "wrong row name is not published" census-crashed json "$d/wrongname.row" 0
  expect_row "duplicate row is not published" census-crashed json "$d/duplicate.row" 0
  expect_row "missing row is census-crashed" census-crashed json "$d/missing.row" 0
  expect_row "nonzero test status after row output is not published" census-crashed json "$d/equal.row" 1
  expect_row "unknown result word is not published" census-crashed json "$d/bogus.row" 0
  expect_row "signal test status is census-crashed" census-crashed json "$d/equal.row" 139
  expect_row "empty result column is not published" census-crashed json "$d/empty-result.row" 0
  expect_row "truncated row is not published" census-crashed json "$d/truncated.row" 0
  expect_row "extra-column row is not published" census-crashed json "$d/extra-column.row" 0
  expect_row "genuine lexer mismatch row is published" lex-differs json "$d/lexdiffers.row" 0
  expect_row "lexer mismatch with nonzero status is not published" census-crashed json "$d/lexdiffers.row" 1
  expect_row "blank row is not published" census-crashed json "$d/blank.row" 0
  expect_row "non-numeric record count is not published" census-crashed json "$d/nonnumeric.row" 0
  expect_row "build-error row is published" build-error json "$d/build-error.row" 0
  expect_row "an equal row with no records is not published" census-crashed json "$d/equal-zero.row" 0
  expect_row "an equal row with mismatched counts is not published" census-crashed json "$d/equal-mismatch.row" 0
  expect_row "an equal row with counts differing by 2^64 is not published" census-crashed json "$d/equal-overflow-mismatch.row" 0
  expect_row "a both-reject row with a 2^64 count is not published" census-crashed json "$d/bothreject-overflow.row" 0 portonly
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

if ! load_locked_grammars; then
  exit 1
fi
if [[ ${#GRAMMARS[@]} -eq 0 ]]; then
  GRAMMARS=("${LOCK_LIST[@]}")
fi
if ! validate_grammars; then
  echo "refusing to census an invalid grammar selection" >&2
  exit 2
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

# cleanup_run_ref <dir>: remove a private run directory created by this
# invocation with mktemp -d (never a pre-existing path), unless
# CENSUS_KEEP=1.
cleanup_run_ref() {
  local d="$1"
  if [[ "${CENSUS_KEEP:-}" != "1" ]]; then
    case "$d" in
      "$OUT/ref/run."*) ;;
      *)
        echo "refusing to remove a directory this run did not create: $d" >&2
        return 1
        ;;
    esac
    rm -rf -- "$d"
  fi
}

if [[ ${#GRAMMARS[@]} -gt 0 ]]; then
  for name in "${GRAMMARS[@]}"; do
    ref_log="$OUT/logs/$name.reference.log"
    run_ref_root="$(mktemp -d "$OUT/ref/run.XXXXXXXX")"
    ref_status=0
    timeout "$TIMEOUT" bash "$REPO_ROOT/cgo_harness/docker/tablebuild_reference.sh" "$name" --out "$run_ref_root" --min-abi 14 >"$ref_log" 2>&1 || ref_status=$?
    mode="$(census_mode_for_ref "$ref_status" "$run_ref_root/$name/generator-error.txt")"
    if [[ "$mode" == "reference-error" ]]; then
      last="$(tail -n 1 "$ref_log" 2>/dev/null | tr '\t\r' '  ' || true)"
      append_row "$name" reference-error 0 0 "$last"
      cleanup_run_ref "$run_ref_root"
      continue
    fi
    row_file="$OUT/logs/$name.row"
    : >"$row_file"
    if [[ "$mode" == "portonly" ]]; then
      test_pattern='^TestCensusPortOnly$'
      test_log="$OUT/logs/$name.portonly.log"
    else
      test_pattern='^TestCensus$'
      test_log="$OUT/logs/$name.log"
    fi
    status=0
    (cd "$REPO_ROOT" && timeout "$TIMEOUT" env TABLEBUILD_REF="$run_ref_root" TABLEBUILD_CENSUS_GRAMMARS="$name" TABLEBUILD_CENSUS_OUT="$row_file" go test ./internal/tablebuild -run "$test_pattern" -count=1 -timeout "${TIMEOUT}s") >"$test_log" 2>&1 || status=$?
    census_row_for_test_run "$name" "$row_file" "$status" "$mode" >>"$CENSUS_TSV" || true
    cleanup_run_ref "$run_ref_root"
  done
fi

total="$(awk 'END { print NR+0 }' "$CENSUS_TSV")"
for result in equal differs lex-differs build-error reference-error census-crashed both-reject port-accepts; do
  count="$(awk -F '\t' -v r="$result" '$2 == r { c++ } END { print c+0 }' "$CENSUS_TSV")"
  printf '%s\t%s\n' "$result" "$count"
done
echo "census.tsv: $CENSUS_TSV"

if [[ "$STRICT" -eq 1 ]]; then
  if ! strict_check "$CENSUS_TSV" "${GRAMMARS[@]}"; then
    exit 1
  fi
elif [[ "$total" -eq 0 ]]; then
  exit 1
fi
exit 0
