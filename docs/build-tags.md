# Build tags and environment

## Grammar embedding modes

**External grammar blobs** (avoid embedding in the binary):

```sh
go build -tags grammar_blobs_external
GOTREESITTER_GRAMMAR_BLOB_DIR=/path/to/blobs  # required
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
blob file: `grammar_subset_c_sharp`, `grammar_subset_python`, and so on). A
single-language build drops from ~24MB to a few MB. This is finer-grained
than `grammar_set_core` (a fixed set) and, unlike `grammar_blobs_external`,
it keeps the blobs embedded. Pairing `grammar_subset` with
`grammar_blobs_external` instead loads the selected blobs from
`GOTREESITTER_GRAMMAR_BLOB_DIR` at runtime (no embedded blobs at all).

> The four embedding modes are mutually exclusive at the build-tag level:
> default (all embedded) · `grammar_set_core` (Core100 embedded) ·
> `grammar_subset` + `grammar_subset_<lang>` (selected embedded) ·
> `grammar_blobs_external` (none embedded). Regenerate the per-language embed
> files after adding a grammar with `go run ./cmd/gen_subset_blob_embeds`.

## Excluding copyleft-licensed grammars

```sh
go build -tags gotreesitter_no_copyleft
```

Excludes copyleft-licensed grammars from the default registry and embedded blobs so a binary links only permissively licensed grammars. See [docs/licensing.md](licensing.md) for the exact grammar list and license details.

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

A stop on either limit returns a partial tree with `ParseStopMemoryBudget`.
See [api-guide.md](api-guide.md) for the Go API.

## GLR stack cap in tests and scripts

`GOT_GLR_MAX_STACKS` is not a library setting. No non-test Go code in the
library reads it. Only test and tooling code uses it: `roottest/bench`
(`effectiveGLRMaxStacksForStats`), several `cgo_harness` tests, and the
`cgo_harness/docker` scripts that pass it into their containers. Setting it
does not change what `Parser.Parse` does.

## Legacy benchmark compatibility only

```sh
GOT_PARSE_NODE_LIMIT_SCALE=3
```

`GOT_PARSE_NODE_LIMIT_SCALE` is needed only for comparisons against older
truncation-prone benchmark baselines. Keep it unset on current branches.

## Diagnostic build tags

- `gts_workcount` enables test files that count parser work. Only
  `cgo_harness` tests and `roottest/parse/reference_atlas_trace_external_test.go`
  use it. No library code uses it, and it is not part of the default build.

See [.github/workflows/ci.yml](../.github/workflows/ci.yml) for the exact
tag combinations CI builds and tests on every PR.
