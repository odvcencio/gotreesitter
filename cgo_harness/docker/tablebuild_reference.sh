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
# records node-types generated); a verified main generator rejection
# (CLI exit 1 carrying the canonical "Error when generating parser"
# diagnostic) is preserved as generator-error.txt plus the pinned
# grammar.json, for the census driver's port-only comparison
# (TestCensusPortOnly); a generator panic (CLI exit 101 whose log
# contains "panicked at") is preserved the same way, with the marker
# prefixed "generator-panic: " (generate returns 3 for it). Every
# other failure exits 1 as a reference error.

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
    return 1
  fi
  echo "$bin"
}

read -r URL COMMIT SUBDIR < <(awk -v n="$NAME" '$1 == n { print $2, $3, ($4 == "" ? "src" : $4); exit }' "$LOCK_FILE")
if [[ -z "${URL:-}" || -z "${COMMIT:-}" ]]; then
  echo "no pinned entry for $NAME in $LOCK_FILE" >&2
  exit 1
fi
# Clear only the stale rejection marker before fetching, so a failed
# fetch cannot leave a previous run's generator-error.txt marker
# behind. The previous reference set itself is preserved until a
# fully validated replacement is built in a fresh staging directory
# and published over it (publish_reference below); a failed fetch or
# a failed build must not destroy a usable reference set.
DEST="$OUT_ROOT/$NAME"
if [[ -L "$DEST" ]]; then
  echo "reference destination $DEST is a symlink; refusing to follow it during cleanup" >&2
  exit 1
fi
if [[ -d "$DEST" ]]; then
  rm -f -- "$DEST/generator-error.txt"
fi

WORK="$(mktemp -d)"
mkdir -p "$OUT_ROOT"
STAGE_PARENT="$(mktemp -d "$OUT_ROOT/.replacement.XXXXXXXX")"
BUILD_DEST="$STAGE_PARENT/$NAME"
trap 'rm -rf -- "$WORK" "$STAGE_PARENT"' EXIT

# publish_reference: replace the destination with the validated staging
# build. Only called after the staging MANIFEST passes validation.
publish_reference() {
  rm -rf -- "$DEST"
  mv -- "$BUILD_DEST" "$DEST"
}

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

mkdir -p "$BUILD_DEST/src" "$BUILD_DEST/tree_sitter"
cp "$SRC/grammar.json" "$BUILD_DEST/src/"
if [[ "$NODE_TYPES_GENERATED" != 1 ]]; then
  cp "$SRC/node-types.json" "$BUILD_DEST/src/"
fi
if [[ "$PINNED_PARSER" == committed ]]; then
  cp "$SRC/parser.c" "$BUILD_DEST/parser-pinned.c"
fi
# The licence of the grammar, for a fixture that copies its grammar.json.
for f in LICENSE LICENSE.md LICENSE.txt; do
  if [[ -f "$REPO/$f" ]]; then
    cp "$REPO/$f" "$BUILD_DEST/LICENSE"
    break
  fi
done

# generate <version> <output file> [flags...]: one unmodified generator run.
# Returns 0 on success, 2 on a verified grammar rejection (the CLI ran,
# exited 1, and its diagnostic carries the canonical "Error when
# generating parser" message), 3 on a verified generator panic (the CLI
# exited 101 and its log contains "panicked at"), and 1 on any other failure (missing CLI,
# signal, timeout-shaped or unknown exit, failed copy), which callers
# must treat as infrastructure failure. Callers test this function's
# status, so shell errexit is suppressed inside it: every step that can
# fail is checked explicitly.
generate() {
  local version="$1" outfile="$2"
  shift 2
  local bin out status
  if ! bin="$(cli "$version")"; then
    return 1
  fi
  out="$WORK/gen-$version-$(basename "$outfile" .c)"
  status=0
  (cd "$GRAMMAR_ROOT" && "$bin" generate --abi "$ABI" "$@" -o "$out" "$SRC/grammar.json") >"$WORK/gen.log" 2>&1 || status=$?
  if [[ "$status" -ne 0 ]]; then
    local msg
    msg="$(tr '\n' ' ' <"$WORK/gen.log" | cut -c1-400)" || return 1
    if ! printf '%s\n' "$msg" >"$WORK/last-generate-error.txt"; then
      return 1
    fi
    echo "GENERATE-FAILED $NAME $version $* : $msg"
    if [[ "$status" -eq 1 ]] && grep -q "Error when generating parser" "$WORK/gen.log"; then
      if ! cp "$WORK/last-generate-error.txt" "$WORK/last-generate-rejection.txt"; then
        return 1
      fi
      return 2
    fi
    if [[ "$status" -eq 101 ]] && grep -q "panicked at" "$WORK/gen.log"; then
      if ! cp "$WORK/last-generate-error.txt" "$WORK/last-generate-panic.txt"; then
        return 1
      fi
      return 3
    fi
    return 1
  fi
  if ! cp "$out/parser.c" "$BUILD_DEST/$outfile"; then
    echo "GENERATE-INFRASTRUCTURE $NAME $version: copying $outfile failed" >&2
    return 1
  fi
  if [[ "$outfile" == parser.c ]]; then
    if ! cp "$out/tree_sitter/parser.h" "$BUILD_DEST/tree_sitter/parser.h"; then
      echo "GENERATE-INFRASTRUCTURE $NAME $version: copying tree_sitter/parser.h failed" >&2
      return 1
    fi
  fi
  return 0
}

# A verified main generator rejection or panic is not a reference failure for the
# census: the pinned grammar.json stays in $BUILD_DEST/src and the generator's
# message in $BUILD_DEST/generator-error.txt, so the census driver can ask the
# port alone whether it also rejects the grammar (TestCensusPortOnly).
# Any other main-generator failure is an infrastructure failure: exit 1
# here so the census rows reference-error.
GENERATOR_FAILED=0
main_status=0
generate "$MAIN_CLI" parser.c || main_status=$?
if [[ "$main_status" -eq 2 ]]; then
  GENERATOR_FAILED=1
  if [[ ! -f "$WORK/last-generate-rejection.txt" ]]; then
    echo "verified generator rejection without a diagnostic for $NAME" >&2
    exit 1
  fi
  if ! cp "$WORK/last-generate-rejection.txt" "$BUILD_DEST/generator-error.txt"; then
    echo "copying the generator diagnostic for $NAME failed" >&2
    exit 1
  fi
elif [[ "$main_status" -eq 3 ]]; then
  GENERATOR_FAILED=1
  if [[ ! -f "$WORK/last-generate-panic.txt" ]]; then
    echo "verified generator panic without a diagnostic for $NAME" >&2
    exit 1
  fi
  if ! { printf 'generator-panic: '; cat "$WORK/last-generate-panic.txt"; } >"$BUILD_DEST/generator-error.txt"; then
    echo "copying the generator panic for $NAME failed" >&2
    exit 1
  fi
elif [[ "$main_status" -ne 0 ]]; then
  echo "main generator run for $NAME failed with exit $main_status: not a verified grammar rejection" >&2
  exit 1
fi
if [[ "$GENERATOR_FAILED" != 1 && "$PINNED_PARSER" == generated ]]; then
  cp "$BUILD_DEST/parser.c" "$BUILD_DEST/parser-pinned.c" || { echo "copying parser.c to parser-pinned.c failed for $NAME" >&2; exit 1; }
  # The node types file in the repository came from an older generator and
  # lists tokens that the newest one leaves out; the oracle is the newest.
  cp "$WORK/gen-$MAIN_CLI-parser/node-types.json" "$BUILD_DEST/src/node-types.json" || { echo "copying generated node-types.json failed for $NAME" >&2; exit 1; }
fi
if [[ "$GENERATOR_FAILED" != 1 && "$NODE_TYPES_GENERATED" == 1 && "$PINNED_PARSER" != generated ]]; then
  cp "$WORK/gen-$MAIN_CLI-parser/node-types.json" "$BUILD_DEST/src/node-types.json" || { echo "copying generated node-types.json failed for $NAME" >&2; exit 1; }
fi
if [[ "$GENERATOR_FAILED" != 1 ]]; then
  # Auxiliary artifacts only: the main parser.c above is the census
  # reference, and a secondary run can legitimately fail (for example a
  # state-count limit without optimizations), so these stay tolerated.
  generate "$MAIN_CLI" parser-noopt.c --disable-optimizations || true
  for v in "${ALSO_CLI[@]}"; do
    generate "$v" "parser-$v.c" || true
  done
fi

# Resolve every CLI version up front: a missing executable or a failing
# --version is an infrastructure failure, not a manifest with an empty
# cli line.
CLI_MANIFEST_LINES=()
for v in "$MAIN_CLI" "${ALSO_CLI[@]}"; do
  if ! cli_bin="$(cli "$v")"; then
    exit 1
  fi
  if ! cli_version="$("$cli_bin" --version)"; then
    echo "tree-sitter CLI $v --version failed" >&2
    exit 1
  fi
  if [[ -z "$cli_version" ]]; then
    echo "tree-sitter CLI $v --version printed nothing" >&2
    exit 1
  fi
  CLI_MANIFEST_LINES+=("cli $v $cli_version")
done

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
  if [[ -f "$BUILD_DEST/generator-error.txt" ]]; then
    echo "generator-error $(cat "$BUILD_DEST/generator-error.txt")"
  fi
  printf '%s\n' "${CLI_MANIFEST_LINES[@]}"
  (cd "$BUILD_DEST" && find . -type f ! -name MANIFEST | LC_ALL=C sort | xargs sha256sum)
} >"$BUILD_DEST/MANIFEST"

# An invalid manifest is an infrastructure failure, never a reference set.
if [[ ! -s "$BUILD_DEST/MANIFEST" ]] ||
  ! grep -Fxq "grammar $NAME" "$BUILD_DEST/MANIFEST" ||
  ! grep -Fxq "abi $ABI" "$BUILD_DEST/MANIFEST"; then
  echo "invalid MANIFEST written for $NAME" >&2
  exit 1
fi
for manifest_line in "${CLI_MANIFEST_LINES[@]}"; do
  if ! grep -Fxq "$manifest_line" "$BUILD_DEST/MANIFEST"; then
    echo "invalid MANIFEST written for $NAME: missing '$manifest_line'" >&2
    exit 1
  fi
done
if [[ "$GENERATOR_FAILED" == 1 ]]; then
  if ! grep -q '^generator-error ' "$BUILD_DEST/MANIFEST"; then
    echo "invalid MANIFEST written for $NAME: missing generator-error line" >&2
    exit 1
  fi
elif ! grep -Fq './parser.c' "$BUILD_DEST/MANIFEST"; then
  echo "invalid MANIFEST written for $NAME: no parser.c entry" >&2
  exit 1
fi

if [[ "$GENERATOR_FAILED" == 1 ]]; then
  # Exit 0 only for a verified grammar rejection or panic (generate
  # returned 2 or 3 above): the census driver evaluates this status before reading
  # generator-error.txt, and every other failure exits 1 as
  # reference-error.
  publish_reference
  echo "reference set: $DEST (generator rejected the grammar)"
  exit 0
fi

publish_reference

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
