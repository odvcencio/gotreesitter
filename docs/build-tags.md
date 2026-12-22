# Build tags and environment

## Grammar embedding modes

**External grammar blobs** (avoid embedding in the binary):

```sh
go build -tags grammar_blobs_external
GOTREESITTER_GRAMMAR_BLOB_DIR=/path/to/blobs  # default: ./grammars/grammar_blobs (relative to the working directory)
GOTREESITTER_GRAMMAR_BLOB_MMAP=false           # disable mmap (Unix only)
```

**Grammargen-built blob overrides** (development only):

```sh
GOTREESITTER_GRAMMARGEN_BLOB_DIR=/path/to/blobs
```

When set, loading a built-in language first looks for `<name>.bin` in that
directory and, if it loads, uses that grammargen-built blob instead of the
embedded one. If the file is missing, the embedded blob is used. If the file
is present but bad — unreadable, corrupt, an incompatible ABI version, or
without the scanner adaptation it needs — the embedded blob is used as a
fallback, silently at load time. A failed override is cached by path until
`grammars.PurgeEmbeddedLanguageCache()` clears the cache or the process
exits; replacing or deleting the file does not clear a recorded error. A
file that is missing is checked again on each load. Call
`grammars.GrammargenBlobOverrideError(name)` to read the recorded error: it
returns nil when no override directory is set, when there is no file for the
language, when the name is not a bare language name, or when the override
loaded.

**Curated language set** (smaller binary):

```sh
go build -tags grammar_set_core  # curated Core100 embedded grammar set
GOTREESITTER_GRAMMAR_SET=go,json,python  # runtime restriction
```

**Selective embedded grammars** (smallest self-contained binary — pick exactly the languages you ship):

```sh
# Embeds ONLY go.bin + java.bin into the binary (everything else is dropped at
# link time). No GOTREESITTER_GRAMMAR_BLOB_DIR needed — still a single static binary.
go build -tags 'grammar_subset grammar_subset_go grammar_subset_java'
```

Add one `grammar_subset_<lang>` tag per grammar you need (names match the
blob file: `grammar_subset_c_sharp`, `grammar_subset_python`, and so on). After
GTSV3 blob repacking (`#2119`), all 206 embedded blobs total **~7.57 MiB**
(down 51.5% from ~16.4 MiB), and a single-language build drops even further
(for example, a standalone `grammars/go` binary is ~4.46 MiB). This is finer-grained
than `grammar_set_core` (a fixed set) and, unlike `grammar_blobs_external`,
it keeps the blobs embedded. Pairing `grammar_subset` with
`grammar_blobs_external` instead loads the selected blobs from
`GOTREESITTER_GRAMMAR_BLOB_DIR` at runtime (no embedded blobs at all).

> Each build compiles exactly one blob source, in this order of precedence:
> `grammar_blobs_external` (none embedded) · `grammar_set_core` (Core100
> embedded) · `grammar_subset` + `grammar_subset_<lang>` (selected embedded) ·
> default (all embedded). Regenerate the per-language embed files after adding
> a grammar with `go run ./cmd/gen_subset_blob_embeds`.

## Excluding copyleft-licensed grammars

```sh
go build -tags gotreesitter_no_copyleft
```

Leaves out the four copyleft-licensed grammars (`caddy`, `disassembly`, `jq`,
`nim`): the registry does not list them, and the binary holds none of their
tables, highlight queries, or hand-ported external scanners (jq has no
scanner). The tag works with `grammar_set_core` and `grammar_subset` too. A
program that imports a standalone `grammars/<name>` package of one of the four
still links that grammar's table. See
[docs/licensing.md](licensing.md) for the details.

## Grammar cache tuning (long-lived processes)

```go
grammars.SetEmbeddedLanguageCacheLimit(8)    // LRU cap
grammars.UnloadEmbeddedLanguage("rust.bin")  // drop one
grammars.PurgeEmbeddedLanguageCache()        // drop all

fmt.Println(lang.Size())                      // approximate decoded table bytes
```

```sh
GOTREESITTER_GRAMMAR_CACHE_LIMIT=8       # LRU cap via env
GOTREESITTER_GRAMMAR_IDLE_TTL=5m         # evict after idle
GOTREESITTER_GRAMMAR_IDLE_SWEEP=30s      # sweep interval
GOTREESITTER_GRAMMAR_COMPACT=true        # loader compaction (default)
GOTREESITTER_GRAMMAR_STRING_INTERN_LIMIT=200000
GOTREESITTER_GRAMMAR_TRANSITION_INTERN_LIMIT=20000
```

## Parse memory limits

Two environment variables set the memory limits of a parse. The root package
reads them each time a parse starts.

```sh
GOT_PARSE_MEMORY_BUDGET_MB=512         # per-parse memory budget, in MiB
GOT_PARSE_MEMORY_HARD_CEILING_MB=2048  # process-heap hard ceiling, in MiB
```

- `GOT_PARSE_MEMORY_BUDGET_MB`: default 512 MiB. When unset, the budget grows
  with the input: it is the larger of 512 MiB and 512 bytes per input byte.
  A set value is a fixed budget and does not grow. `0` turns the budget off.
  A value that is not a non-negative integer is ignored. A parser's
  `SetMemoryBudgetBytes` takes precedence over this variable: a value above 0
  sets the budget, 0 means unset (this variable or the default applies), and a
  negative value turns the budget off for that parser.
- `GOT_PARSE_MEMORY_HARD_CEILING_MB`: default 2048 MiB. When unset, the ceiling
  is the larger of 2048 MiB and twice the budget. A set value is a fixed
  ceiling. `0` turns the ceiling off. A value that is not a non-negative
  integer is ignored.

A stop on either limit returns an empty stopped tree (an `ERROR` root that
covers zero bytes) whose stop reason is `ParseStopMemoryBudget`.
See [api-guide.md](api-guide.md) for the Go API.

## Repository walking

```sh
GTS_LARGE_FILE_THRESHOLD=262144  # bytes; files at or above it count as large (default 256 KiB)
GTS_MAX_CONCURRENT=8             # parse workers (default GOMAXPROCS)
```

`grammars.DefaultPolicy` reads both on each call. A value that is not a
positive integer is ignored and the default applies.

## GLR stack cap in tests and scripts

`GOT_GLR_MAX_STACKS` has no effect. No Go code reads it; some `cgo_harness`
tests and `cgo_harness/docker` scripts still set or forward it. Setting it
does not change what `Parser.Parse` does.

## grammargen diagnostics and budgets

`grammargen` reads these during generation. They do not affect parsing with a
built blob.

- `GTS_GRAMMARGEN_DISABLE_LEX_MINIMIZE=1` skips lexer DFA minimization.
  Default: minimization on.
- `GTS_GRAMMARGEN_TRACE_PHASES=1` prints phase timings to stderr. Default: off.
- `GOT_DEBUG_SPLIT=1` and `GOT_DEBUG_LALR=1` print traces to stderr.
  Default: off.
- `GOT_DEBUG_LALR_LOOKAHEADS=1` tracks LALR lookahead contributors when
  provenance tracking is on. Default: off.
- `GOT_LALR_LR0_STATE_BUDGET` and `GOT_LALR_LR0_CORE_BUDGET` set the LALR
  LR(0) state budget and core budget. Default: 0, which turns that budget
  off. A value that is not a non-negative integer is ignored.
- `GOT_LR_EXTRA_CHAIN_STATE_BUDGET` overrides the synthetic-state budget for
  nonterminal extras. Default: the larger of 24 times the main state count
  and 50000. Only a positive integer applies.
- `GOT_LR_PRECISE_EXTERNAL_STATE_BUDGET` sets the precise external state
  budget. Default: 20000 when the grammar has external symbols. A value that
  is not a non-negative integer is ignored.

## Diagnostic environment variables

- `GOT_DEBUG_EXTERNAL_BINDING=1` prints external-symbol binding drift from
  `grammars/runtime` to stderr. Default: off (any value other than `1`).
- `GOT_CORPUS_SOURCES_ROOT` names the real-corpus root for the outline census
  in `grammars` (default `~/work/gotreesitter-corpora/corpus_sources`).

## Diagnostic build tags

- `gts_workcount` is retired. Two test files still carry it
  (`roottest/parse/reference_atlas_trace_external_test.go`,
  `cgo_harness/incremental_c_reuse_workcount_test.go`), but they call the
  removed `BeginDiagnosticWorkCount` and do not compile with the tag.
- `tinygo` (set by the TinyGo compiler) keeps the runtime goroutine-free for
  `-scheduler=none`: store drains and pool trims run inline, and no
  idle-sweep goroutine runs, so `GOTREESITTER_GRAMMAR_IDLE_SWEEP` is ignored
  and idle grammars are evicted on the next cache access.
- `gts_ccore_test_certify` adds `CertifyForTests` and
  `CertifyForTestsProviders` to `internal/ccore/bind` so a test program can
  certify languages for a run. Only the equality script, the graduation gate,
  and `roottest`/`cgo_harness` suites use it. No build without the tag can
  add a certificate.
- `cgo` + `treesitter_c_parity`: the pinned-C parity harness in `cgo_harness`,
  plus one probe in `internal/ccore`.
- `treesitter_c_bench` and `treesitter_c_perfscan`: Go-versus-C benchmarks and
  the perf scan in `cgo_harness`.
- `docker_parity`, `scandiff_mutants`, and `gts_oracle_diff`:
  Docker-orchestration, scanner-mutation, and oracle-diff tests in
  `cgo_harness`.
- `gts_subtree_counters`: builds the C oracle with subtree counters for
  graduation gate item 6.

See [.github/workflows/ci.yml](../.github/workflows/ci.yml) for the exact
tag combinations CI builds and tests on every PR.
