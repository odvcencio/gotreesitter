#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=./ownership_fixup.sh
source "$SCRIPT_DIR/ownership_fixup.sh"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
WORKTREE_PATH_GUARD="$SCRIPT_DIR/../../scripts/validate_worktree_path.sh"
OUT_ROOT="$REPO_ROOT/harness_out/docker"
LABEL=""

IMAGE_TAG="gotreesitter/cgo-harness:go1.25-local"
MEMORY_LIMIT="8g"
CPUS_LIMIT="4"
CONTAINER_HOSTNAME=""
# CPUSET_CPUS pins the container to a specific set of physical CPUs via
# docker's --cpuset-cpus. Pinning matters more than CFS quota for benchmark
# stability — without it, the kernel scheduler can move the container
# between cores, blowing cache state and producing 20-30% wall-time
# variance between otherwise identical runs. Empty = no pinning (legacy
# CFS-quota-only behavior).
CPUSET_CPUS=""
PIDS_LIMIT="4096"
GOMEMLIMIT_VALUE="${GOMEMLIMIT:-6GiB}"
GOFLAGS_VALUE="${GOFLAGS:--p=1}"
TEST_PARALLEL="1"
TEST_TIMEOUT="20m"
WALL_TIMEOUT=""
PARITY_PARALLEL="0"
C_REF_BUILD_JOBS="1"
C_REF_BUILD_JOBS_SET="0"
BUILD_ONLY=0
PARITY_RUN='^TestParityFreshParse$|^TestParityIncrementalParse$|^TestParityHasNoErrors$|^TestParityIssue3Repros$|^TestParityGLRCanaryGo$|^TestParityGLRCanarySet$|^TestParityGLRCapPressureTopLanguages$|^TestParityHighlight$'
STRICT_SCALA=0
BUILD_IMAGE=1
PRINT_RECIPE_DIGEST=0
PRINT_IMAGE_TAG=0
RECIPE_DIGEST=""
IMAGE_REUSED=0
EXTRA_MOUNTS=()
SKIP_CHOWN="${GTS_DOCKER_SKIP_CHOWN:-0}"
HOST_UID="$(id -u)"
HOST_GID="$(id -g)"

# Ring-matrix scope: the top-50 value languages by default. The parser must
# match tree-sitter C across this set for any parser-core change to merge.
# Override with GTS_PARITY_MODE=smoke for the fast 9-language dev gate, or
# GTS_PARITY_MODE=exhaustive for every curated structural grammar.
: "${GTS_PARITY_MODE:=top50}"
export GTS_PARITY_MODE

usage() {
  cat <<'EOF'
Usage: run_parity_in_docker.sh [options] [-- <custom command>]

Options:
  --image <tag>          Docker image tag (default: gotreesitter/cgo-harness:go1.25-local)
  --repo-root <path>     Repository/worktree root mounted at /workspace
  --out-root <path>      Artifact output root (default: <repo-root>/harness_out/docker)
  --label <name>         Optional run label (used in container/artifact naming)
  --memory <limit>       Container memory limit (default: 8g)
  --cpus <count>         CPU limit passed to Docker (default: 4)
  --hostname <name>      Fixed container hostname recorded by benchmark shards.
                         Use one stable name per physical host when a campaign
                         runs one language per container.
  --cpuset-cpus <list>   Pin container to specific CPUs via --cpuset-cpus
                         (e.g. "18" or "16-19"). Empty = no pinning, but
                         benchmark stability suffers — use this for any
                         perf-comparison run.
  --pids <count>         PID limit passed to Docker (default: 4096)
  --gomemlimit <value>   GOMEMLIMIT inside container (default: 6GiB)
  --goflags <value>      GOFLAGS inside container (default: -p=1)
  --test-parallel <n>    go test -parallel value (default: 1)
  --timeout <duration>   go test -timeout value (default: 20m)
  --wall-timeout <duration>
                         Stop the container after this wall time. Empty = no limit.
  --parity-parallel <n>  Enable GTS_PARITY_PARALLEL=1 and set -parallel n.
                         This is intentionally container-only.
  --c-ref-build-jobs <n> Concurrent C-reference parser builds (default: 1)
  --run <regex>          go test -run regex for default parity command
  --strict-scala         Also run strict Scala real-world parity probe
  --no-build             Skip docker build step
  --build-only           Build (or retry-build) the image, then exit. Runs
                         no container. Use this once per CI job that calls
                         this script more than once, then pass --no-build
                         on the later invocations in that job.
  --print-recipe-digest  Print the sha256 recipe digest of the harness
                         image (the Dockerfile, the fixed build arguments
                         and the host architecture) and exit, without
                         touching Docker.
  --print-image-tag      Print the harness image tag and exit, without
                         touching Docker.
  --mount <src:dst[:ro]> Add an extra bind mount. Use this for external
                         corpus workspaces needed by custom commands.
  --no-chown             Skip the full-tree ownership pass over the workspace
                         and the --mount folders. By default the script
                         returns every root-owned file there to the host user
                         after the run. With this flag it still returns the
                         root-owned entries the run created in each read-write
                         --mount folder, so a shared Go cache that a lane
                         mounts stays usable by non-root builds. It leaves
                         the workspace alone.
                         GTS_DOCKER_SKIP_CHOWN=1 has the same effect.
  -h, --help             Show this help

Ring-matrix scope (GTS_PARITY_MODE, default: top50):
  top50       the 50 top-value languages (default ring matrix)
  smoke       fast 9-language dev gate (bash,c,c_sharp,go,html,js,python,rust,yaml)
  exhaustive  every curated structural grammar

Environment passthrough (if set):
  Go/parser controls:
    GOTOOLCHAIN, GOMAXPROCS, GOT_GLR_FOREST, GOT_GLR_MAX_STACKS,
    GOT_GLR_MAX_MERGE_PER_KEY, GOT_GLR_V2_PRE_MATERIALIZATION_DIAG,
    GOT_GLR_V2_COMPACT_FULL_LEAVES, GOT_GLR_V2_PENDING_PARENTS,
    GOT_GLR_V2_FINAL_CHILD_REFS, GOT_PARSE_NODE_LIMIT_SCALE,
    GOT_GLR_FORCE_CONFLICT_WIDTH, GOT_C_RECOVERY,
    GOT_FAITHFUL_CONDENSE
  Parity controls:
    GTS_PARITY_MODE, GTS_PARITY_SKIP_LANGS, GTS_PARITY_C_REF_BUILD_CACHE,
    GTS_PARITY_COMPARE_HAS_ERROR

GTS_CORPUS_DIR is intentionally not passed through. When using --mount for an
external corpus, set GTS_CORPUS_DIR in the custom command to the container path
(for example /workspace/corpus_sources), not the host path.

Artifacts are written to <out-root>/<timestamp>[-<label>]/:
  - container.log
  - inspect.json
  - metadata.txt
EOF
}

# recipe_digest prints the sha256 of the harness image recipe: the bytes of
# $SCRIPT_DIR/Dockerfile, the exact docker build arguments apart from -t
# and --label (today only the context directory, named by the fixed string
# below), and uname -m, each followed by a newline. The digest is stored
# on the built image as the org.gotreesitter.harness-recipe label, so a
# later run or a restored cached image can be reused only when it matches.
recipe_digest() {
  local build_args="build-args:context=cgo_harness/docker"
  local arch
  arch="$(uname -m)"
  if command -v sha256sum >/dev/null 2>&1; then
    { cat "$SCRIPT_DIR/Dockerfile"; printf '\n%s\n%s\n' "$build_args" "$arch"; } | sha256sum | awk '{print $1}'
  else
    { cat "$SCRIPT_DIR/Dockerfile"; printf '\n%s\n%s\n' "$build_args" "$arch"; } | shasum -a 256 | awk '{print $1}'
  fi
}

# recipe_uncovered_instruction prints the first instruction in the
# Dockerfile that the recipe digest cannot cover, and returns 0: a COPY
# or ADD without --from=, or a --mount= whose options have no from= and
# either type=bind or no type= at all (bind is the default mount type,
# so it reads the build context). It returns 1 when every such
# instruction is covered, so the digest above covers all build inputs.
# Instructions are parsed case-insensitively at the start of a line,
# allowing leading spaces; the --mount= check applies to any
# instruction line containing it, including continuation lines.
recipe_uncovered_instruction() {
  local line lower rest mount_opts mount_options
  while IFS= read -r line || [[ -n "$line" ]]; do
    lower="${line,,}"
    lower="${lower#"${lower%%[![:space:]]*}"}"
    if [[ "$lower" =~ ^(copy|add)([[:space:]]|$) ]] && [[ "$lower" != *"--from="* ]]; then
      printf '%s\n' "$line"
      return 0
    fi
    if [[ "$lower" == *"--mount="* ]]; then
      rest="$lower"
      while [[ "$rest" == *"--mount="* ]]; do
        rest="${rest#*--mount=}"
        mount_opts="${rest%%[[:space:]]*}"
        mount_opts="${mount_opts%\\}"
        mount_options=",$mount_opts,"
        if [[ "$mount_options" != *",from="* ]] && { [[ "$mount_options" != *",type="* ]] || [[ "$mount_options" == *",type=bind,"* ]]; }; then
          printf '%s\n' "$line"
          return 0
        fi
      done
    fi
  done < "$SCRIPT_DIR/Dockerfile"
  return 1
}

CUSTOM_CMD=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    --image)
      IMAGE_TAG="$2"
      shift 2
      ;;
    --repo-root)
      REPO_ROOT="$2"
      shift 2
      ;;
    --out-root)
      OUT_ROOT="$2"
      shift 2
      ;;
    --label)
      LABEL="$2"
      shift 2
      ;;
    --memory)
      MEMORY_LIMIT="$2"
      shift 2
      ;;
    --cpus)
      CPUS_LIMIT="$2"
      shift 2
      ;;
    --hostname)
      CONTAINER_HOSTNAME="$2"
      shift 2
      ;;
    --cpuset-cpus)
      CPUSET_CPUS="$2"
      shift 2
      ;;
    --pids)
      PIDS_LIMIT="$2"
      shift 2
      ;;
    --gomemlimit)
      GOMEMLIMIT_VALUE="$2"
      shift 2
      ;;
    --goflags)
      GOFLAGS_VALUE="$2"
      shift 2
      ;;
    --test-parallel)
      TEST_PARALLEL="$2"
      shift 2
      ;;
    --timeout)
      TEST_TIMEOUT="$2"
      shift 2
      ;;
    --wall-timeout)
      WALL_TIMEOUT="$2"
      shift 2
      ;;
    --parity-parallel)
      PARITY_PARALLEL="1"
      TEST_PARALLEL="$2"
      if [[ "$C_REF_BUILD_JOBS_SET" == "0" ]]; then
        C_REF_BUILD_JOBS="$2"
      fi
      shift 2
      ;;
    --c-ref-build-jobs)
      C_REF_BUILD_JOBS="$2"
      C_REF_BUILD_JOBS_SET="1"
      shift 2
      ;;
    --run)
      PARITY_RUN="$2"
      shift 2
      ;;
    --strict-scala)
      STRICT_SCALA=1
      shift
      ;;
    --no-build)
      BUILD_IMAGE=0
      shift
      ;;
    --no-chown)
      SKIP_CHOWN=1
      shift
      ;;
    --build-only)
      BUILD_ONLY=1
      shift
      ;;
    --print-recipe-digest)
      PRINT_RECIPE_DIGEST=1
      shift
      ;;
    --print-image-tag)
      PRINT_IMAGE_TAG=1
      shift
      ;;
    --mount)
      EXTRA_MOUNTS+=("$2")
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    --)
      shift
      CUSTOM_CMD=("$@")
      break
      ;;
    *)
      echo "unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ "$PRINT_RECIPE_DIGEST" == "1" ]]; then
  recipe_digest
  exit 0
fi

if [[ "$PRINT_IMAGE_TAG" == "1" ]]; then
  printf '%s\n' "$IMAGE_TAG"
  exit 0
fi

if [[ ! -x "$WORKTREE_PATH_GUARD" ]]; then
  echo "worktree path guard is not executable: $WORKTREE_PATH_GUARD" >&2
  exit 2
fi
if ! REPO_ROOT="$("$WORKTREE_PATH_GUARD" "$REPO_ROOT")"; then
  exit 2
fi
OUT_ROOT="${OUT_ROOT/#\~/$HOME}"
if [[ ! -d "$REPO_ROOT" ]]; then
  echo "repo root does not exist: $REPO_ROOT" >&2
  exit 2
fi
mkdir -p -- "$OUT_ROOT"

require_positive_int() {
  local name="$1"
  local value="$2"
  if ! [[ "$value" =~ ^[1-9][0-9]*$ ]]; then
    echo "$name must be a positive integer, got: $value" >&2
    exit 2
  fi
}

require_positive_int "--test-parallel" "$TEST_PARALLEL"
require_positive_int "--c-ref-build-jobs" "$C_REF_BUILD_JOBS"
require_positive_int "--pids" "$PIDS_LIMIT"

if [[ "$BUILD_ONLY" == "1" && "$BUILD_IMAGE" == "0" ]]; then
  echo "--build-only and --no-build are mutually exclusive" >&2
  exit 2
fi

sanitize_label() {
  local in="$1"
  in="${in,,}"
  in="$(echo "$in" | sed -E 's/[^a-z0-9_.-]+/-/g; s/^-+//; s/-+$//; s/-+/-/g')"
  if [[ -z "$in" ]]; then
    in="run"
  fi
  echo "$in"
}

LABEL_SLUG=""
if [[ -n "$LABEL" ]]; then
  LABEL_SLUG="$(sanitize_label "$LABEL")"
fi

# build_image_with_retry retries a docker build only when the failure output
# matches a known transient-network class (registry auth/token fetch resets,
# TLS handshake drops, DNS/metadata resolution timeouts, and rate-limit or
# service-unavailable responses). Any other failure (bad Dockerfile, failed
# RUN step, disk space) exits at once so it is not masked by a retry loop.
BUILD_RETRY_MAX_ATTEMPTS=3
BUILD_RETRY_BACKOFFS=(10 30)
# GTS_DOCKER_BUILD_RETRY_BACKOFFS overrides the wait (seconds) before the
# 2nd and 3rd attempts, space-separated, e.g. "0 0" for the stubbed tests.
# Accept only exactly two non-negative integers; a malformed override warns
# and keeps the defaults, instead of dying on `sleep` or on an unbound
# array element under `set -u` before the third attempt. Unset also keeps
# the defaults above.
if [[ -n "${GTS_DOCKER_BUILD_RETRY_BACKOFFS:-}" ]]; then
  read -ra retry_backoff_override <<<"$GTS_DOCKER_BUILD_RETRY_BACKOFFS"
  if [[ "${#retry_backoff_override[@]}" -eq 2 && "${retry_backoff_override[0]}" =~ ^[0-9]+$ && "${retry_backoff_override[1]}" =~ ^[0-9]+$ ]]; then
    BUILD_RETRY_BACKOFFS=("${retry_backoff_override[@]}")
  else
    echo "warning: ignoring malformed GTS_DOCKER_BUILD_RETRY_BACKOFFS='$GTS_DOCKER_BUILD_RETRY_BACKOFFS' (want exactly two non-negative integers); using defaults 10 30" >&2
  fi
fi
BUILD_NETWORK_FLAKE_PATTERN='connection reset|TLS handshake|failed to resolve source metadata|i/o timeout|\b503\b|\b429\b'

build_image_with_retry() {
  local attempt=1
  local log
  log="$(mktemp "${TMPDIR:-/tmp}/gotreesitter-docker-build.XXXXXX")"
  while true; do
    set +e
    docker build --label "org.gotreesitter.harness-recipe=$RECIPE_DIGEST" -t "$IMAGE_TAG" "$SCRIPT_DIR" >"$log" 2>&1
    local status=$?
    set -e
    cat "$log"
    if [[ "$status" -eq 0 ]]; then
      rm -f "$log"
      return 0
    fi
    if [[ "$attempt" -ge "$BUILD_RETRY_MAX_ATTEMPTS" ]]; then
      echo "docker build failed after $attempt attempt(s); giving up" >&2
      rm -f "$log"
      return "$status"
    fi
    if ! grep -Eiq "$BUILD_NETWORK_FLAKE_PATTERN" "$log"; then
      echo "docker build failed with a non-network error; not retrying" >&2
      rm -f "$log"
      return "$status"
    fi
    local backoff="${BUILD_RETRY_BACKOFFS[$((attempt - 1))]}"
    echo "docker build hit a transient network failure (attempt $attempt/$BUILD_RETRY_MAX_ATTEMPTS); retrying in ${backoff}s" >&2
    sleep "$backoff"
    attempt=$((attempt + 1))
  done
}

if [[ "$BUILD_IMAGE" == "1" ]]; then
  RECIPE_DIGEST="$(recipe_digest)"
  uncovered_instruction="$(recipe_uncovered_instruction || true)"
  existing_label=""
  if [[ -z "$uncovered_instruction" ]]; then
    if inspected_label="$(docker image inspect --format '{{ index .Config.Labels "org.gotreesitter.harness-recipe" }}' "$IMAGE_TAG" 2>/dev/null)"; then
      existing_label="$inspected_label"
    fi
  fi
  if [[ -n "$uncovered_instruction" ]]; then
    echo "warning: Dockerfile instruction '$uncovered_instruction' copies files the recipe digest cannot cover; building harness image" >&2
    echo "building harness image (recipe ${RECIPE_DIGEST:0:12})"
    build_image_with_retry
  elif [[ "$existing_label" == "$RECIPE_DIGEST" ]]; then
    IMAGE_REUSED=1
    echo "harness image up to date (recipe ${RECIPE_DIGEST:0:12}); not rebuilding"
  else
    echo "building harness image (recipe ${RECIPE_DIGEST:0:12})"
    build_image_with_retry
  fi
fi

if [[ "$BUILD_ONLY" == "1" ]]; then
  if [[ "$IMAGE_REUSED" == "1" ]]; then
    echo "image ready: $IMAGE_TAG"
  else
    echo "image built: $IMAGE_TAG"
  fi
  exit 0
fi

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="$OUT_ROOT/$STAMP"
if [[ -n "$LABEL_SLUG" ]]; then
  OUT_DIR="${OUT_DIR}-${LABEL_SLUG}"
fi
mkdir -p "$OUT_DIR"

DEFAULT_CMD="cd /workspace/cgo_harness && /usr/bin/time -v go test . -tags treesitter_c_parity -run '$PARITY_RUN' -count=1 -parallel '$TEST_PARALLEL' -timeout '$TEST_TIMEOUT' -v"
if [[ "$STRICT_SCALA" == "1" ]]; then
  DEFAULT_CMD="$DEFAULT_CMD && /usr/bin/time -v env GTS_PARITY_SCALA_REALWORLD_STRICT=1 go test . -tags treesitter_c_parity -run '^TestParityScalaRealWorldCorpus$' -count=1 -parallel '$TEST_PARALLEL' -timeout '$TEST_TIMEOUT' -v"
fi

if [[ ${#CUSTOM_CMD[@]} -gt 0 ]]; then
  INNER_CMD="${CUSTOM_CMD[*]}"
else
  INNER_CMD="$DEFAULT_CMD"
fi
INNER_CMD="export PATH=/usr/local/go/bin:\$PATH; $INNER_CMD"

ENV_ARGS=(
  "-e" "GTS_PARITY_IN_DOCKER=1"
  "-e" "GTS_PARITY_PARALLEL=$PARITY_PARALLEL"
  "-e" "GTS_PARITY_C_REF_BUILD_JOBS=$C_REF_BUILD_JOBS"
  "-e" "GOMEMLIMIT=$GOMEMLIMIT_VALUE"
  "-e" "GOFLAGS=$GOFLAGS_VALUE"
)
PASSTHROUGH_VARS=(
  GOTOOLCHAIN
  GOMAXPROCS
  GOT_GLR_FOREST
  GOT_GLR_MAX_STACKS
  GOT_GLR_MAX_MERGE_PER_KEY
  GOT_GLR_V2_PRE_MATERIALIZATION_DIAG
  GOT_GLR_V2_COMPACT_FULL_LEAVES
  GOT_GLR_V2_PENDING_PARENTS
  GOT_GLR_V2_FINAL_CHILD_REFS
  GOT_PARSE_NODE_LIMIT_SCALE
  GOT_GLR_FORCE_CONFLICT_WIDTH
  GOT_C_RECOVERY
  GOT_FAITHFUL_CONDENSE
  GTS_PARITY_MODE
  GTS_PARITY_SKIP_LANGS
  GTS_PARITY_C_REF_BUILD_CACHE
  GTS_PARITY_COMPARE_HAS_ERROR
)
for var in "${PASSTHROUGH_VARS[@]}"; do
  if [[ -n "${!var:-}" ]]; then
    ENV_ARGS+=("-e" "$var=${!var}")
  fi
done

CONTAINER_NAME="gts-parity-${STAMP,,}"
if [[ -n "$LABEL_SLUG" ]]; then
  CONTAINER_NAME="${CONTAINER_NAME}-${LABEL_SLUG}"
fi
CID=""
cleanup() {
  if [[ -n "$CID" ]]; then
    docker rm -f "$CID" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

CPUSET_ARGS=()
if [[ -n "$CPUSET_CPUS" ]]; then
  CPUSET_ARGS+=(--cpuset-cpus "$CPUSET_CPUS")
fi

HOSTNAME_ARGS=()
if [[ -n "$CONTAINER_HOSTNAME" ]]; then
  HOSTNAME_ARGS+=(--hostname "$CONTAINER_HOSTNAME")
fi

RUN_START_UTC="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
RUN_START_NS="$(date +%s%N)"
# Marks the start of the run for the ownership repair of --no-chown mode.
OWNERSHIP_STAMP="$OUT_DIR/.ownership-stamp"
gts_fixup_stamp "$OWNERSHIP_STAMP"

EXTRA_MOUNT_ARGS=()
# The read-write --mount folders, for the ownership repair after the run.
EXTRA_RW_MOUNT_ARGS=()
EXTRA_RW_PATHS=()
for spec in "${EXTRA_MOUNTS[@]}"; do
  IFS=':' read -r mount_src mount_dst mount_mode extra <<< "$spec"
  if [[ -z "${mount_src:-}" || -z "${mount_dst:-}" || -n "${extra:-}" ]]; then
    echo "invalid --mount spec: $spec" >&2
    exit 2
  fi
  if [[ ! -e "$mount_src" ]]; then
    echo "mount source does not exist: $mount_src" >&2
    exit 2
  fi
  if [[ -d "$mount_src" ]]; then
    mount_src="$(cd "$mount_src" && pwd -P)"
  else
    mount_dir="$(cd "$(dirname "$mount_src")" && pwd -P)"
    mount_src="$mount_dir/$(basename "$mount_src")"
  fi
  mount_arg="type=bind,src=$mount_src,dst=$mount_dst"
  case "${mount_mode:-rw}" in
    ro|readonly) mount_arg="$mount_arg,readonly" ;;
    rw|"")
      EXTRA_RW_MOUNT_ARGS+=(--mount "$mount_arg")
      EXTRA_RW_PATHS+=("$mount_dst")
      ;;
    *)
      echo "invalid --mount mode in $spec" >&2
      exit 2
      ;;
  esac
  EXTRA_MOUNT_ARGS+=(--mount "$mount_arg")
done

CID="$(docker create \
  --name "$CONTAINER_NAME" \
  --init \
  --memory "$MEMORY_LIMIT" \
  --memory-swap "$MEMORY_LIMIT" \
  --cpus "$CPUS_LIMIT" \
  "${CPUSET_ARGS[@]}" \
  "${HOSTNAME_ARGS[@]}" \
  --pids-limit "$PIDS_LIMIT" \
  --mount "type=bind,src=$REPO_ROOT,dst=/workspace" \
  "${EXTRA_MOUNT_ARGS[@]}" \
  --mount "type=volume,src=gotreesitter-go-mod-cache,dst=/go/pkg/mod" \
  --mount "type=volume,src=gotreesitter-go-build-cache,dst=/root/.cache/go-build" \
  "${ENV_ARGS[@]}" \
  "$IMAGE_TAG" \
  bash -c "$INNER_CMD")"

docker start "$CID" >/dev/null
WALL_TIMED_OUT="false"
LOG_EXIT_CODE="0"
if [[ -n "$WALL_TIMEOUT" ]]; then
  set +e
  timeout --signal=TERM --kill-after=15s "$WALL_TIMEOUT" \
    docker logs -f "$CID" 2>&1 | tee "$OUT_DIR/container.log"
  LOG_EXIT_CODE="${PIPESTATUS[0]}"
  set -e
  if [[ "$LOG_EXIT_CODE" == "124" ]]; then
    WALL_TIMED_OUT="true"
    echo "docker wall timeout reached after $WALL_TIMEOUT" | tee -a "$OUT_DIR/container.log"
    docker stop --time 10 "$CID" >/dev/null 2>&1 || docker kill "$CID" >/dev/null 2>&1 || true
  elif [[ "$LOG_EXIT_CODE" != "0" ]]; then
    docker stop --time 10 "$CID" >/dev/null 2>&1 || docker kill "$CID" >/dev/null 2>&1 || true
  fi
else
  docker logs -f "$CID" 2>&1 | tee "$OUT_DIR/container.log"
fi
CONTAINER_EXIT_CODE="$(docker wait "$CID")"
EXIT_CODE="$CONTAINER_EXIT_CODE"
if [[ "$WALL_TIMED_OUT" == "true" ]]; then
  EXIT_CODE="124"
elif [[ "$LOG_EXIT_CODE" != "0" ]]; then
  EXIT_CODE="$LOG_EXIT_CODE"
fi
RUN_END_NS="$(date +%s%N)"
RUN_END_UTC="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
docker inspect "$CID" >"$OUT_DIR/inspect.json"

# The container runs as root, so the files it writes under the bind-mounted
# workspace (for example harness_out/parity_c_ref_cache) belong to root on
# the host. Return them to the host user after every run, on every exit path,
# so later git and cleanup commands on the host do not fail. The walk skips
# .git/objects and the nested .claude worktrees, which the container never
# writes.
OWNERSHIP_FIXUP="skipped"
if [[ "$HOST_UID" != "0" ]]; then
  # Without --no-chown the pass covers the workspace and every read-write
  # --mount folder in full. With --no-chown it covers only the read-write
  # --mount folders and only the entries this run created, which keeps it
  # short on a large shared cache and still leaves no root-owned entries there.
  # shellcheck disable=SC2034 # read by gts_fixup_ownership
  GTS_FIXUP_MOUNT_ARGS=("${EXTRA_RW_MOUNT_ARGS[@]}")
  # shellcheck disable=SC2034 # read by gts_fixup_ownership
  GTS_FIXUP_PATHS=("${EXTRA_RW_PATHS[@]}")
  fixup_stamp="$OWNERSHIP_STAMP"
  if [[ "$SKIP_CHOWN" != "1" ]]; then
    GTS_FIXUP_MOUNT_ARGS+=(--mount "type=bind,src=$REPO_ROOT,dst=/workspace")
    GTS_FIXUP_PATHS+=(/workspace)
    fixup_stamp=""
  fi
  fixup_status=0
  gts_fixup_ownership "$IMAGE_TAG" "$HOST_UID" "$HOST_GID" \
    "$OUT_DIR/ownership_fixup.log" "$fixup_stamp" || fixup_status=$?
  case "$fixup_status" in
    0) OWNERSHIP_FIXUP="ok" ;;
    3) ;;
    *)
      OWNERSHIP_FIXUP="failed"
      echo "ownership fixup failed; see $OUT_DIR/ownership_fixup.log" >&2
      ;;
  esac
fi

OOM_KILLED="$(docker inspect -f '{{.State.OOMKilled}}' "$CID")"
STATE_ERROR="$(docker inspect -f '{{.State.Error}}' "$CID")"

{
  echo "container_name=$CONTAINER_NAME"
  echo "container_id=$CID"
  echo "image=$IMAGE_TAG"
  echo "memory=$MEMORY_LIMIT"
  echo "cpus=$CPUS_LIMIT"
  echo "cpuset_cpus=$CPUSET_CPUS"
  echo "hostname=$CONTAINER_HOSTNAME"
  echo "pids=$PIDS_LIMIT"
  echo "gomemlimit=$GOMEMLIMIT_VALUE"
  echo "goflags=$GOFLAGS_VALUE"
  echo "test_parallel=$TEST_PARALLEL"
  echo "test_timeout=$TEST_TIMEOUT"
  echo "wall_timeout=$WALL_TIMEOUT"
  echo "wall_timed_out=$WALL_TIMED_OUT"
  echo "log_exit_code=$LOG_EXIT_CODE"
  echo "container_exit_code=$CONTAINER_EXIT_CODE"
  echo "parity_parallel=$PARITY_PARALLEL"
  echo "c_ref_build_jobs=$C_REF_BUILD_JOBS"
  echo "strict_scala=$STRICT_SCALA"
  echo "exit_code=$EXIT_CODE"
  echo "oom_killed=$OOM_KILLED"
  echo "state_error=$STATE_ERROR"
  echo "ownership_fixup=$OWNERSHIP_FIXUP"
  echo "host_uid_gid=$HOST_UID:$HOST_GID"
  echo "run_start_utc=$RUN_START_UTC"
  echo "run_end_utc=$RUN_END_UTC"
  echo "run_start_ns=$RUN_START_NS"
  echo "run_end_ns=$RUN_END_NS"
  echo "elapsed_ns=$((RUN_END_NS - RUN_START_NS))"
  echo "repo_root=$REPO_ROOT"
  if [[ ${#EXTRA_MOUNTS[@]} -gt 0 ]]; then
    printf 'extra_mounts=%s\n' "$(IFS=,; echo "${EXTRA_MOUNTS[*]}")"
  fi
  echo "out_root=$OUT_ROOT"
  echo "label=$LABEL_SLUG"
  echo "command=$INNER_CMD"
} >"$OUT_DIR/metadata.txt"

echo "docker parity run complete"
echo "artifacts: $OUT_DIR"
echo "exit_code: $EXIT_CODE"
echo "oom_killed: $OOM_KILLED"
echo "wall_timed_out: $WALL_TIMED_OUT"
if [[ -n "$STATE_ERROR" ]]; then
  echo "docker_state_error: $STATE_ERROR"
fi

if [[ "$EXIT_CODE" != "0" ]]; then
  exit "$EXIT_CODE"
fi
