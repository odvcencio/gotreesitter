# cgo_harness

This module contains CGo-only parity and baseline benchmark harnesses used to compare `gotreesitter` against native C tree-sitter parsers.

## Oracle Diff

`c_oracle_diff_test.go` (build tag `gts_oracle_diff`) compares the locked C
oracle against `gotreesitter` on a fixed input set: every smoke sample, the
committed real samples and their first edit, the recovery board, tiny and
mutated probes, and fuzz witnesses. It writes one JSONL row per grammar and
input with both deep digests. Run it once per oracle checkout, then join the
two files:

```sh
bash cgo_harness/docker/run_parity_in_docker.sh -- \
  "cd /workspace/cgo_harness && GTS_ORACLE_DIFF_RUN_ID=replace-with-exact-go-source-build-id GTS_ORACLE_DIFF_OUT=/workspace/harness_out/oracle-a.jsonl \
   go test . -tags 'treesitter_c_parity gts_oracle_diff' -run '^TestCOracleDiff\$' -count=1 -timeout 3h"
python3 cgo_harness/oracle/diff_join.py harness_out/oracle-a.jsonl harness_out/oracle-b.jsonl \
  harness_out/joined.tsv harness_out/summary.json
```

The test header lists the environment variables, including the per-parse
timeout and the watchdog that records a parser that never returns. The
watchdog exits with status 75. Rerun with `GTS_ORACLE_DIFF_RESUME=1` to
continue; every previously hung side is skipped. Set `GTS_ORACLE_DIFF_RUN_ID` to an exact identifier for the Go source and build (including local changes), and keep it identical when resuming. The metadata is written before parsing and resume refuses changed identities, inputs, or malformed existing rows. Start a new output for a changed build. The join rejects duplicate keys and input-hash mismatches; failed or missing digests are reported as unavailable rather than parity transitions.

## Unified Harness Gate

Do not start local OOM diagnosis with the unified gate runner. It aggregates
broad correctness, parity, and perf work and makes it harder to identify which
language is responsible for a memory spike.

For local work, start with one language per container:

```sh
bash cgo_harness/docker/run_single_grammar_parity.sh typescript
bash cgo_harness/docker/run_grammargen_focus_targets.sh --mode real-corpus --langs typescript
bash cgo_harness/docker/run_grammargen_focus_targets.sh --mode cgo --langs typescript
```

Use the unified gate runner only in CI or deliberate lab-style sweeps:

```sh
go run ./cmd/harnessgate -mode all
```

This executes:

- root correctness (`go test ./... -count=1`) only when explicitly opted into with `-root-tests` inside a container; root tests are off by default and must never be run on the host
- curated cgo parity suites
- stable perf trio (optionally benchgate-compared to a baseline)

Artifacts are written under `harness_out/`.

Optional weighted confidence scoring can be enabled from `harnessgate` using
either a built-in profile (`top50`, `core90`) or a custom manifest JSON:

```sh
go run ./cmd/harnessgate -mode correctness \
  -real-corpus-dir cgo_harness/corpus_real \
  -real-corpus-langs top10 \
  -confidence-profile core90 \
  -confidence-min 0.90
```

### Oracles and corpus sources

Differential testing against the C runtime is the primary oracle.

- Structural oracle: node-by-node comparison (`type`, start and end byte,
  `named`, `missing`, child count, and field names; `has_error` too when
  `GTS_PARITY_COMPARE_HAS_ERROR=1`, which CI sets). The GLR canary, GLR
  cap-pressure and Scala real-world suites also require a complete parse
  (stop reason `accepted`, not truncated).
- Highlight oracle: capture-level diff by (capture name, start byte, end
  byte). The curated gate is strict: no new regressions.

The harness uses two corpus sources: the `smoke` samples for fast CI, and the
lock-pinned real corpus built by `cmd/build_real_corpus`, whose manifest
assigns files to small, medium and large buckets. Files come from
lock-pinned upstream commits, and the manifest records source path, commit
and SHA-256 for reproducibility. `TestRealCorpusManifestQuality` requires at
least 2 files per language and total bytes at least the manifest's medium
threshold.

### Gates

Correctness and perf are separate gates. Do not infer correctness from perf
numbers.

- Correctness gate: focused package tests in Docker
  (`run_parity_in_docker.sh`), scoped with `-run`, plus the cgo parity suites:
  `TestParityFreshParse`, `TestParityIncrementalParse`,
  `TestParityEditSession`, `TestParityHasNoErrors`, `TestParityIssue3Repros`,
  `TestParityGLRCanaryGo`,
  `TestParityGLRCanarySet`, `TestParityGLRCapPressureTopLanguages`,
  `TestParityHighlight`, and `TestParityScalaRealWorldCorpus`.
- Perf gate: use `scripts/run_randomized_benchmarks.sh` for before-and-after
  evidence (AGENTS.md section 8, Performance loop and metrics).
  `harnessgate -mode perf` is a quick fixed-order check on
  `./roottest/bench` (`-count=10` by default), not comparison evidence;
  `-bench-base <file>` compares its output with an earlier run through
  `cmd/benchgate`.

### When parity fails

1. Reduce to the smallest reproducer.
2. Add it as a named regression test or fixture next to the parity suite
   that found it.
3. Name the test in the `--run` list of a CI step in `.github/workflows/ci.yml`;
   each cgo step runs a fixed list, so a test that no step names never runs.
   Do not commit a one-off comparison that no step names: 122 such files had
   piled up by December 2026. Nothing ran them, so nobody saw that one no
   longer compiled and that seven expected differences from C which are gone.

## Run Parity Tests

A direct `go test` run defaults to `smoke` mode, a small representative
subset. `run_parity_in_docker.sh` defaults to `top50`; set
`GTS_PARITY_MODE=smoke` for the fast smoke gate. For local OOM diagnosis,
prefer the single-language Docker commands above instead of broad
host-side sweeps. The direct `go test` examples
below are best treated as CI/lab references, not the default local workflow.

```sh
go test . -tags treesitter_c_parity \
  -run '^TestParityFreshParse$|^TestParityIncrementalParse$|^TestParityHasNoErrors$|^TestParityIssue3Repros$|^TestParityGLRCanaryGo$|^TestParityGLRCanarySet$|^TestParityGLRCapPressureTopLanguages$|^TestParityGateCoverageRatchet$|^TestParityHighlight$' \
  -count=1 -v
```

Set `GTS_PARITY_MODE=top50` for the top-50 correctness lock set, or
`GTS_PARITY_MODE=exhaustive` for the full curated sweep and the larger
diagnostic suites:

```sh
GTS_PARITY_MODE=top50 \
go test . -tags treesitter_c_parity \
  -run '^TestParityFreshParse$|^TestParityIncrementalParse$|^TestParityHasNoErrors$|^TestParityTop50ParseSmoke$|^TestParityTop50ParseMaterializationTrends$' \
  -count=1 -v

GTS_PARITY_MODE=exhaustive \
go test . -tags treesitter_c_parity \
  -run '^TestParityFreshParse$|^TestParityIncrementalParse$|^TestParityHasNoErrors$|^TestParityIssue3Repros$|^TestParityGLRCanaryGo$|^TestParityGLRCanarySet$|^TestParityGLRCapPressureTopLanguages$|^TestParityGateCoverageRatchet$|^TestParityHighlight$|^TestParityHighlightAllGrammars$' \
  -count=1 -v

GTS_PARITY_MODE=exhaustive \
go test . -tags treesitter_c_parity \
  -run '^TestParityCorpusFreshParse$' \
  -count=1 -v

GTS_PARITY_MODE=exhaustive \
go test . -tags treesitter_c_parity \
  -run '^TestParityYAMLCorpus$|^TestParityYAMLCorpusStructural$|^TestParityYAMLCorpusSummary$' \
  -count=1 -v
```

Set `GTS_PARITY_COMPARE_HAS_ERROR=1` to make `compareNodes` also compare each
node's `HasError` flag. The default comparison checks type, span, named,
missing, child count, and field name, but not the error flag, so an error-flag
regression passes the default gate. The CI smoke gate sets the flag; the
top-50 ring keeps the default until it is measured with the flag on:

```sh
GTS_PARITY_MODE=smoke \
GTS_PARITY_COMPARE_HAS_ERROR=1 \
go test . -tags treesitter_c_parity \
  -run '^TestParityFreshParse$|^TestParityIncrementalParse$' \
  -count=1 -v
```

`run_parity_in_docker.sh` forwards the variable into the container.

## Run Top-50 Parity Benchmarks

`BenchmarkParityTop50ParseFull` prechecks gotreesitter-vs-C structural parity
for each selected language, then benchmarks both parsers side by side. Keep
local diagnosis narrow with `GTS_PARITY_BENCH_LANGS`; omit it only for CI/lab
top-50 sweeps.

```sh
GOMAXPROCS=1 GTS_PARITY_MODE=top50 GTS_PARITY_BENCH_LANGS=java,python,rust \
go test . -tags treesitter_c_parity -run '^$' \
  -bench '^BenchmarkParityTop50ParseFull/' \
  -benchmem -count=10 -benchtime=750ms
```

## Run Locked Canonical Incremental Benchmarks

`BenchmarkParityGoCanonicalIncremental` uses a versioned, hash-locked matrix
that distinguishes unchanged-snapshot identity, real-code incremental GLR
work, and recovery.
Every changed-source lane runs in both directions and requires fresh Go = C and
C incremental = fresh C, including exact deep digests, full spans, and accepted
stop state. Timing-eligible lanes also require Go incremental = fresh Go.
Runtime/profile assertions prove the named mechanism actually ran and reject
any unplanned full-parse fallback. The manifest never searches dynamically for
an easier edit.

Three manifest rows expect classifications the current classifier cannot
produce: `token_invariant_leaf_validation`, `accepted_error_base_merge_retry`,
and `scanner_state_incremental`. Those lanes fail until the classifier and
the manifest agree.

The unchanged-snapshot identity lane is a semantic control. It remains
timing eligible but is reported separately and must not be included in
representative real-code aggregates or performance headlines. The
representative aggregate contains only the four genuine real-code edit rows.

```sh
bash cgo_harness/docker/run_parity_in_docker.sh --cpus 1 -- \
  "cd /workspace/cgo_harness && GOMAXPROCS=1 go test . \
    -tags treesitter_c_parity -run '^$' \
    -bench '^BenchmarkParityGoCanonicalIncremental/' \
    -benchmem -count=10 -benchtime=750ms"
```

Run the same admission without timing. Publish its machine-readable receipt
under the ignored `cgo_harness/perf_scan/out` directory:

```sh
bash cgo_harness/docker/run_parity_in_docker.sh --cpus 1 -- \
  "cd /workspace/cgo_harness && GOMAXPROCS=1 \
    GTS_CANONICAL_GO_INCREMENTAL=1 \
    GTS_CANONICAL_INCREMENTAL_RECEIPT_OUT=perf_scan/out/canonical_incremental_before_state_receipt_v1.json \
    go test . \
    -tags treesitter_c_parity \
    -run '^TestCanonicalGoIncrementalParity$' -count=1 -v"
```

The receipt destination is removed before admission and replaced through a
same-directory atomic rename only after every lane matches its locked expected
outcome. This prevents a failed run from leaving a stale artifact while still
publishing only a fully admitted `status: passed` closure receipt. Paths outside
`cgo_harness` are rejected.

## Run Dynamic Real-Corpus Parser Benchmarks

`BenchmarkParityRealCorpusParse*` uses `cgo_harness/corpus_real/<language>`
fixtures and compares gotreesitter against the C tree-sitter runtime for full
parse, single-byte incremental edit, and no-edit incremental parse. Strict
structural parity is the default precheck.

```sh
GOMAXPROCS=1 GTS_REAL_CORPUS_BENCH_LANGS=go \
go test . -tags treesitter_c_parity -run '^$' \
  -bench '^BenchmarkParityRealCorpusParse(Full|IncrementalSingleByteEdit|IncrementalNoEdit)/go/' \
  -benchmem -count=10 -benchtime=750ms
```

Useful narrow-run knobs:

- `GTS_REAL_CORPUS_BENCH_LANGS=c,cpp,c_sharp`
- `GTS_REAL_CORPUS_BENCH_ORDER=path|largest|smallest`
- `GTS_REAL_CORPUS_BENCH_MAX_FILES=1`
- `GTS_REAL_CORPUS_BENCH_MAX_FILE_BYTES=20000`
- `GTS_REAL_CORPUS_BENCH_SKIP_MISMATCH=1` to benchmark only parity-clean files.
- `GTS_REAL_CORPUS_BENCH_ALLOW_MISMATCH=1` for timing-only diagnosis when the
  selected corpus exposes a known structural mismatch.

The gotreesitter incremental lanes report `edit_ns/op`, `parse_wall_ns/op`,
`reuse_ns/op`, `reparse_ns/op`, reused subtree and byte counts, new-node
counts, GLR stack and iteration counts, and token counts. The no-edit lane
reports zero parser work when the unchanged-tree fast path returns the previous
tree.

For cross-language optimization sweeps, use the Docker matrix runner. It runs
one language per container, keeps the raw logs,
and writes a ranked JSON/Markdown report with Go/C ratios and top attribution
buckets:

```sh
bash cgo_harness/docker/run_real_corpus_bench_matrix.sh \
  --langs go,python,rust,java,javascript,typescript,c \
  --count 5 \
  --benchtime 750ms
```

Useful matrix diagnosis presets:

```sh
# Time only parity-clean files when a language has known corpus mismatches.
bash cgo_harness/docker/run_real_corpus_bench_matrix.sh \
  --langs rust,javascript \
  --skip-mismatch

# Timing-only probe for a bounded C-family lane.
bash cgo_harness/docker/run_real_corpus_bench_matrix.sh \
  --langs c \
  --allow-mismatch \
  --max-file-bytes 20000
```

To rebuild a report from existing logs:

```sh
cd cgo_harness
go run ./cmd/real_corpus_bench_report \
  -input ../harness_out/real_corpus_bench_matrix/<run>/docker \
  -out-md ../harness_out/real_corpus_bench_matrix/<run>/REAL_CORPUS_BENCH_REPORT.md
```

## Other Harness Tools

These tools have no section above. Each one prints its flags with `-h`.

- `docker/run_parse_gap_report.sh` runs `cmd/parse_gap_report` in the
  parity Docker image. It times C and several Go modes (full parse, query,
  cursor walk, edit, no-op incremental) over `corpus_manifest.json`,
  `query_manifest.json`, and `edit_fixtures.json`, and writes `results.jsonl`
  and `summary.md` under `harness_out/parse_gap/`. Pass `--langs` and
  `--modes` to narrow a run.
- `cmd/go_c_timing_collect` runs one sealed benchmark executable on one
  sealed fixture for the locked Go/C timing board (`go_c_timing/`). It checks
  both SHA-256 hashes, starts the executable with `fexecve`, and writes an
  execution receipt and a raw sample frame (`-receipt`, `-sample`).
- `cmd/go_c_timing_verify` checks a sealed timing board without running it:
  `go run ./cmd/go_c_timing_verify -manifest BOARD.json -out RECEIPT.json
  -authority-public-key KEY`. It fails when the schema, identities, or ledger
  do not match.

## Run Parity Tests In Docker Sandbox

This keeps heavy parity runs isolated from your host/WSL memory space and
captures container failure metadata (`OOMKilled`, exit code, state error).

```sh
chmod +x cgo_harness/docker/run_parity_in_docker.sh
cgo_harness/docker/run_parity_in_docker.sh \
  --memory 8g \
  --cpus 4

# Optional: exclude one or more languages from parity loops in this run.
GTS_PARITY_SKIP_LANGS=scala \
  cgo_harness/docker/run_parity_in_docker.sh \
  --memory 8g \
  --cpus 4

# Optional: force the full exhaustive sweep inside the container.
GTS_PARITY_MODE=exhaustive \
  cgo_harness/docker/run_parity_in_docker.sh \
  --memory 8g \
  --cpus 4
```

Run strict Scala real-world parity in the same sandbox:

```sh
cgo_harness/docker/run_parity_in_docker.sh \
  --memory 8g \
  --cpus 4 \
  --strict-scala
```

Run against a specific worktree/repo root:

```sh
cgo_harness/docker/run_parity_in_docker.sh \
  --repo-root /path/to/worktree \
  --label glr-exp-a \
  --memory 8g \
  --cpus 4
```

Artifacts are written to `<out-root>/<timestamp>[-label]/` (default out-root is
`<repo-root>/harness_out/docker`):

- `container.log`
- `inspect.json`
- `metadata.txt`

## Run Multiple Worktree Experiments In Parallel

Use the experiment runner to fan out 2-3 bounded containers across different
worktrees while preserving per-experiment artifacts/metadata.

```sh
chmod +x cgo_harness/docker/run_parity_experiments.sh
cgo_harness/docker/run_parity_experiments.sh \
  --experiment main=/home/me/work/gotreesitter \
  --experiment glr-a=/home/me/work/gts-glr-a \
  --experiment glr-b=/home/me/work/gts-glr-b \
  --max-parallel 2 \
  --memory 6g \
  --cpus 2
```

You can also provide a custom command (applied to each experiment):

```sh
cgo_harness/docker/run_parity_experiments.sh \
  --experiment scala=/home/me/work/gts-scala \
  --max-parallel 1 \
  -- "cd /workspace/cgo_harness && GTS_PARITY_SCALA_REALWORLD_STRICT=1 go test . -tags treesitter_c_parity -run '^TestParityScalaRealWorldCorpus$' -count=1 -v"
```

Optional Scala real-world structural parity probe:

```sh
go test . -tags treesitter_c_parity \
  -run '^TestParityScalaRealWorldCorpus$' \
  -count=1 -v
```

Scala real-world probe modes:

- default: regression ratchet against pinned divergence baselines with stable budgets
- strict: exact parity required (zero divergences + no Go error nodes)

Strict mode command:

```sh
GTS_PARITY_SCALA_REALWORLD_STRICT=1 \
  go test . -tags treesitter_c_parity \
  -run '^TestParityScalaRealWorldCorpus$' \
  -count=1 -v
```

## Run Parity Breaker Sweeps (Opt-In)

Use breaker sweeps to aggressively search for structural/highlight parity
regressions via deterministic source mutations and optional real-corpus runs.
These tests are disabled by default.
They are discovery-oriented and may intentionally fail until divergences are
burned down.

```sh
cd cgo_harness
GTS_PARITY_BREAKER=1 \
GTS_PARITY_BREAKER_MAX_LANGS=50 \
GTS_PARITY_BREAKER_MAX_MUTATIONS=12 \
go test . -tags treesitter_c_parity \
  -run '^TestParityMutationSweepStructural$|^TestParityMutationSweepHighlight$' \
  -count=1 -v
```

Common controls:

- `GTS_PARITY_BREAKER_LANGS=go,scala,...` explicit language allow-list.
- `GTS_PARITY_BREAKER_PIN_LANGS=scala,...` force-priority languages into capped runs.
- `GTS_PARITY_BREAKER_MAX_LANGS=<n>` cap selected language count after filters.
- `GTS_PARITY_BREAKER_SHARDS=<n>` and `GTS_PARITY_BREAKER_SHARD_INDEX=<0..n-1>` deterministic sharding for parallel matrix runs.
- `GTS_PARITY_BREAKER_INCLUDE_DEGRADED=1` include known degraded languages in sweep selection.
- `GTS_PARITY_SKIP_LANGS=scala,...` exclude languages from parity loops (fresh/incremental/highlight/breaker).

Example: 3-way sharded matrix with Scala pinned across shards:

```sh
cd cgo_harness
for i in 0 1 2; do
  GTS_PARITY_BREAKER=1 \
  GTS_PARITY_BREAKER_SHARDS=3 \
  GTS_PARITY_BREAKER_SHARD_INDEX="$i" \
  GTS_PARITY_BREAKER_PIN_LANGS=scala \
  GTS_PARITY_BREAKER_MAX_LANGS=40 \
  GTS_PARITY_BREAKER_MAX_MUTATIONS=12 \
  go test . -tags treesitter_c_parity \
    -run '^TestParityMutationSweepStructural$' \
    -count=1 -v &
done
wait
```

Optional real-corpus structural sweep from a generated manifest:

```sh
cd cgo_harness
GTS_PARITY_BREAKER=1 \
GTS_PARITY_BREAKER_CORPUS_MANIFEST=../harness_out/corpus_degraded7/manifest.json \
GTS_PARITY_BREAKER_CORPUS_MAX_FILES=2 \
GTS_PARITY_BREAKER_CORPUS_MAX_BYTES=65536 \
go test . -tags treesitter_c_parity \
  -run '^TestParityBreakerRealCorpusStructural$' \
  -count=1 -v
```

## Run Corpus Parity (`dump.v1`)

This command compares `gotreesitter` vs the native C oracle, emits `dump.v1`
artifacts for both runtimes, writes JSONL results, and updates `PARITY.md`.

```sh
go run -tags treesitter_c_parity ./cmd/corpus_parity \
  --lang top10 \
  --corpus ./corpus \
  --out ./parity_out/results.jsonl \
  --artifact-dir ./parity_out/dump_v1 \
  --artifact-mode failures \
  --scoreboard ./PARITY.md
```

Notes:

- `--lang` accepts `top10` (default), a single language (`go`), or a comma-separated list.
- For multiple languages, corpus layout is `--corpus/<language>/**`.
- For a single language (`--lang go`), `--corpus` can point directly at that language directory.
- `--artifact-mode failures` is recommended for large real-corpus sweeps; it keeps dump artifacts only for failing files.
- `--fail-on-mismatch` is recommended for gate runs; it still writes JSONL and artifacts, then exits non-zero if any row has `pass=false`.
- `--workers N` parallelizes files within each language with one Go parser and one C parser per worker. The default is `1`; use higher values only inside a memory-bounded container and pair them with matching CPU/GOMAXPROCS limits. JSONL output remains sorted by input file order.

## Shrink a Go-versus-C Mismatch

`gts_mismatch` turns a disagreeing input into a small reproducer. It parses
once with Go's public route and once with the locked C oracle, then shrinks
the input with delta debugging while Go still differs from C with the same
first-divergence signature and the same C error state.

The compact route and `-mode minroute` are retired: `-route compact`,
`-mode minroute`, and `-no-conflict-policies` now fail explicitly instead of
being silently ignored. `-route auto` resolves to the public (`default`)
route. For machine-reader compatibility `check` still emits a `compact`
field, now always `{"route":"compact","compact_route":"unavailable",...}`
with `match=false`; the public result is in `default`, whose `routes` summary
is `default-match`/`default-mismatch`. Likewise `receipt-check` reports
`compact_route:"unavailable"` and `compact_match:false`. Session steps carry
the shared D8 verdict (`d8_comparison`, `d8_pass`): on an ErrReuse error step
Go incremental is compared with incremental C and Go fresh with fresh C, so
a permitted C split produces no triage finding.

```sh
# Compare the public Go route with C on one file.
go run -tags treesitter_c_parity ./cmd/gts_mismatch -mode check -grammar bash -in case.sh

# Shrink it; the result goes to case.min.sh.
go run -tags treesitter_c_parity ./cmd/gts_mismatch -mode min -grammar bash -in case.sh -out case.min.sh

# Print the Go and C trees.
go run -tags treesitter_c_parity ./cmd/gts_mismatch -mode show -grammar bash -in case.min.sh
```

Other modes:

- `-mode session -in FILE` replays the grammar receipt edit session (72
  single-character edits) and prints one JSON line per step. With `-dump DIR`
  it writes the texts of steps that fail their D8 incremental/fresh
  counterpart comparison.
- `-mode incmin -before A -after B -out PREFIX` shrinks one edit while the Go
  incremental tree still differs from a fresh Go parse, and writes
  `PREFIX.before` and `PREFIX.after`. `-mode incshow` prints the trees.
- `-mode chainmin -in FILE -route ROUTE -step N -out PREFIX` finds the shortest
  receipt-edit suffix ending at step `N` that still reproduces an incremental
  versus fresh Go mismatch, then shrinks its starting text and edit list. It
  writes `PREFIX.start` and `PREFIX.edits.json`.
- `-mode triage -receipt RECEIPT.json -corpus ROOT` shrinks every failing
  fresh-parity file of one grammar receipt and the first failing session
  steps, and prints one classified JSON line per finding. The class is a
  heuristic: it reads the C error state, the first differing leaf (and whether
  an external scanner produced it), and the first structural divergence.

- `-mode receipt-check -receipt RECEIPT.json -corpus ROOT` re-checks every
  sampled fresh-parity file of a receipt, passing or failing, and prints one
  JSON line per file. Run it before and after a change to count files that
  start or stop matching C. Each source is authenticated against the receipt
  (grammar, confined corpus path, SHA-256, byte count); a changed or
  unavailable source emits a failed row and the command then fails.
- `-mode recovery-equiv -receipt RECEIPT.json -corpus ROOT [-in GLOB]` scores
  texts on which C reports an error against recovery-equivalence criteria:
  root HasError agreement, overlapping ERROR/MISSING spans, and identical
  named nodes outside error regions. Unreadable, malformed-glob, and failed
  evaluations are counted and summarized on stderr, and the first failure is
  returned after the remaining rows.

The opt-in Lean 4 grammar is not supported.

## Build Real Corpus (Lock-Pinned)

Use the corpus builder to materialize production-grade real corpus fixtures from
`grammars/languages.lock` pinned upstream commits:

```sh
cd cgo_harness
GOWORK=off go run ./cmd/build_real_corpus \
  -profile testdata/top50_manifest.json \
  -out corpus_real
```

Notes:

- Selection is deterministic and bucketed (`small`, `medium`, `large`) per language.
- Selection targets `small`/`medium`/`large` buckets per language, with deterministic fallback when one bucket has no candidates.
- Combine `-profile` with `-langs` to rebuild a validated profile subset.
- The builder clears each selected language directory before it writes files.
- Use `-merge-existing` to retain unselected manifest entries during a subset refresh.
- Source files are pulled from pinned upstream commits and recorded in
  `cgo_harness/corpus_real/manifest.json` with SHA256 + source path metadata.
- Validate corpus quality bar:

```sh
cd cgo_harness
GTS_REAL_CORPUS_MANIFEST=corpus_real/manifest.json \
  go test . -run TestRealCorpusManifestQuality -count=1
```

- Use this corpus with the parity runner:

```sh
go run ./cmd/harnessgate -mode correctness \
  -real-corpus-dir cgo_harness/corpus_real \
  -real-corpus-langs top50
```

- Produce an explicit L3/L4 board from the manifest + parity results:

```sh
cd cgo_harness
GOWORK=off go run ./cmd/real_corpus_board \
  --manifest corpus_real/manifest.json \
  --results ../harness_out/03_real_corpus_results.jsonl \
  --out-json ../harness_out/03_real_corpus_board.json \
  --out-md ../harness_out/03_real_corpus_board.md \
  --l4-limit 20
```

Notes:

- `L3` is all `medium` entries present in the built manifest.
- `L4` is all `large` entries by default, or the top `N` heavy-duty languages by
  max large-file bytes when `--l4-limit` is set.
- `cmd/harnessgate` can generate the same board directly when passed
  `-real-corpus-manifest` and optional `-real-corpus-l4-limit`.

## Focused Grammargen Targets

For the current high-value grammargen lane, use the focused Docker runner:

```sh
bash cgo_harness/docker/run_grammargen_focus_targets.sh --mode real-corpus --langs typescript
bash cgo_harness/docker/run_grammargen_focus_targets.sh --mode cgo --langs typescript
```

The default lane is `css`, `javascript`, `typescript`, `tsx`, `c`, `c_sharp`,
`cobol`, and `fortran`; `cpp` and `cuda` run only with `--langs`. Keep local
diagnosis to one `--langs` value at a time. Each real-corpus grammar runs in
its own container, and the direct grammargen-vs-C oracle also runs one
language at a time. That keeps OOMs contained to a single target instead of
killing the host. `css`, `cpp`, `cuda`, and `fortran` are real-corpus-only:
`css`, `cpp` and `cuda` until they have approved
`grammargen_cgo_parity_floors.json` entries, and `fortran` because the direct
C-oracle harness does not expose it.

For Fortran real-corpus work, the single-grammar runner and focused target lane
now default to a tighter bounded preset unless you explicitly override it or
pass `--unsafe-fortran-defaults`: `--memory 3g`, `--cpus 1`, `--pids 512`,
`GOMAXPROCS=1`, `GOFLAGS=-p=1`, `GOT_LALR_LR0_CORE_BUDGET=160000000`, and
`GTS_GRAMMARGEN_REAL_CORPUS_GENERATE_TIMEOUT=15m`.

The underlying real-corpus test accepts a durable checkout root through
`GTS_GRAMMARGEN_REAL_CORPUS_ROOT`; use
`GTS_GRAMMARGEN_REAL_CORPUS_ONLY=<grammar>` to keep a direct run scoped to one
grammar:

```sh
GTS_GRAMMARGEN_REAL_CORPUS_ENABLE=1 \
GTS_GRAMMARGEN_REAL_CORPUS_ROOT=/path/to/grammar-checkouts \
GTS_GRAMMARGEN_REAL_CORPUS_ONLY=markdown_inline \
go test ./grammargen \
  -run '^TestMultiGrammarImportRealCorpusParity$' -count=1 -v
```

For the Docker runners, pass `--seed-dir <path>` to either
`run_grammargen_real_corpus_in_docker.sh` or
`run_grammargen_focus_targets.sh`; the seed directory must be under the
repository root and is copied into the container's configured corpus root.
Split-grammar repositories such as Markdown and XML need no additional flag:
the test probes the grammar package root above `src/grammar.json` for its corpus
before falling back to the repository root.

## Run C Baseline Benchmarks

```sh
GOMAXPROCS=1 go test . -run '^$' -tags treesitter_c_bench \
  -bench 'BenchmarkCTreeSitterGoParseFull|BenchmarkCTreeSitterGoParseIncrementalSingleByteEdit|BenchmarkCTreeSitterGoParseIncrementalNoEdit' \
  -benchmem -count=10 -benchtime=750ms
```

`treesitter_c_bench` and `treesitter_c_parity` use the same
`COracleLanguage` binding and the exact grammar commit from
`grammars/languages.lock`. The Go baseline therefore no longer uses the
unrelated smacker runtime or its bundled grammar. This in-process transport is
for parity and diagnostic calibration: the upstream runtime is statically
included in the Go test binary, while the locked grammar is compiled with
`-O2` and loaded as a shared object. It is not the static publication oracle.

Inspect the full runtime, grammar, compiler, linkage, artifact path and SHA-256
before measuring:

```sh
go test . -tags treesitter_c_bench \
  -run '^TestCOracleContractPreflight$' -count=1 -v
```

The binding and runtime sources are reproduced by commit in
`internal/coracle`, with their provenance in `upstream.json`. The harness
module uses a local replacement, so fetching the vanished binding tag is
unnecessary. See [oracle/README.md](oracle/README.md) for the source refresh
and verification commands.

These harnesses are intentionally kept in a separate module so the root
`gotreesitter` module remains pure-Go in dependency metadata.

## Run Pure-C Runtime Matrix (No CGo)

This compares against the tree-sitter C runtime compiled directly with `gcc`/`g++` and does not execute through Go cgo bindings. It compiles the C runtime bundled with `smacker/go-tree-sitter` (an older runtime), not the pinned C oracle, so its ratios are not oracle ratios.

```sh
./pure_c/run_matrix.sh
```

The matrix currently runs full-parse benchmarks for:

- `c`
- `go`
- `java`
- `html`
- `lua`
- `toml`
- `yaml`

## Run Pure-C Go Incremental Benchmark (No CGo)

This is the publication C oracle. It checks out and records these exact inputs:

- `github.com/tree-sitter/go-tree-sitter` `v0.25.0`, binding commit
  `adc13ffd8b2c0b01b878fda9f7c422ce0df5fad3`;
- upstream tree-sitter runtime commit
  `10eb5ac119eec9cb4267a8e035066473983f5f3a` (`0.27.1`);
- tree-sitter-go commit from `grammars/languages.lock`, currently
  `2346a3ab1bb3857b48b29d779a1ef9799a248cd7`.

The runtime and grammar are compiled with fixed `-O2` flags, archived, and
statically linked into one standalone benchmark executable. The platform C
library still follows the host toolchain. The runner prints compiler identity,
source hashes, artifact path/SHA-256, and a `gts-deep-tree-v1` structural digest
before timing. Set `GTS_C_ORACLE_EXPECTED_DEEP_SHA256` to require a digest
already admitted by gotreesitter and the cgo parity transport.

The synthetic LR control reproduces full parse, incremental single-byte edit,
random-edit, and no-edit numbers:

```sh
./pure_c/run_go_benchmark.sh
```

Optional arguments:

```sh
./pure_c/run_go_benchmark.sh <func_count> <full_iters> <inc_iters> [source.go]
```

Example:

```sh
./pure_c/run_go_benchmark.sh 500 2000 20000
```

Passing a real Go source file runs the full-parse lane only. The artifact does
one untimed warm parse and deep validation before its internal timing loop:

```sh
./pure_c/run_go_benchmark.sh 500 2000 20000 ../internal/engine/query_compile.go
```

Validate that the static and cgo transports produce the frozen deep digest on
all four canonical fixtures:

```sh
go test . -tags treesitter_c_bench \
  -run '^TestCOracleStaticDeepParity$' -count=1 -v
```

The publication driver `pure_c/run_canonical_go_full_parse.sh` builds
`./roottest/bench` and runs `BenchmarkGoParseWarmRealDFA` on the locked
fixtures, with `GOMAXPROCS=1`. It cannot yet produce a receipt: the missing
`multi_iters/op` metric is one known blocker, not necessarily the only
one (the driver's floors for `max_stacks` and `multi_tokens` are stricter
than the Go fixture floors and were not measured). Today the driver runs
a one-iteration probe of the `rewrite` fixture and stops there, in
preflight, before C-oracle, calibration, and sampling work, with a
`publication blocked` message naming the missing metric.

## Run Go Head-to-Head Comparison

`./pure_c/run_go_head_to_head.sh` runs a `gotreesitter` Go lane and a pure-C
runtime lane (no cgo). Its Go lane runs `BenchmarkGoParseFull`,
`BenchmarkGoParseIncrementalSingleByteEdit`,
`BenchmarkGoParseIncrementalRandomSingleByteEdit`, and
`BenchmarkGoParseIncrementalNoEdit` from `./roottest/bench`, with
`GOT_BENCH_FUNC_COUNT` set from its first argument (default 500).

## Run Multi-Language Head-to-Head Matrix

This runs:

- pure-C runtime matrix (`c`, `go`, `java`, `html`, `lua`, `toml`, `yaml`)
- matching `gotreesitter` benchmarks
- a combined summary table with per-language speedup ratios

```sh
./pure_c/run_matrix_head_to_head.sh
```

## Run Full Claim Suite (3-way, multi-size, repeated)

This suite covers one generated Go source. For 38 fixtures in 23 grammars, with
highlight queries, use `BenchmarkRuntimes`
([docs/benchmarks.md](../docs/benchmarks.md#compare-gotreesitter-the-cgo-binding-and-plain-c)).

`./pure_c/run_claim_suite.sh` repeats benchmarks for `gotreesitter` (pure Go),
the C runtime through cgo, and the C runtime compiled directly with GCC, and
writes a median-based `report.md` (set `RUNS` and `SIZES` to change the
repetitions and sizes, and `OUT_DIR` for the output root). Its pure-Go lane
runs `BenchmarkGoParseFull`, `BenchmarkGoParseIncrementalSingleByteEdit`,
`BenchmarkGoParseIncrementalRandomSingleByteEdit`, and
`BenchmarkGoParseIncrementalNoEdit` from `./roottest/bench`, with
`GOT_BENCH_FUNC_COUNT` set to each size; the cgo lane stays in `cgo_harness`
(`go test .`).

## Live Pinned-C Admission Fuzz & D8 Split Replay

- `cgo_harness/docker/verified_parity_image.sh` verifies and returns the pinned
  parity harness Docker image digest.
- `cgo_harness/docker/run_admission_fuzz.sh <target> <fuzztime|seeds>` runs
  `FuzzAdmissionRouteEquality`, `FuzzJavaScriptAdmissionRouteEquality`, or
  `FuzzTokenInvariantTypeScriptNumericFreshParity` with the compiled pinned-C
  oracle binary mounted at `$GTS_ADMISSION_C_ORACLE`, verifying D8 error-tree
  splits via `cgo_harness/admission_split_witness_c_test.go` and
  `cgo_harness/d8_replay_c_test.go`.
