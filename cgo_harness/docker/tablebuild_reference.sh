#!/usr/bin/env bash
set -euo pipefail

# Build the table-build reference set of one grammar, in the folder layout that
# internal/lexbuild reads through LEXBUILD_REF and that
# cgo_harness/tablebuild_ref_c_test.go reads through TABLEBUILD_REF:
#
#   <out>/<grammar>/src/grammar.json      pinned
#   <out>/<grammar>/src/node-types.json   pinned
#   <out>/<grammar>/parser-pinned.c       pinned src/parser.c, or the main CLI's
#                                         parser.c when the commit has none
#   <out>/<grammar>/parser.c              tree-sitter generate, CLI v0.27.1
#   <out>/<grammar>/parser-noopt.c        the same with --disable-optimizations
#   <out>/<grammar>/tree_sitter/parser.h  written by the same run
#   <out>/<grammar>/parser-<v>.c          one per --also-cli <v>
#   <out>/<grammar>/MANIFEST              commit, ABI, CLI versions, sha256
#
# Every generator run reads the pinned src/grammar.json, never grammar.js, and
# asks for the ABI of the pinned parser.c. The CLIs are the unmodified npm
# builds that cgo_harness/docker/Dockerfile installs under
# /opt/tree-sitter-cli/<version>. Run it inside the parity container:
#
#   bash cgo_harness/docker/run_parity_in_docker.sh -- \
#     "cd /workspace && bash cgo_harness/docker/tablebuild_reference.sh go --also-cli 0.25.8"
#
# --min-abi N raises a pinned ABI below N to N for every generator run
# (MANIFEST records abi N and abi-pinned <pinned>); a missing pinned
# node-types.json is replaced by the main CLI's generated one (MANIFEST
# records node-types generated); a main generator rejection is preserved
# as generator-error.txt plus the pinned grammar.json, for the census
# driver's port-only comparison (TestCensusPortOnly).

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
LOCK_FILE="$REPO_ROOT/grammars/languages.lock"
OUT_ROOT="$REPO_ROOT/harness_out/tablebuild_ref"
CLI_ROOT="${TABLEBUILD_CLI_ROOT:-/opt/tree-sitter-cli}"
MAIN_CLI="0.27.1"
ALSO_CLI=()
MIN_ABI=""
NAME=""

usage() {
  cat <<'EOF'
Usage: tablebuild_reference.sh <grammar> [--out DIR] [--also-cli VERSION]... [--min-abi N]

  <grammar>           a name in grammars/languages.lock
  --out DIR           reference root (default: <repo>/harness_out/tablebuild_ref)
  --also-cli VERSION  also write parser-VERSION.c with the CLI of that version
  --min-abi N         generate at at least ABI N, even when the pinned
                      parser.c declares a lower ABI (MANIFEST then records
                      both abi and abi-pinned)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT_ROOT="$2"; shift 2 ;;
    --also-cli) ALSO_CLI+=("$2"); shift 2 ;;
    --min-abi) MIN_ABI="$2"; shift 2 ;;
    --min-abi=*) MIN_ABI="${1#--min-abi=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    -*) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
    *)
      if [[ -n "$NAME" ]]; then
        echo "one grammar per run" >&2
        exit 2
      fi
      NAME="$1"; shift ;;
  esac
done
case "$MIN_ABI" in
  *[!0-9]*) echo "bad --min-abi: $MIN_ABI" >&2; exit 2 ;;
esac
if [[ -z "$NAME" ]]; then
  usage >&2
  exit 2
fi

cli() {
  local bin="$CLI_ROOT/$1/bin/tree-sitter"
  if [[ ! -x "$bin" ]]; then
    echo "tree-sitter CLI $1 is not installed at $bin (rebuild the parity image)" >&2
    exit 1
  fi
  echo "$bin"
}

read -r URL COMMIT SUBDIR < <(awk -v n="$NAME" '$1 == n { print $2, $3, ($4 == "" ? "src" : $4); exit }' "$LOCK_FILE")
if [[ -z "${URL:-}" || -z "${COMMIT:-}" ]]; then
  echo "no pinned entry for $NAME in $LOCK_FILE" >&2
  exit 1
fi

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
REPO="$WORK/repo"
git init -q "$REPO"
git -C "$REPO" remote add origin "$URL"
fetched=0
for attempt in 1 2 3 4; do
  if git -C "$REPO" fetch -q --depth=1 origin "$COMMIT"; then
    fetched=1
    break
  fi
  sleep $((attempt * 5))
done
if [[ "$fetched" != 1 ]]; then
  echo "fetch of $URL $COMMIT failed" >&2
  exit 1
fi
git -C "$REPO" checkout -q --detach FETCH_HEAD
HEAD="$(git -C "$REPO" rev-parse HEAD)"
if [[ "$HEAD" != "$COMMIT" ]]; then
  echo "checked out $HEAD, pinned $COMMIT" >&2
  exit 1
fi

SRC="$REPO/$SUBDIR"
# A grammar whose pinned commit commits no parser.c (the Swift grammar commits
# grammar.json and node-types.json but no parser) has no pinned parser to
# compare with. Its reference is the unmodified generator's own output
# (PINNED_PARSER=generated): parser-pinned.c is a copy of the main CLI's parser.c,
# at the default ABI (TABLEBUILD_ABI, default 15), and src/node-types.json is
# the main CLI's output, not the committed file.
PINNED_PARSER=committed
if [[ ! -f "$SRC/grammar.json" ]]; then
  echo "$NAME@$COMMIT has no $SUBDIR/grammar.json: no pinned reference" >&2
  exit 1
fi
# A pinned commit with no node-types.json (perl) still has a reference: the
# main CLI's generated node-types.json replaces the missing file below and
# MANIFEST records node-types generated. The Swift path (no pinned
# parser.c) is unchanged.
NODE_TYPES_GENERATED=0
if [[ ! -f "$SRC/node-types.json" ]]; then
  NODE_TYPES_GENERATED=1
fi
if [[ ! -f "$SRC/parser.c" ]]; then
  PINNED_PARSER=generated
fi
# The generator reads tree-sitter.json (the grammar version that ABI 15 writes
# into the language metadata) from the folder above src.
GRAMMAR_ROOT="$(dirname "$SRC")"
PINNED_ABI=""
if [[ "$PINNED_PARSER" == committed ]]; then
  PINNED_ABI="$(sed -n 's/^#define LANGUAGE_VERSION \([0-9][0-9]*\)$/\1/p' "$SRC/parser.c")"
  ABI="$PINNED_ABI"
else
  ABI="${TABLEBUILD_ABI:-15}"
fi
if [[ -n "$MIN_ABI" && -n "$PINNED_ABI" && "$PINNED_ABI" -lt "$MIN_ABI" ]]; then
  ABI="$MIN_ABI"
fi
if [[ -z "$ABI" ]]; then
  echo "pinned parser.c has no LANGUAGE_VERSION" >&2
  exit 1
fi

DEST="$OUT_ROOT/$NAME"
rm -rf "$DEST"
mkdir -p "$DEST/src" "$DEST/tree_sitter"
cp "$SRC/grammar.json" "$DEST/src/"
if [[ "$NODE_TYPES_GENERATED" != 1 ]]; then
  cp "$SRC/node-types.json" "$DEST/src/"
fi
if [[ "$PINNED_PARSER" == committed ]]; then
  cp "$SRC/parser.c" "$DEST/parser-pinned.c"
fi
# The licence of the grammar, for a fixture that copies its grammar.json.
for f in LICENSE LICENSE.md LICENSE.txt; do
  if [[ -f "$REPO/$f" ]]; then
    cp "$REPO/$f" "$DEST/LICENSE"
    break
  fi
done

# generate <version> <output file> [flags...]: one unmodified generator run.
generate() {
  local version="$1" outfile="$2"
  shift 2
  local bin out
  bin="$(cli "$version")"
  out="$WORK/gen-$version-$(basename "$outfile" .c)"
  if ! (cd "$GRAMMAR_ROOT" && "$bin" generate --abi "$ABI" "$@" -o "$out" "$SRC/grammar.json") >"$WORK/gen.log" 2>&1; then
    local msg
    msg="$(tr '\n' ' ' <"$WORK/gen.log" | cut -c1-400)"
    printf '%s\n' "$msg" >"$WORK/last-generate-error.txt"
    echo "GENERATE-FAILED $NAME $version $* : $msg"
    return 1
  fi
  cp "$out/parser.c" "$DEST/$outfile"
  if [[ "$outfile" == parser.c ]]; then
    cp "$out/tree_sitter/parser.h" "$DEST/tree_sitter/parser.h"
  fi
}

# A main generator rejection is not a reference failure for the census: the
# pinned grammar.json stays in $DEST/src and the generator's message in
# $DEST/generator-error.txt, so the census driver can ask the port alone
# whether it also rejects the grammar (TestCensusPortOnly).
GENERATOR_FAILED=0
if ! generate "$MAIN_CLI" parser.c; then
  GENERATOR_FAILED=1
  if [[ -f "$WORK/last-generate-error.txt" ]]; then
    cp "$WORK/last-generate-error.txt" "$DEST/generator-error.txt"
  fi
fi
if [[ "$GENERATOR_FAILED" != 1 && "$PINNED_PARSER" == generated ]]; then
  cp "$DEST/parser.c" "$DEST/parser-pinned.c"
  # The node types file in the repository came from an older generator and
  # lists tokens that the newest one leaves out; the oracle is the newest.
  cp "$WORK/gen-$MAIN_CLI-parser/node-types.json" "$DEST/src/node-types.json"
fi
if [[ "$GENERATOR_FAILED" != 1 && "$NODE_TYPES_GENERATED" == 1 && "$PINNED_PARSER" != generated ]]; then
  cp "$WORK/gen-$MAIN_CLI-parser/node-types.json" "$DEST/src/node-types.json"
fi
if [[ "$GENERATOR_FAILED" != 1 ]]; then
  generate "$MAIN_CLI" parser-noopt.c --disable-optimizations || true
  for v in "${ALSO_CLI[@]}"; do
    generate "$v" "parser-$v.c" || true
  done
fi

{
  echo "grammar $NAME"
  echo "repo $URL"
  echo "commit $COMMIT"
  echo "abi $ABI"
  if [[ -n "$PINNED_ABI" && -n "$MIN_ABI" && "$PINNED_ABI" -lt "$MIN_ABI" ]]; then
    echo "abi-pinned $PINNED_ABI"
  fi
  echo "pinned-parser $PINNED_PARSER"
  if [[ "$NODE_TYPES_GENERATED" == 1 ]]; then
    echo "node-types generated"
  fi
  if [[ -f "$DEST/generator-error.txt" ]]; then
    echo "generator-error $(cat "$DEST/generator-error.txt")"
  fi
  for v in "$MAIN_CLI" "${ALSO_CLI[@]}"; do
    echo "cli $v $("$(cli "$v")" --version)"
  done
  (cd "$DEST" && find . -type f ! -name MANIFEST | LC_ALL=C sort | xargs sha256sum)
} >"$DEST/MANIFEST"

if [[ "$GENERATOR_FAILED" == 1 ]]; then
  # Exit 0: the census driver keys on generator-error.txt, not on this
  # status, and fetch failures above still exit 1 as reference-error.
  echo "reference set: $DEST (generator rejected the grammar)"
  exit 0
fi

# Quick verdict; cgo_harness/tablebuild_ref_c_test.go names the first table
# that differs. The first line is the version comment when there is one.
strip_version() {
  sed '1{/^\/\* Automatically @\{0,1\}generated by tree-sitter/d;}' "$1"
}
for f in "$DEST"/parser.c "$DEST"/parser-[0-9]*.c; do
  [[ -f "$f" ]] || continue
  if cmp -s <(strip_version "$DEST/parser-pinned.c") <(strip_version "$f"); then
    echo "ELIGIBILITY $NAME $(basename "$f") equal to pinned apart from the version comment"
  else
    echo "ELIGIBILITY $NAME $(basename "$f") differs from pinned"
  fi
done
echo "reference set: $DEST"
