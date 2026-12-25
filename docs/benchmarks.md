# BENCH — canonical performance claims and how to reproduce them

This is the single authoritative page for gotreesitter performance claims.
Each number on this page names its source: a commit, a CI run, or a file in
the `evidence` release. A number without a source is not a claim.

Put results in the pull request body, and attach raw files to the GitHub
release named `evidence`. Do not commit benchmark results or raw logs to
this repository. Anything not on this page is not a claim.

## The one-paragraph story

gotreesitter parses most files faster than tree-sitter's C runtime, and it is
pure Go: it has no cgo, cross-compiles anywhere Go does (including `wasip1`), and
stays fully visible to `go test -race`. Over 2,228 real files in all 206 bundled
languages, a full parse takes 0.58 times as long as with the C runtime in a
process of its own (median). The slowest file takes 1.40 times as long. See
[Speed against plain C](#speed-against-plain-c).

## Canonical benchmark status

The generated 500-function Go source is a historical straight-LR control. It
contains no imports, selectors, methods, types, comments, strings, or
control flow, and it never forks under the current parser. It remains
useful for tracking the incremental fast paths and single-stack
regressions, but it is not a representative full-parse headline.

Use `BenchmarkGoParseWarmRealDFA` on the locked real-Go fixtures for
representative human-authored Go source. Report generated code separately;
do not blend it into a human-code result.

### Where the benchmarks live

Go benchmarks live in `./roottest/bench`:

- `BenchmarkGoParseFullDFA` measures a full parse of the generated Go source.
- `BenchmarkGoParseIncrementalSingleByteEditDFA` edits one byte, then
  reparses incrementally. It allocates one scratch buffer after
  `b.ResetTimer()`, so its `B/op` includes that buffer spread over `b.N`.
- `BenchmarkGoParseIncrementalNoEditDFA` reparses incrementally without an
  edit.
- `BenchmarkGoParseWarmRealDFA` measures warm full parses of the locked
  real-Go fixtures. Admission and one warm-up parse happen before the timed
  region; each timed operation owns and releases one validated tree.

C benchmarks live in the `cgo_harness` module, in files such as
`cgo_harness/benchmark_c_baseline_test.go`, under the `treesitter_c_bench`
build tag. They include `BenchmarkCTreeSitterGoParseFull`,
`BenchmarkCTreeSitterGoParseIncrementalSingleByteEdit`, and
`BenchmarkCTreeSitterGoParseIncrementalNoEdit`. Run them from the
`cgo_harness` directory; see Reproduction below.

### Editor-latency (O(edit)) status

The editor-latency gate runs only in the heavy CI tier (a pull request with
the `ci:full` label, or a manual run), as one `editor_latency` job per
language that the `build` aggregate checks. Each job compares the exact PR base and head on one pinned CPU. Any edit cell whose
median paired Go latency rises by more than **5%** fails the job; C slowdown
cannot excuse a Go regression. Cancellation, incomplete evidence, oracle
drift, a correctness failure, and a counter-gate failure also block the job.
The job writes `METRIC:` lines to the job log and a GitHub job summary; the
workflow uploads no artifact.

The surface follows the first eight languages in
[`grammars/update_tier1_top50.txt`](../grammars/update_tier1_top50.txt): TypeScript,
TSX, JavaScript, Python, Java, C#, PHP, and Bash. Go and PowerShell are included
as supplemental controls for the reported regressions. The
[manifest](../cgo_harness/editor_latency/fixtures.json) pins whole human-authored
files, immutable upstream commits, hashes, and every edit. Each file receives
a one-byte replacement and undo, a 100-byte comment insertion and deletion,
and a 17-keystroke EOF append. Typing starts after a complete comment prefix
or a PowerShell variable prefix; malformed-prefix recovery remains outside
this receipt.

Every step first passes fresh Go = incremental Go = fresh C = incremental C,
using deep tree digests, both profiled and public Go APIs, complete roots,
accepted parses, and unchanged immutable C snapshots. Correctness runs in
Docker one language at a time before the paired 2% counter ledger and timing.
The C oracle is the locked C reference runtime and pinned Go binding (fingerprinted in `cgo_harness/internal/coracle/upstream.json`) together with the locked `-O2` grammars (pinned in `grammars/languages.lock`). Both revisions use exactly the same driver and oracle.

Timing uses twenty matching shuffle seeds, alternating base/head order,
Go-C-C-Go samples, `GOMAXPROCS=1`, `GOWORK=off`, `-count=1`, `750ms`, and
`-benchmem` through `scripts/run_randomized_benchmarks.sh`. An operation is a
complete session; the receipt normalizes it per edit. It times `Tree.Edit`,
reparse, and previous-tree release. Fresh Go resets and C snapshot restoration
are excluded. C allocation numbers cover the Go binding, including the tiny
typing snapshot clone, rather than native allocation. See the
[protocol and reproduction command](../cgo_harness/editor_latency/README.md).

Each run keeps its receipt in the runner's job folder. Only the job log (with
the `METRIC:` lines) and the job summary are kept; the workflow uploads no
artifact. The corpus lock is never committed.

The fixed manifest selects whole files and valid typing seeds that pass every
step; it never selects or skips fixtures at run time.

## The one C oracle

Every new "versus C" claim names and fingerprints the same oracle inputs:

- upstream C reference runtime pinned at commit
  `10eb5ac119eec9cb4267a8e035066473983f5f3a` (`cgo_harness/internal/coracle/upstream.json`);
- `github.com/tree-sitter/go-tree-sitter` wrapper commit
  `adc13ffd8b2c0b01b878fda9f7c422ce0df5fad3` for in-process parity, with its
  sources vendored in `cgo_harness/internal/coracle`;
- tree-sitter-go commit
  `2346a3ab1bb3857b48b29d779a1ef9799a248cd7`, from
  `grammars/languages.lock`;
- C runtime and grammar compiled with `-O2` into the static publication
  artifact, with compiler identity, flags, and artifact SHA-256 in the receipt.

Receipts and ratios published before the oracle pin moved to
`10eb5ac119eec9cb4267a8e035066473983f5f3a` measured against commit
`f5afe475deb7c0bae6407fb776c76824f717bb61` and stay as recorded; they are not
re-measured. New "versus C" claims fingerprint the current pinned oracle commit.

The in-process cgo parity transport and the static throughput artifact must
consume those same runtime and grammar sources. The former
`treesitter_c_bench`/`treesitter_c_parity` binding split is a harness defect,
not an accepted source of two oracles.

### Two C baselines

The same C runtime and grammar can run in two ways, and the times differ a lot.
Every "versus C" time names the one it used:

- **CGo binding**: C through the official Go binding,
  `github.com/tree-sitter/go-tree-sitter`, which is what a Go program would use
  instead of gotreesitter. The binding gives the C runtime an allocator that
  calls back into Go, so every C allocation and release crosses into Go.
- **Plain C**: a C program, [`cgo_harness/pure_c/plain_c.c`](../cgo_harness/pure_c/plain_c.c),
  in a process of its own. It has one thread, the C library's allocator, and a
  runtime built with `-O3 -DNDEBUG`. No Go code runs in it.

A result that beats the CGo binding does not show that gotreesitter is faster
than C. Report both ratios. These C times are CGo binding times:
`BenchmarkCcore`, the editor-latency gate, and `go_c` and `c.ns_per_op` in the
cliff report.

## Canonical real-Go full-parse matrix

The real-Go full-parse benchmarks use immutable snapshots of clean,
human-authored Go:

| Fixture | Bytes | SHA-256 |
|---|---:|---|
| `rewrite.go` | 5,116 | `74c0705f8729670559492fb5460a01b2a1a2a109928e1aeb52736e485e8ff097` |
| `query_compile.go` | 20,168 | `b788ee19b0075f0b9b567a9f93ea657e715bc8a6a40a99d3ca5c761404e71894` |
| `language.go` | 41,387 | `009aa9fd5352c712f3839670c7df8a9b00ae878ee20dc88131a438b2d5edfd9a` |
| `grammargen/lr.go` | 235,626 | `a7e4a1a64b25a60aea36183b9d6d53dcd9240942cdb10e67a3cf9e6ce30f95b2` |

Report generated code separately and never blend it into the human-code
result.

The publication driver `cgo_harness/pure_c/run_canonical_go_full_parse.sh`
builds `./roottest/bench` and runs `BenchmarkGoParseWarmRealDFA` on the four
fixtures above, with `GOMAXPROCS=1`. It cannot yet produce a receipt: the
missing `multi_iters/op` metric is one known blocker, not necessarily the
only one (the driver's floors for `max_stacks` and `multi_tokens` are
stricter than the Go fixture floors and were not measured). Today the
driver runs a one-iteration probe of the `rewrite` fixture and stops
there, in preflight, before C-oracle, calibration, and sampling work,
with a `publication blocked` message naming the missing metric.

This driver has therefore not produced a result for the current engine yet.
Earlier results measured the deleted engine, so they are not current claims.

## Speed against plain C

"Plain C" is the C runtime in a process of its own; see
[Two C baselines](#two-c-baselines). Each number is the time of gotreesitter
divided by the time of plain C. Below 1, gotreesitter is faster.

### Full parse, all 206 languages

| | Median | 90th percentile | Slowest | Limit for v1.0 |
| --- | --- | --- | --- | --- |
| 2,228 files | 0.58 | 0.81 | 1.40 (a Dhall file of 1 KB) | median 3, file 5 |
| Medians of the 206 languages | 0.57 | 0.78 | 1.10 (HTML) | |
| Medians of the top 50 languages | 0.59 | 0.81 | 1.10 (HTML) | median 2.5, language 4 |

gotreesitter is slower than plain C in 56 of the files, and in the median of four
languages: HTML, Vue, RON and COBOL. The trees are the same: type, depth and byte
range of every node. The one exception is a NUL character in an Earthfile, whose
name is empty in C.

Commit `299f42e5c`, 23 December 2026, Intel Core Ultra 9 285, Go 1.25.1,
`GOMAXPROCS=1`, one pinned core. The files have 1 to 39 KB, and there are up to 14
for each language, most from open-source projects. Each time is the fastest of
eight samples of about 15 ms, in the order Go, C, C, Go. Other programs ran on
other cores, so read a difference of a few percent as noise. The program, the list
of files and all times are in
[`full-parse-206-languages-2026-12-23.tar.gz`](https://github.com/odvcencio/gotreesitter/releases/download/evidence/full-parse-206-languages-2026-12-23.tar.gz).

### Parse, edit and highlight query, 38 files

The cliff report runs every night on 38 files in 23 languages, on shared
runners. It shows the direction; a release is judged by the randomized
benchmark. The [run of 22 December 2026](https://github.com/odvcencio/gotreesitter/actions/runs/51281321436)
on commit `a9bc9b7e3`:

| | Median | Slowest file | Limit for v1.0 |
| --- | --- | --- | --- |
| Full parse | 0.69 | 0.95 | median 1.0, file 1.5 |
| One-byte edit and reparse | 1.14 | 1.49 | median 1.0, file 1.5 |
| Highlight query | 0.86 | 1.39 | median 1.0, file 1.5 |

## Go-vs-C fleet scoreboard (full parse, real corpora)

Source of truth: [`cgo_harness/perf_scan/perf_ratio_budgets.json`](../cgo_harness/perf_scan/perf_ratio_budgets.json).
It covers 204 of 206 languages. D and F# remain held out pending memory analysis.
This 204/206 cohort is the Go-vs-C benchmark/budget cohort only, with D and F#
held out; it is distinct from the 206/206 certified grammar set, which covers
all 206 bundled grammars (see [roadmap.md](roadmap.md) and
[README.md](../README.md)).
The budget's `known_budget_class_gaps` field names each gap.

The checked-in ratio budget was seeded on 2026-07-11 on the deleted engine.
It is a historical ratchet, not a current measurement; see
[`cgo_harness/perf_scan`](../cgo_harness/perf_scan/README.md).

Fleet report reduction can preserve a terminal shard only when it carries
the closed status `no_static_c_oracle`, `no_corpus`, or `no_corpus_files`
and carries no measurement or oracle payload. These rows remain fatal
closure findings, and the combined oracle-language manifest omits them.
Certification still rejects them; both modes reject missing, generic,
contradictory, or mixed identity evidence.

## Memory of a parsed tree

A finished tree takes about as much memory as plain C's: 1.04 times as much for
2,227 real files together, and 1.01 times for the 1,703 of them without a syntax
error. A small file takes more.

| File size | Files | gotreesitter, mean per tree | Plain C | Ratio |
|---|---:|---:|---:|---:|
| Under 2 KB | 801 | 58 KB | 42 KB | 1.38 |
| 2 to 8 KB | 936 | 135 KB | 124 KB | 1.09 |
| 8 to 32 KB | 437 | 573 KB | 567 KB | 1.01 |
| 32 to 90 KB | 36 | 1,710 KB | 1,712 KB | 1.00 |
| Over 90 KB | 17 | 3,837 KB | 4,012 KB | 0.96 |

The nodes are in pages of 256, and a tree has at least one page, so the smallest
tree holds about 26 KB. That is why small files take more than in C, which
allocates each node on its own.

The files are in 186 languages. For gotreesitter the table shows how much the heap
grew, after a garbage collection. For plain C it shows the memory that `malloc`
gave out, with its overhead. Neither side counts the source text.
[Numbers for each file, and the two programs](https://github.com/odvcencio/gotreesitter/releases/download/evidence/tree-memory-2026-12-23.tar.gz)
(23 December 2026, linux/amd64, Go 1.25.1).

## Methodology

1. **Correctness and performance are separate gates.** Before timing, every
   fixture must be clean and full-span. It must preserve exact symbol, byte
   and point ranges, named/extra/missing flags, field ownership, and child
   order against the locked C oracle. See `cgo_harness/`.
2. **Ratchets, not snapshots.** Perf budgets only tighten
   (`cmd/benchgate`, `perf_scan` hard zero-cliff gate); parity exemptions
   only shrink (currently zero).
3. **Benchmark identity fails closed.** The harness records fixture bytes,
   runtime commit, grammar commit, compiler, flags, and the C artifact
   hash. A mismatch aborts admission instead of silently producing another
   ratio.
4. **Lifecycle and warm state are symmetric.** Each backend receives an
   untimed warm parse; the timed lane includes parse, first root
   validation, and tree release/close. The harness measures cold
   construction/loading separately.
5. **Benchmark integrity is audited.** A full-parse benchmark must run the
   tree-building path, must use a workload that forks, and must use the same
   grammar artifact in the C lane.
   Report a measurement as measured, not adjusted to fit an expectation.
6. **Quiet-host discipline.** Publication runs use `GOMAXPROCS=1`, a pinned
   core, ten process-isolated samples per backend and fixture in five
   paired Go-C-C-Go cycles, at least 750 ms of internal timing, and Go
   `benchmem`. Contended-box measurements are smoke evidence only.
7. **Memory changes keep parity.** A memory change ships with exact Go/C S-expression and deep parity on the same witness. A memory win that breaks the selected tree does not merge.

## Multi-workload tracking

```sh
go run ./cmd/benchmatrix --count 10   # bench_out/matrix.{json,md} + raw logs
```

The default matrix includes a bounded, warmed language-family full-parse
group reported in MB/s, plus the Go/editor lanes above.

## Reproduction

Use `scripts/run_randomized_benchmarks.sh` for before-and-after timing
evidence. By default it runs 20 shuffle seeds (from seed 1), one process
per seed, with `GOMAXPROCS=1`, `-count=1`, `-benchtime=750ms`, `-benchmem`,
and a shuffled benchmark order. The output path must not already exist.

```sh
# Current directory only:
bash scripts/run_randomized_benchmarks.sh --output /tmp/gotreesitter-bench.txt

# Before and after. Replace <baseline-checkout> with a directory that
# holds the baseline revision:
bash scripts/run_randomized_benchmarks.sh \
  --output /tmp/gts-after.txt \
  --baseline-root <baseline-checkout> \
  --baseline-output /tmp/gts-before.txt
```

`scripts/bench_baseline.sh` runs the generated-Go trio
(`BenchmarkGoParseFullDFA`,
`BenchmarkGoParseIncrementalSingleByteEditDFA`, and
`BenchmarkGoParseIncrementalNoEditDFA`) through the same randomized runner
and requires each name once per process:

```sh
bash scripts/bench_baseline.sh /tmp/gts-trio.txt
```

A single fixed-order run is a local check, not comparison evidence:

```sh
# Real-code Go full-parse lane:
GOMAXPROCS=1 go test ./roottest/bench -run '^$' \
  -bench '^BenchmarkGoParseWarmRealDFA$' -benchmem -count=1 -benchtime=750ms
```

C baseline benchmarks run from the `cgo_harness` module:

```sh
cd cgo_harness
GOMAXPROCS=1 go test . -run '^$' -tags treesitter_c_bench \
  -bench '^BenchmarkCTreeSitterGoParseFull$' -benchmem -count=1 -benchtime=750ms
```

### Compare gotreesitter, the CGo binding and plain C

`BenchmarkRuntimes` in `cgo_harness` times two operations in all three runtimes:

- `op=parse`: a fresh parse and the release of its tree.
- `op=keystroke`: what an editor does after each key. It changes one byte of the
  tree that the last highlight query read, reparses, releases the old tree, and
  runs the grammar's highlight query on the new tree. `edit-ns/op` is the time up
  to the query, and `highlight-query-ns/op` is the time of the query.

The order matters. gotreesitter builds a node the first time that a query returns
it, and C does not, so a benchmark that runs a query twice on one tree leaves that
work out. A query between two edits also pushes the parser's data out of the
processor's cache. The editor-latency lane edits trees that no query has read, so
its times are lower than the edits in an editor that highlights with queries.

The benchmark uses the query API because all three runtimes have it. It is not the
fastest way to highlight with gotreesitter: `Highlighter` reads the tree without
building nodes.

The benchmark fails when the runtimes disagree on a node or a match. The `B/op` and
`allocs/op` of plain C count only the Go code that drives it.

`GTS_CLIFF_LANGUAGE` names a fixture from the
[cliff fixtures](../internal/benchfixtures/testdata/cliffs/README.md), such as
`go_debug_elf`. The output path must not already exist:

```sh
bash cgo_harness/docker/run_parity_in_docker.sh -- "cd /workspace/cgo_harness &&
  GTS_CLIFF_LANGUAGE=go_debug_elf bash ../scripts/run_randomized_benchmarks.sh \
    --package . --tags treesitter_c_parity --bench-regex '^BenchmarkRuntimes\$' \
    --output /workspace/harness_out/runtimes.txt"
benchstat -col /runtime harness_out/runtimes.txt
```

The nightly cliff report runs the same operations on all 38 fixtures and puts
the table in its job summary, with the two halves of a keystroke as "edit" and
"highlight query". It uses a shared runner, so its times show direction only.

The highlight query runs without its text predicates, such as `#match?`. The C
library only hands predicates to its caller, so plain C would otherwise do less
work than the other two.

Correctness and performance are gated separately. For Go-vs-C real-corpus
timing, see [`cgo_harness/perf_scan`](../cgo_harness/perf_scan/README.md); its
ratchet records caveats, timeouts, and resource gaps instead of
extrapolating from this generated-Go microbenchmark.

### Edit latency

`BenchmarkEditLatency` times a keystroke in a file of 137 KiB: `Tree.Edit`, the reparse and
the release of the old tree. It covers the top 50 languages. For each one it makes 100 edits
at 25 random places: it types a character, takes it out, types it over the character that
is there, and puts that one back.

| Metric | Meaning |
| --- | --- |
| `valid-p50-ms`, `valid-p99-ms` | Median and 99th percentile of the edits where neither the old nor the new text has a syntax error |
| `broken-p50-ms`, `broken-p99-ms` | The same for the other edits |
| `no-tree` | Edits after which the parser returned no tree, if there are any |

The two kinds are apart because an error is a different task: the parser then searches for
the cheapest way around it, as C does, and that can take longer than the rest of the file.

Each percentile takes the fastest time of each edit in its process. The command runs 20
processes and takes about half an hour. The output path must not already exist:

```sh
bash scripts/run_randomized_benchmarks.sh --package ./roottest/bench \
  --bench-regex '^BenchmarkEditLatency$' --output /tmp/edit-latency.txt
```

### Benchmark matrix

For repeatable multi-workload tracking:

```sh
go run ./cmd/benchmatrix --count 10
```

This emits `bench_out/matrix.json` (machine-readable), `bench_out/matrix.md`
(summary), and raw logs under `bench_out/raw/`. The default matrix includes
a bounded, warmed language-family full-parse group, reported with `MB/s` so
you can compare parser throughput across generated source sizes. Use
`--only-family` to isolate that group, `--family-unit-count` to scale it, or
`--no-family` for the narrower Go/editor matrix.

## Known limitations

- **Full-parse throughput**: 56 of the 2,228 files measured take longer than with
  plain C. 40 of them are HTML, Vue, COBOL and Astro files, and 46 are smaller
  than 4 KB.
- **GLR safety caps**: the parser enforces iteration, stack depth, and
  node count limits proportional to input size. These prevent
  pathological blowup on grammars with high ambiguity, but they impose
  a ceiling on the maximum input complexity that parses without error.
  The caps are tunable but not removable without risking unbounded
  resource consumption.
