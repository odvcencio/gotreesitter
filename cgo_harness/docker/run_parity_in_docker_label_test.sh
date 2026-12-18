#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
repo_root=$(cd -- "$script_dir/../.." && pwd -P)
runner="$script_dir/run_parity_in_docker.sh"
test_root=$(mktemp -d "${TMPDIR:-/tmp}/gotreesitter-parity-docker-label-test.XXXXXX")
mock_bin="$test_root/bin"
mkdir -p -- "$mock_bin"

cleanup() {
	rm -rf -- "$test_root"
}
trap cleanup EXIT

fail() {
	printf 'not ok - %s\n' "$1" >&2
	exit 1
}

pass() {
	printf 'ok - %s\n' "$1"
}

cases_run=0
calls_file="$test_root/docker-calls"

# Stub docker records every call, answers "build" with success, and answers
# "image inspect" from STUB_INSPECT_EXIT / STUB_INSPECT_LABEL.
cat >"$mock_bin/docker" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf '%s\\n' "\$*" >>"$calls_file"
case "\${1:-}" in
build)
	;;
image)
	if [[ "\${STUB_INSPECT_EXIT:-0}" != "0" ]]; then
		exit "\$STUB_INSPECT_EXIT"
	fi
	if [[ "\$*" == *'{{.Id}}'* ]]; then
		printf '%s\\n' "\${STUB_RESOLVED_METADATA:-}"
		exit 0
	fi
	printf '%s\\n' "\${STUB_INSPECT_LABEL:-}"
	;;
*)
	echo "unsupported docker subcommand: \$*" >&2
	exit 1
	;;
esac
EOF
chmod +x "$mock_bin/docker"

reset_calls() {
	rm -f -- "$calls_file"
}

build_call_count() {
	local n=0
	if [[ -f "$calls_file" ]]; then
		n=$(grep -c '^build ' "$calls_file" || true)
	fi
	printf '%s\n' "$n"
}

assert_combined_contains() {
	local needle=$1
	local name=$2
	grep -F -- "$needle" "$test_root/$name.stdout" >/dev/null ||
		grep -F -- "$needle" "$test_root/$name.stderr" >/dev/null ||
		fail "case ($name) missing '$needle' in stdout or stderr"
}

# The digest every other case reasons about. On a script without
# --print-recipe-digest this fails at once, which is the pre-fix failure.
if ! digest=$(bash "$runner" --print-recipe-digest 2>"$test_root/print-digest.stderr"); then
	fail "--print-recipe-digest failed: $(cat "$test_root/print-digest.stderr")"
fi
[[ "$digest" =~ ^[0-9a-f]{64}$ ]] || fail "--print-recipe-digest printed '$digest', want 64 hex characters"

# (a) The label matches the digest: no docker build, exit 0.
cases_run=$((cases_run + 1))
reset_calls
a_status=0
STUB_INSPECT_EXIT=0 STUB_INSPECT_LABEL="$digest" PATH="$mock_bin:$PATH" bash "$runner" \
	--repo-root "$repo_root" --out-root "$test_root/out-a" --build-only \
	>"$test_root/a.stdout" 2>"$test_root/a.stderr" || a_status=$?
[[ "$a_status" -eq 0 ]] || fail "case (a) returned $a_status, want 0: $(cat "$test_root/a.stderr")"
[[ "$(build_call_count)" -eq 0 ]] || fail "case (a) built the image although the label matched: $(cat "$calls_file")"
assert_combined_contains 'harness image up to date' a
pass 'case (a) a matching recipe label skips the build'

# (b) No image (inspect exits 1): one build carrying the recipe label.
cases_run=$((cases_run + 1))
reset_calls
b_status=0
STUB_INSPECT_EXIT=1 STUB_INSPECT_LABEL="" PATH="$mock_bin:$PATH" bash "$runner" \
	--repo-root "$repo_root" --out-root "$test_root/out-b" --build-only \
	>"$test_root/b.stdout" 2>"$test_root/b.stderr" || b_status=$?
[[ "$b_status" -eq 0 ]] || fail "case (b) returned $b_status, want 0: $(cat "$test_root/b.stderr")"
[[ "$(build_call_count)" -eq 1 ]] || fail "case (b) ran $(build_call_count) builds, want 1"
grep -F -- "build --label org.gotreesitter.harness-recipe=$digest" "$calls_file" >/dev/null ||
	fail "case (b) build lacks the recipe label: $(cat "$calls_file")"
pass 'case (b) a missing image builds once with the recipe label'

# (c) Inspect prints an empty label: one build.
cases_run=$((cases_run + 1))
reset_calls
c_status=0
STUB_INSPECT_EXIT=0 STUB_INSPECT_LABEL="" PATH="$mock_bin:$PATH" bash "$runner" \
	--repo-root "$repo_root" --out-root "$test_root/out-c" --build-only \
	>"$test_root/c.stdout" 2>"$test_root/c.stderr" || c_status=$?
[[ "$c_status" -eq 0 ]] || fail "case (c) returned $c_status, want 0: $(cat "$test_root/c.stderr")"
[[ "$(build_call_count)" -eq 1 ]] || fail "case (c) ran $(build_call_count) builds, want 1"
pass 'case (c) an empty recipe label builds'

# (d) Inspect prints a different digest: one build.
cases_run=$((cases_run + 1))
reset_calls
d_status=0
STUB_INSPECT_EXIT=0 STUB_INSPECT_LABEL="0000000000000000000000000000000000000000000000000000000000000000" PATH="$mock_bin:$PATH" bash "$runner" \
	--repo-root "$repo_root" --out-root "$test_root/out-d" --build-only \
	>"$test_root/d.stdout" 2>"$test_root/d.stderr" || d_status=$?
[[ "$d_status" -eq 0 ]] || fail "case (d) returned $d_status, want 0: $(cat "$test_root/d.stderr")"
[[ "$(build_call_count)" -eq 1 ]] || fail "case (d) ran $(build_call_count) builds, want 1"
pass 'case (d) a different recipe label builds'

# (e) A COPY without --from= is not covered by the digest: build even when
# the label matches, and warn naming the instruction.
cases_run=$((cases_run + 1))
case_e_root="$test_root/case-e"
mkdir -p -- "$case_e_root/cgo_harness/docker" "$case_e_root/scripts"
cp -- "$runner" "$case_e_root/cgo_harness/docker/run_parity_in_docker.sh"
cp -- "$script_dir/Dockerfile" "$case_e_root/cgo_harness/docker/Dockerfile"
cp -- "$script_dir/ownership_fixup.sh" "$case_e_root/cgo_harness/docker/ownership_fixup.sh"
printf 'COPY foo /foo\n' >>"$case_e_root/cgo_harness/docker/Dockerfile"
cat >"$case_e_root/scripts/validate_worktree_path.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$1"
EOF
chmod +x "$case_e_root/scripts/validate_worktree_path.sh"
e_runner="$case_e_root/cgo_harness/docker/run_parity_in_docker.sh"
if ! e_digest=$(bash "$e_runner" --print-recipe-digest 2>"$test_root/e-print.stderr"); then
	fail "case (e) --print-recipe-digest on the copy failed: $(cat "$test_root/e-print.stderr")"
fi
reset_calls
e_status=0
STUB_INSPECT_EXIT=0 STUB_INSPECT_LABEL="$e_digest" PATH="$mock_bin:$PATH" bash "$e_runner" \
	--repo-root "$case_e_root" --out-root "$test_root/out-e" --build-only \
	>"$test_root/e.stdout" 2>"$test_root/e.stderr" || e_status=$?
[[ "$e_status" -eq 0 ]] || fail "case (e) returned $e_status, want 0: $(cat "$test_root/e.stderr")"
[[ "$(build_call_count)" -eq 1 ]] || fail "case (e) ran $(build_call_count) builds, want 1 despite a matching label"
assert_combined_contains 'COPY foo /foo' e
assert_combined_contains 'warning' e
pass 'case (e) an uncovered COPY builds despite a matching label and warns'

# (f) --print-recipe-digest: 64 hex, no Docker call, changes with one byte.
cases_run=$((cases_run + 1))
reset_calls
printf 'x' >>"$case_e_root/cgo_harness/docker/Dockerfile"
f_status=0
f_digest=$(PATH="$mock_bin:$PATH" bash "$e_runner" --print-recipe-digest 2>"$test_root/f.stderr") || f_status=$?
[[ "$f_status" -eq 0 ]] || fail "case (f) returned $f_status, want 0: $(cat "$test_root/f.stderr")"
[[ "$f_digest" =~ ^[0-9a-f]{64}$ ]] || fail "case (f) printed '$f_digest', want 64 hex characters"
[[ "$f_digest" != "$e_digest" ]] || fail 'case (f) digest did not change after one byte of the Dockerfile changed'
[[ ! -f "$calls_file" ]] || fail "case (f) touched Docker: $(cat "$calls_file")"
pass 'case (f) --print-recipe-digest is hex, Docker-free, and byte-sensitive'

# (g) A RUN --mount=type=bind without from= is not covered by the digest:
# build even when the label matches, and warn naming the instruction.
cases_run=$((cases_run + 1))
case_g_root="$test_root/case-g"
mkdir -p -- "$case_g_root/cgo_harness/docker" "$case_g_root/scripts"
cp -- "$runner" "$case_g_root/cgo_harness/docker/run_parity_in_docker.sh"
cp -- "$script_dir/Dockerfile" "$case_g_root/cgo_harness/docker/Dockerfile"
cp -- "$script_dir/ownership_fixup.sh" "$case_g_root/cgo_harness/docker/ownership_fixup.sh"
printf 'RUN --mount=type=bind,source=foo,target=/foo true\n' >>"$case_g_root/cgo_harness/docker/Dockerfile"
cat >"$case_g_root/scripts/validate_worktree_path.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$1"
EOF
chmod +x "$case_g_root/scripts/validate_worktree_path.sh"
g_runner="$case_g_root/cgo_harness/docker/run_parity_in_docker.sh"
if ! g_digest=$(bash "$g_runner" --print-recipe-digest 2>"$test_root/g-print.stderr"); then
	fail "case (g) --print-recipe-digest on the copy failed: $(cat "$test_root/g-print.stderr")"
fi
reset_calls
g_status=0
STUB_INSPECT_EXIT=0 STUB_INSPECT_LABEL="$g_digest" PATH="$mock_bin:$PATH" bash "$g_runner" \
	--repo-root "$case_g_root" --out-root "$test_root/out-g" --build-only \
	>"$test_root/g.stdout" 2>"$test_root/g.stderr" || g_status=$?
[[ "$g_status" -eq 0 ]] || fail "case (g) returned $g_status, want 0: $(cat "$test_root/g.stderr")"
[[ "$(build_call_count)" -eq 1 ]] || fail "case (g) ran $(build_call_count) builds, want 1 despite a matching label"
assert_combined_contains 'RUN --mount=type=bind,source=foo,target=/foo true' g
assert_combined_contains 'warning' g
pass 'case (g) an uncovered bind mount builds despite a matching label and warns'

# (h) A RUN --mount=type=cache is covered by the digest: a matching label
# skips the build.
cases_run=$((cases_run + 1))
case_h_root="$test_root/case-h"
mkdir -p -- "$case_h_root/cgo_harness/docker" "$case_h_root/scripts"
cp -- "$runner" "$case_h_root/cgo_harness/docker/run_parity_in_docker.sh"
cp -- "$script_dir/Dockerfile" "$case_h_root/cgo_harness/docker/Dockerfile"
cp -- "$script_dir/ownership_fixup.sh" "$case_h_root/cgo_harness/docker/ownership_fixup.sh"
printf 'RUN --mount=type=cache,target=/root/.cache true\n' >>"$case_h_root/cgo_harness/docker/Dockerfile"
cat >"$case_h_root/scripts/validate_worktree_path.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$1"
EOF
chmod +x "$case_h_root/scripts/validate_worktree_path.sh"
h_runner="$case_h_root/cgo_harness/docker/run_parity_in_docker.sh"
if ! h_digest=$(bash "$h_runner" --print-recipe-digest 2>"$test_root/h-print.stderr"); then
	fail "case (h) --print-recipe-digest on the copy failed: $(cat "$test_root/h-print.stderr")"
fi
reset_calls
h_status=0
STUB_INSPECT_EXIT=0 STUB_INSPECT_LABEL="$h_digest" PATH="$mock_bin:$PATH" bash "$h_runner" \
	--repo-root "$case_h_root" --out-root "$test_root/out-h" --build-only \
	>"$test_root/h.stdout" 2>"$test_root/h.stderr" || h_status=$?
[[ "$h_status" -eq 0 ]] || fail "case (h) returned $h_status, want 0: $(cat "$test_root/h.stderr")"
[[ "$(build_call_count)" -eq 0 ]] || fail "case (h) ran $(build_call_count) builds, want 0 for a cache mount"
assert_combined_contains 'harness image up to date' h
pass 'case (h) a cache mount does not force a build'

# The tag may have moved between --build-only and the final inspection.
verifier="$script_dir/verified_parity_image.sh"
image="sha256:$(printf '%064d' 1)"
resolve_image() {
	STUB_INSPECT_LABEL="$digest" STUB_RESOLVED_METADATA="$1" PATH="$mock_bin:$PATH" \
		bash "$verifier" 2>"$test_root/verify.stderr"
}
cases_run=$((cases_run + 1))
resolved=$(resolve_image "$image $digest") || fail "case (i) failed to resolve image: $(cat "$test_root/verify.stderr")"
[[ "$resolved" == "$image" ]] || fail "case (i) expected only the image ID, got '$resolved'"
pass 'case (i) the verified image ID can be passed directly to docker run'

cases_run=$((cases_run + 1))
for invalid in "$image wrong-recipe" "$image" " $digest" "tag $digest"; do
	if resolved=$(resolve_image "$invalid"); then
		fail "case (j) accepted '$invalid'"
	fi
	[[ -z "$resolved" ]] || fail "case (j) printed an unverified ID"
done
pass 'case (j) a replaced tag or missing ID or label fails closed'

[[ "$cases_run" -eq 10 ]] || fail "ran $cases_run cases, want 10"
pass 'all 10 recipe label cases ran'
