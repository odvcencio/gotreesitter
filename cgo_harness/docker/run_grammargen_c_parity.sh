#!/usr/bin/env bash
#
# Run grammargen-vs-C parity tests inside a Docker container with bounded
# memory and CPU to prevent OOM blowups from large grammar generation or GLR
# stack explosions.
#
# Usage:
#   cgo_harness/docker/run_grammargen_c_parity.sh [OPTIONS]
#
# Options:
#   --memory MEM       Container memory limit (default: 8g)
#   --cpus N           CPU limit (default: 4)
#   --pids N           PID limit (default: 4096)
#   --max-cases N      Max corpus samples per grammar (default: unset; the
#                     test itself falls back to each grammar's pinned
#                     max_cases in grammargen_cgo_parity_floors.json, or 20
#                     if that grammar has none). Passing --max-cases always
#                     overrides the floor for every grammar in this run.
#   --max-bytes N      Max sample size in bytes (default: 262144)
#   --langs LANGS      Comma-separated language filter (default: all)
#   --generate-timeout DURATION
#                     Override per-grammar grammargen generation timeout
#   --ratchet-update   Write ratchet floor file after run
#   --label LABEL      Label for output directory
#   --timeout MINS     Test timeout in minutes (default: 45)
#   --gomaxprocs N     Export GOMAXPROCS inside the container
#   --goflags VALUE    Export GOFLAGS inside the container (for example: -p=1)
#   --src-dir DIR      Source directory (default: repo root)
#   --seed-dir DIR     Optional host seed dir copied into /grammar_parity
#   --offline          Do not clone missing grammar repos inside the container
#   --no-build         Skip docker image build
#   --self-test        Run completion-checker self-test (no Docker) and exit
#
set -euo pipefail

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname "${BASH_SOURCE[0]}")" >/dev/null && pwd)"
REPO_ROOT="$(CDPATH= cd -- "$SCRIPT_DIR/../.." >/dev/null && pwd)"
# shellcheck source=./ownership_fixup.sh
source "$SCRIPT_DIR/ownership_fixup.sh"

# Defaults.
MEMORY="8g"
CPUS="4"
PIDS="4096"
# Empty by default: leaving GTS_GRAMMARGEN_CGO_MAX_CASES unset lets the test
# read each grammar's own max_cases from grammargen_cgo_parity_floors.json
# (falling back to 20 for a grammar with no pinned value), instead of forcing
# every grammar in the run down to one global number that can be lower than
# a specific grammar's floor was captured with.
MAX_CASES=""
MAX_BYTES="262144"
LANGS=""
GENERATE_TIMEOUT=""
RATCHET_UPDATE=""
LABEL=""
TIMEOUT_MINS="45"
SRC_DIR="$REPO_ROOT"
SEED_DIR=""
OFFLINE=0
BUILD_IMAGE=1
GOMAXPROCS_VALUE=""
GOFLAGS_VALUE=""
SELF_TEST=0


# check_grammargen_cgo_completion succeeds only when the top-level test ran
# and passed, no mandatory test or requested subtest skipped or failed, a
# GRAMMARGEN-CGO COMPLETED line is present without duplicates, and (for an
# explicit --langs list) every requested language completed.
check_grammargen_cgo_completion() {
    local log_file="$1"
    local langs_csv="$2"
    if [[ ! -f "$log_file" ]]; then
        echo "completion check: log file missing: $log_file" >&2
        return 1
    fi
    if ! grep -Eq '^=== RUN[[:space:]]+TestGrammargenCGOParity[[:space:]]*$' "$log_file"; then
        echo "completion check: top-level TestGrammargenCGOParity did not run (unmatched pattern?)" >&2
        return 1
    fi
    if grep -Eq '^--- (SKIP|FAIL): TestGrammargenCGOParity([[:space:](]|$)' "$log_file"; then
        echo "completion check: mandatory test was skipped or failed" >&2
        return 1
    fi
    if ! grep -Eq '^--- PASS: TestGrammargenCGOParity[[:space:]]*\(' "$log_file"; then
        echo "completion check: top-level TestGrammargenCGOParity did not pass" >&2
        return 1
    fi
    local completed_line
    completed_line="$(grep -F 'GRAMMARGEN-CGO COMPLETED:' "$log_file" | tail -1 || true)"
    if [[ -z "$completed_line" ]]; then
        echo "completion check: no GRAMMARGEN-CGO COMPLETED line (zero completed comparisons?)" >&2
        return 1
    fi
    local completed_csv="${completed_line##*GRAMMARGEN-CGO COMPLETED:}"
    completed_csv="$(printf '%s' "$completed_csv" | tr -d '[:space:]')"
    if [[ -z "$completed_csv" ]]; then
        echo "completion check: GRAMMARGEN-CGO COMPLETED line names no languages" >&2
        return 1
    fi
    local -a completed_arr=()
    IFS=',' read -r -a completed_arr <<< "$completed_csv"
    local -A seen_completed=()
    local lang
    for lang in "${completed_arr[@]}"; do
        if [[ -z "$lang" ]]; then
            echo "completion check: malformed GRAMMARGEN-CGO COMPLETED line: $completed_csv" >&2
            return 1
        fi
        if [[ -n "${seen_completed[$lang]:-}" ]]; then
            echo "completion check: duplicate completed target: $lang" >&2
            return 1
        fi
        seen_completed["$lang"]=1
    done
    if [[ -n "$langs_csv" ]]; then
        local cleaned_csv="${langs_csv//[[:space:]]/}"
        local -a requested_arr=()
        IFS=',' read -r -a requested_arr <<< "$cleaned_csv"
        if [[ "${#completed_arr[@]}" -ne "${#requested_arr[@]}" ]]; then
            echo "completion check: completed (${completed_csv}) does not match requested (${langs_csv})" >&2
            return 1
        fi
        for lang in "${requested_arr[@]}"; do
            if [[ -z "${seen_completed[$lang]:-}" ]]; then
                echo "completion check: requested target $lang did not complete" >&2
                return 1
            fi
            if ! grep -Eq -- "^[[:space:]]*--- PASS: TestGrammargenCGOParity/$lang([[:space:](]|$)" "$log_file"; then
                echo "completion check: no PASS line for requested target $lang" >&2
                return 1
            fi
            if grep -Eq -- "^[[:space:]]*--- (SKIP|FAIL): TestGrammargenCGOParity/$lang([[:space:](]|$)" "$log_file"; then
                echo "completion check: requested target $lang was skipped or failed" >&2
                return 1
            fi
        done
    else
        if ! grep -Eq -- '^[[:space:]]*--- PASS: TestGrammargenCGOParity/' "$log_file"; then
            echo "completion check: no subtest completed a comparison" >&2
            return 1
        fi
    fi
    return 0
}

grammargen_cgo_self_test() {
    local tmp_dir failed=0
    tmp_dir="$(mktemp -d)"
    cat > "$tmp_dir/completed.log" <<'LOG'
=== RUN   TestGrammargenCGOParity
=== RUN   TestGrammargenCGOParity/c
    parity_grammargen_cgo_test.go:1: GRAMMARGEN-CGO COMPLETED: c
    --- PASS: TestGrammargenCGOParity/c (0.01s)
--- PASS: TestGrammargenCGOParity (0.02s)
LOG
    cat > "$tmp_dir/default.log" <<'LOG'
=== RUN   TestGrammargenCGOParity
=== RUN   TestGrammargenCGOParity/cobol
    parity_grammargen_cgo_test.go:1: GRAMMARGEN-CGO COMPLETED: cobol
    --- PASS: TestGrammargenCGOParity/cobol (0.01s)
--- PASS: TestGrammargenCGOParity (0.02s)
LOG
    cat > "$tmp_dir/prefix.log" <<'LOG'
=== RUN   TestGrammargenCGOParity
=== RUN   TestGrammargenCGOParity/cobol
    parity_grammargen_cgo_test.go:1: GRAMMARGEN-CGO COMPLETED: c
    --- PASS: TestGrammargenCGOParity/cobol (0.01s)
--- PASS: TestGrammargenCGOParity (0.02s)
LOG
    cat > "$tmp_dir/skipped.log" <<'LOG'
=== RUN   TestGrammargenCGOParity
=== RUN   TestGrammargenCGOParity/c
    --- SKIP: TestGrammargenCGOParity/c (0.00s)
--- PASS: TestGrammargenCGOParity (0.02s)
LOG
    cat > "$tmp_dir/unmatched.log" <<'LOG'
testing: warning: no tests to run
PASS
ok  \tgithub.com/odvcencio/gotreesitter/cgo_harness\t0.001s
LOG
    cat > "$tmp_dir/zero.log" <<'LOG'
=== RUN   TestGrammargenCGOParity
--- PASS: TestGrammargenCGOParity (0.00s)
PASS
LOG
    if ! check_grammargen_cgo_completion "$tmp_dir/completed.log" "c"; then
        echo "self-test FAIL: completed fixture rejected" >&2
        failed=1
    fi
    if ! check_grammargen_cgo_completion "$tmp_dir/default.log" ""; then
        echo "self-test FAIL: default-selection fixture rejected" >&2
        failed=1
    fi
    if check_grammargen_cgo_completion "$tmp_dir/prefix.log" "c"; then
        echo "self-test FAIL: prefix-only PASS fixture accepted" >&2
        failed=1
    fi
    if check_grammargen_cgo_completion "$tmp_dir/skipped.log" "c"; then
        echo "self-test FAIL: skipped fixture accepted" >&2
        failed=1
    fi
    if check_grammargen_cgo_completion "$tmp_dir/unmatched.log" "c"; then
        echo "self-test FAIL: unmatched fixture accepted" >&2
        failed=1
    fi
    if check_grammargen_cgo_completion "$tmp_dir/zero.log" "c"; then
        echo "self-test FAIL: zero-comparison fixture accepted" >&2
        failed=1
    fi
    if check_grammargen_cgo_completion "$tmp_dir/completed.log" "c,cobol"; then
        echo "self-test FAIL: one-of-two completed fixture accepted" >&2
        failed=1
    fi
    # Finding 39: a relative GTS_CPARITY_OUT_ROOT must be canonicalized
    # to an absolute path before it reaches the Docker mounts. The stub
    # docker records its argv and exits 42, so the nested run fails fast.
    local rel_work="$tmp_dir/rel_work"
    local rel_stub_bin="$tmp_dir/rel_bin"
    local rel_capture="$tmp_dir/docker_capture.txt"
    local rel_rc=0
    mkdir -p "$rel_work" "$rel_stub_bin"
    printf '#!/usr/bin/env bash\necho "$*" >> "%s"\nexit 42\n' "$rel_capture" > "$rel_stub_bin/docker"
    chmod +x "$rel_stub_bin/docker"
    set +e
    (
        cd "$rel_work" || exit 1
        GTS_CPARITY_OUT_ROOT="rel_out" PATH="$rel_stub_bin:$PATH" bash "$SCRIPT_DIR/run_grammargen_c_parity.sh" --no-build --langs c >/dev/null 2>&1
    )
    rel_rc=$?
    set -e
    if [[ "$rel_rc" != "42" ]] || ! grep -Fq -- "-v $rel_work/rel_out/" "$rel_capture" 2>/dev/null; then
        echo "self-test FAIL: relative GTS_CPARITY_OUT_ROOT was not canonicalized to $rel_work/rel_out (rc=$rel_rc): $(cat "$rel_capture" 2>/dev/null || true)" >&2
        failed=1
    fi
    if grep -Fq -- "-v rel_out/" "$rel_capture" 2>/dev/null; then
        echo "self-test FAIL: relative GTS_CPARITY_OUT_ROOT reached a Docker mount: $(cat "$rel_capture" 2>/dev/null || true)" >&2
        failed=1
    fi
    rm -rf "$tmp_dir"
    if [[ "$failed" == "0" ]]; then
        echo "grammargen-c-parity self-test: PASS"
    fi
    return "$failed"
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --memory)      MEMORY="$2"; shift 2 ;;
        --cpus)        CPUS="$2"; shift 2 ;;
        --pids)        PIDS="$2"; shift 2 ;;
        --max-cases)   MAX_CASES="$2"; shift 2 ;;
        --max-bytes)   MAX_BYTES="$2"; shift 2 ;;
        --langs)       LANGS="$2"; shift 2 ;;
        --generate-timeout) GENERATE_TIMEOUT="$2"; shift 2 ;;
        --ratchet-update) RATCHET_UPDATE="1"; shift ;;
        --label)       LABEL="$2"; shift 2 ;;
        --timeout)     TIMEOUT_MINS="$2"; shift 2 ;;
        --gomaxprocs)  GOMAXPROCS_VALUE="$2"; shift 2 ;;
        --goflags)     GOFLAGS_VALUE="$2"; shift 2 ;;
        --src-dir)     SRC_DIR="$2"; shift 2 ;;
        --seed-dir)    SEED_DIR="$2"; shift 2 ;;
        --offline)     OFFLINE=1; shift ;;
        --no-build)    BUILD_IMAGE=0; shift ;;
        --self-test)   SELF_TEST=1; shift ;;
        *) echo "Unknown option: $1" >&2; exit 1 ;;
    esac
done

if [[ "$SELF_TEST" == "1" ]]; then
    grammargen_cgo_self_test
    exit $?
fi

# 2032-1: a ratchet update must name its targets explicitly. Without
# --langs the Go test would default to the whole grammar table, including
# grammars this runner never clones, and could publish nothing.
if [[ -n "$RATCHET_UPDATE" && -z "$LANGS" ]]; then
    echo "--ratchet-update requires an explicit --langs <lang>[,<lang>...] list" >&2
    exit 2
fi

IMAGE_TAG="gotreesitter-grammargen-cparity:latest"
TIMESTAMP="$(date +%Y%m%d_%H%M%S)"
# GTS_CPARITY_OUT_ROOT lets callers (e.g. the focus-targets self-test)
# redirect output to a private root instead of the shared harness_out.
CPARITY_OUT_ROOT="${GTS_CPARITY_OUT_ROOT:-$REPO_ROOT/harness_out/grammargen_cparity}"
CPARITY_OUT_ROOT="${CPARITY_OUT_ROOT/#\~/$HOME}"
mkdir -p "$CPARITY_OUT_ROOT"
CPARITY_OUT_ROOT="$(CDPATH= cd -- "$CPARITY_OUT_ROOT" >/dev/null && pwd)"
OUT_DIR="$CPARITY_OUT_ROOT/${TIMESTAMP}"
if [[ -n "$LABEL" ]]; then
    OUT_DIR="${OUT_DIR}-${LABEL}"
fi
mkdir -p "$OUT_DIR"

echo "=== grammargen C parity test ==="
echo "  memory:     $MEMORY"
echo "  cpus:       $CPUS"
echo "  pids:       $PIDS"
echo "  max_cases:  ${MAX_CASES:-per-grammar floor, else 20}"
echo "  max_bytes:  $MAX_BYTES"
echo "  langs:      ${LANGS:-all}"
echo "  generate_timeout: ${GENERATE_TIMEOUT:-per-grammar default}"
echo "  ratchet:    ${RATCHET_UPDATE:-no}"
echo "  timeout:    ${TIMEOUT_MINS}m"
echo "  gomaxprocs: ${GOMAXPROCS_VALUE:-inherit}"
echo "  goflags:    ${GOFLAGS_VALUE:-inherit}"
echo "  trace_phases: ${GTS_GRAMMARGEN_TRACE_PHASES:-unset}"
echo "  glr_v2_pending_parents: ${GOT_GLR_V2_PENDING_PARENTS:-unset}"
echo "  glr_v2_compact_full_leaves: ${GOT_GLR_V2_COMPACT_FULL_LEAVES:-unset}"
echo "  offline:    $OFFLINE"
echo "  seed dir:   ${SEED_DIR:-none}"
echo "  output:     $OUT_DIR"
echo ""

# Build docker image.
if [[ "$BUILD_IMAGE" == "1" ]]; then
    echo "--- Building Docker image ---"
    docker build -t "$IMAGE_TAG" -f "$SCRIPT_DIR/Dockerfile" "$SCRIPT_DIR" 2>&1 | tail -5
fi

SRC_DIR="${SRC_DIR/#\~/$HOME}"
SRC_DIR="$(CDPATH= cd -- "$SRC_DIR" >/dev/null && pwd)"

SEED_MOUNT_ARGS=()
if [[ -n "$SEED_DIR" ]]; then
    SEED_DIR="${SEED_DIR/#\~/$HOME}"
    if [[ ! -d "$SEED_DIR" ]]; then
        echo "seed dir does not exist: $SEED_DIR" >&2
        exit 1
    fi
    SEED_DIR="$(CDPATH= cd -- "$SEED_DIR" >/dev/null && pwd)"
    SEED_MOUNT_ARGS=(-v "$SEED_DIR:/seed:ro")
fi

# Build env vars for the container.
# When ratchet update is requested, redirect floors to /out so it persists
# (the source tree is mounted read-only).
FLOORS_PATH="/src/cgo_harness/testdata/grammargen_cgo_parity_floors.json"
if [[ -n "$RATCHET_UPDATE" ]]; then
    FLOORS_PATH="/out/grammargen_cgo_parity_floors.json"
    # Seed from existing floors if available.
    if [[ -f "$SRC_DIR/cgo_harness/testdata/grammargen_cgo_parity_floors.json" ]]; then
        cp "$SRC_DIR/cgo_harness/testdata/grammargen_cgo_parity_floors.json" "$OUT_DIR/grammargen_cgo_parity_floors.json"
    fi
fi

ENV_ARGS=(
    -e "GTS_GRAMMARGEN_CGO_ENABLE=1"
    -e "GTS_GRAMMARGEN_CGO_ROOT=/tmp/grammar_parity"
    -e "GTS_PARITY_REPO_ROOT=/tmp/grammar_parity"
    -e "GTS_GRAMMARGEN_CGO_MAX_BYTES=$MAX_BYTES"
    -e "GTS_GRAMMARGEN_CGO_FLOORS_PATH=$FLOORS_PATH"
)
# Only force GTS_GRAMMARGEN_CGO_MAX_CASES when the caller passed --max-cases.
# Leaving it unset lets the test resolve each grammar's own floor-pinned
# max_cases; forcing a global default here would override that per-grammar
# value for every grammar in the run.
if [[ -n "$MAX_CASES" ]]; then
    ENV_ARGS+=(-e "GTS_GRAMMARGEN_CGO_MAX_CASES=$MAX_CASES")
fi
if [[ -n "$LANGS" ]]; then
    ENV_ARGS+=(-e "GTS_GRAMMARGEN_CGO_LANGS=$LANGS")
fi
if [[ -n "$GENERATE_TIMEOUT" ]]; then
    ENV_ARGS+=(-e "GTS_GRAMMARGEN_CGO_GENERATE_TIMEOUT=$GENERATE_TIMEOUT")
fi
if [[ -n "$RATCHET_UPDATE" ]]; then
    ENV_ARGS+=(-e "GTS_GRAMMARGEN_CGO_RATCHET_UPDATE=1")
fi
if [[ -n "$GOMAXPROCS_VALUE" ]]; then
    ENV_ARGS+=(-e "GOMAXPROCS=$GOMAXPROCS_VALUE")
fi
if [[ -n "$GOFLAGS_VALUE" ]]; then
    ENV_ARGS+=(-e "GOFLAGS=$GOFLAGS_VALUE")
fi
if [[ -n "${GTS_GRAMMARGEN_TRACE_PHASES:-}" ]]; then
    ENV_ARGS+=(-e "GTS_GRAMMARGEN_TRACE_PHASES=$GTS_GRAMMARGEN_TRACE_PHASES")
fi
if [[ -n "${GOT_GLR_V2_PENDING_PARENTS:-}" ]]; then
    ENV_ARGS+=(-e "GOT_GLR_V2_PENDING_PARENTS=$GOT_GLR_V2_PENDING_PARENTS")
fi
if [[ -n "${GOT_GLR_V2_COMPACT_FULL_LEAVES:-}" ]]; then
    ENV_ARGS+=(-e "GOT_GLR_V2_COMPACT_FULL_LEAVES=$GOT_GLR_V2_COMPACT_FULL_LEAVES")
fi

read -r -d '' CONTAINER_CMD <<EOF || true
set -euo pipefail
export PATH=/usr/local/go/bin:\$PATH

LOCK_FILE="/src/grammars/languages.lock"
GRAMMAR_ROOT="/tmp/grammar_parity"
SEED_DIR_IN_CONTAINER="/seed"
OFFLINE_MODE="$OFFLINE"
LANG_FILTER="${LANGS}"

mkdir -p "\$GRAMMAR_ROOT"

copy_seed_dir() {
    if [[ ! -d "\$SEED_DIR_IN_CONTAINER" ]]; then
        return
    fi
    shopt -s nullglob
    for src in "\$SEED_DIR_IN_CONTAINER"/*; do
        if [[ ! -d "\$src" ]]; then
            continue
        fi
        local name
        name="\$(basename "\$src")"
        rm -rf "\$GRAMMAR_ROOT/\$name"
        cp -a "\$src" "\$GRAMMAR_ROOT/\$name"
        chown -R root:root "\$GRAMMAR_ROOT/\$name" 2>/dev/null || true
    done
    shopt -u nullglob
}

canonical_lock_name() {
    case "\$1" in
        gitcommit_gbprod) echo "gitcommit" ;;
        *) echo "\$1" ;;
    esac
}

root_dir_for_lang() {
    case "\$1" in
        gitcommit) echo "gitcommit_gbprod" ;;
        gitcommit_gbprod) echo "gitcommit_gbprod" ;;
        tsx|typescript) echo "typescript" ;;
        markdown|markdown_inline) echo "markdown" ;;
        xml|dtd) echo "xml" ;;
        php) echo "php" ;;
        ocaml) echo "ocaml" ;;
        csv) echo "csv" ;;
        *) echo "\$1" ;;
    esac
}

lock_repo_url() {
    local lock_name="\$1"
    awk -v target="\$lock_name" '\$1 == target && \$1 !~ /^#/ { print \$2; exit }' "\$LOCK_FILE"
}

lock_repo_commit() {
    local lock_name="\$1"
    awk -v target="\$lock_name" '\$1 == target && \$1 !~ /^#/ { print \$3; exit }' "\$LOCK_FILE"
}

clone_or_update_repo() {
    local lang_name="\$1"
    local lock_name root_dir url commit dest

    lock_name="\$(canonical_lock_name "\$lang_name")"
    root_dir="\$(root_dir_for_lang "\$lang_name")"
    url="\$(lock_repo_url "\$lock_name")"
    commit="\$(lock_repo_commit "\$lock_name")"
    dest="\$GRAMMAR_ROOT/\$root_dir"

    if [[ -z "\$url" || -z "\$commit" ]]; then
        echo "missing languages.lock entry for \$lock_name" >&2
        exit 2
    fi

    if [[ -d "\$dest/.git" ]]; then
        if [[ "\$OFFLINE_MODE" == "1" ]]; then
            return
        fi
        git config --global --add safe.directory "\$dest" >/dev/null 2>&1 || true
        if git -C "\$dest" cat-file -e "\$commit^{commit}" >/dev/null 2>&1; then
            git -C "\$dest" checkout --detach "\$commit" >/dev/null 2>&1
            return
        fi
        git -C "\$dest" fetch --depth=1 origin "\$commit" >/dev/null 2>&1
        git -C "\$dest" checkout --detach "\$commit" >/dev/null 2>&1
        return
    fi

    if [[ "\$OFFLINE_MODE" == "1" ]]; then
        echo "missing seeded repo for \$lang_name at \$dest and --offline is set" >&2
        exit 2
    fi

    rm -rf "\$dest"
    git clone --depth=1 "\$url" "\$dest" >/dev/null 2>&1
    git -C "\$dest" fetch --depth=1 origin "\$commit" >/dev/null 2>&1
    git -C "\$dest" checkout --detach "\$commit" >/dev/null 2>&1
}

default_langs=(
	json json5 css html graphql toml yaml ini hcl nix sql make scala gomod go
    javascript typescript tsx
    c c_sharp cobol
    csv diff gitcommit dot ron proto comment pem dockerfile gitattributes jq
    regex eds eex todotxt git_rebase gitignore git_config forth cpon scheme
    textproto promql jsdoc properties requirements ssh_config corn
)

declare -A seen_roots=()
required_langs=()
if [[ -n "\$LANG_FILTER" ]]; then
    IFS=',' read -r -a required_langs <<< "\$LANG_FILTER"
else
    required_langs=("\${default_langs[@]}")
fi

copy_seed_dir

for lang in "\${required_langs[@]}"; do
    lang="\${lang//[[:space:]]/}"
    if [[ -z "\$lang" ]]; then
        continue
    fi
    root_dir="\$(root_dir_for_lang "\$lang")"
    if [[ -n "\${seen_roots[\$root_dir]:-}" ]]; then
        continue
    fi
    seen_roots["\$root_dir"]=1
    clone_or_update_repo "\$lang"
done

cd /src/cgo_harness

echo "=== container start: \$(date -Iseconds) ===" | tee /out/container.log

go test . \
    -tags treesitter_c_parity \
    -run "^TestGrammargenCGOParity\$" \
    -count=1 \
    -v \
    -timeout ${TIMEOUT_MINS}m \
    2>&1 | tee -a /out/container.log

EXIT_CODE=\${PIPESTATUS[0]}

echo "" >> /out/container.log
echo "=== container end: \$(date -Iseconds) exit=\$EXIT_CODE ===" >> /out/container.log

if [[ -f /src/cgo_harness/testdata/grammargen_cgo_parity_floors.json ]]; then
    cp /src/cgo_harness/testdata/grammargen_cgo_parity_floors.json /out/floors_baseline.json 2>/dev/null || true
fi

exit \$EXIT_CODE
EOF

echo "--- Running tests in container ---"
set +e
docker run \
    --rm \
    --memory="$MEMORY" \
    --cpus="$CPUS" \
    --pids-limit="$PIDS" \
    --memory-swap="$MEMORY" \
    --oom-kill-disable=false \
    -v "$SRC_DIR:/src:ro" \
    -v "$OUT_DIR:/out" \
    --mount type=volume,src=gotreesitter-go-mod-cache,dst=/go/pkg/mod \
    --mount type=volume,src=gotreesitter-go-build-cache,dst=/root/.cache/go-build \
    "${SEED_MOUNT_ARGS[@]}" \
    "${ENV_ARGS[@]}" \
    "$IMAGE_TAG" \
    bash -c "$CONTAINER_CMD"
CONTAINER_EXIT=$?
set -e

# The container runs as root, so everything it wrote under the mounted output
# folder belongs to root on the host. Return it to the host user. The source
# and seed folders are read-only and need no repair.
OWNERSHIP_FIXUP="skipped"
if [[ "$(id -u)" != "0" ]]; then
    # shellcheck disable=SC2034 # read by gts_fixup_ownership
    GTS_FIXUP_MOUNT_ARGS=(--mount "type=bind,src=$OUT_DIR,dst=/out")
    # shellcheck disable=SC2034 # read by gts_fixup_ownership
    GTS_FIXUP_PATHS=(/out)
    if gts_fixup_ownership "$IMAGE_TAG" "$(id -u)" "$(id -g)" "$OUT_DIR/ownership_fixup.log" ""; then
        OWNERSHIP_FIXUP="ok"
    else
        OWNERSHIP_FIXUP="failed"
        echo "ownership fixup failed; see $OUT_DIR/ownership_fixup.log" >&2
    fi
fi

# A zero container exit is not enough: an explicit target that skipped
# inside the test must not report success.
if [[ "$CONTAINER_EXIT" == "0" ]]; then
    if ! check_grammargen_cgo_completion "$OUT_DIR/container.log" "$LANGS"; then
        echo "error: grammargen C parity did not complete every requested target; treating the zero exit as failure" >&2
        CONTAINER_EXIT=1
    fi
fi

# Save metadata.
cat > "$OUT_DIR/metadata.txt" <<EOF
timestamp: $TIMESTAMP
memory: $MEMORY
cpus: $CPUS
pids: $PIDS
max_cases: ${MAX_CASES:-per-grammar floor, else 20}
max_bytes: $MAX_BYTES
langs: ${LANGS:-all}
generate_timeout: ${GENERATE_TIMEOUT:-per-grammar default}
ratchet_update: ${RATCHET_UPDATE:-no}
timeout_mins: $TIMEOUT_MINS
gomaxprocs: ${GOMAXPROCS_VALUE:-inherit}
goflags: ${GOFLAGS_VALUE:-inherit}
glr_v2_pending_parents: ${GOT_GLR_V2_PENDING_PARENTS:-unset}
glr_v2_compact_full_leaves: ${GOT_GLR_V2_COMPACT_FULL_LEAVES:-unset}
offline: $OFFLINE
seed_dir: ${SEED_DIR:-none}
exit_code: $CONTAINER_EXIT
ownership_fixup: $OWNERSHIP_FIXUP
EOF

echo ""
echo "=== Done (exit=$CONTAINER_EXIT) ==="
echo "  Output: $OUT_DIR"
echo "  Log:    $OUT_DIR/container.log"

exit "$CONTAINER_EXIT"
