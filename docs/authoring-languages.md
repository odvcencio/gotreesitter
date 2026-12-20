# Adding a language without forking

This guide is for grammar authors who have a working tree-sitter grammar (a
`grammar.js` that `tree-sitter generate` accepts) and want gotreesitter to
parse it — as a library dependency, not as a fork.

Everything in this document works from your own
module against an unmodified `github.com/odvcencio/gotreesitter`.

The in-tree workflow ([languages.md](languages.md#adding-a-language)) is for grammars shipped
inside this repo's 200+ embedded set. You do not need it.

## The pipeline

```
grammar.js ──grammargen -js-cli──▶ temporary grammar.json
                                      │
grammar.json ──ImportGrammarJSON──────┴──▶ *grammargen.Grammar (IR)
                                          │
                              GenerateLanguageAndBlob
                                          │
                        ┌─────────────────┴──────────────────┐
                        ▼                                    ▼
             *gotreesitter.Language                     blob []byte
             (parse right now)                 (write to disk / go:embed)
                                                             │
                                              gotreesitter.LoadLanguage
                                              grammars.LoadLanguage
                                              taproot.ParseFromBlob
```

The relevant functions are all public:

| Function | Where | Purpose |
|---|---|---|
| `grammargen.ImportGrammarJSON(data []byte) (*Grammar, error)` | `grammargen/import_grammarjson.go` | Parse a resolved `grammar.json` (the output of `tree-sitter generate`) into the grammar IR. Rules, extras, conflicts, externals, inline, word, precedences, reserved sets, supertypes are all imported. |
| `grammargen.GenerateLanguage(g *Grammar) (*gotreesitter.Language, error)` | `grammargen/encode.go` | Compile the IR into runtime parse tables. |
| `grammargen.GenerateLanguageAndBlob(g *Grammar) (*gotreesitter.Language, []byte, error)` | `grammargen/encode.go` | Same, plus a serialized Grammar Format v1 blob in one pass (`GTSVER1\0` header, optional `GTSLEX\x01\x00` end-state extension, optional `GTSBLOB\0` envelope + sorted `LargeStateGotos` trailer, gzipped gob payload; see [grammar-format-v1.md](grammar-format-v1.md)). Load with `gotreesitter.LoadLanguage`. `...WithContext` variants exist for cancellation. |
| `grammargen.EmitGrammarGo(g *Grammar, pkgName, funcName string) ([]byte, error)` | `grammargen/emit_grammar_go.go` | Emit Go DSL source that reconstructs the grammar (useful for vendoring the grammar as reviewable Go code instead of JSON). |
| `gotreesitter.LoadLanguage(data []byte) (*Language, error)` | `load_language.go` | Deserialize a blob at runtime. The only function needed to load a pre-compiled grammar — no grammargen import, no registry. |
| `grammars.LoadLanguage(name string, data []byte)` | `grammars/runtime/embedded_loader.go` | Decodes with the same repairs as the built-in loaders, then attaches any external scanner and external lex-state tables registered for `name`. |
| `grammars.Register` / `grammars.RegisterExtension` | `grammars/registry.go` | Put your language into the shared registry: file-extension detection, markdown fence aliases, highlight queries. |
| `taproot.Parse` / `taproot.ParseFromBlob` | `taproot/taproot.go` | One-call front-end: language generation + caching + parse + syntax-error formatting. |

## Step 1 — get a Grammar IR

### Option A: import grammar.json

`tree-sitter generate` writes the fully resolved grammar to
`src/grammar.json`. That file — not `grammar.js` — is the canonical input;
it has no `require()` calls or helper functions to interpret.

```go
data, err := os.ReadFile("src/grammar.json")
if err != nil {
    log.Fatal(err)
}
g, err := grammargen.ImportGrammarJSON(data)
if err != nil {
    log.Fatal(err)
}
```

### Option B: resolve grammar.js with Tree-sitter

Use `-js-cli` when the repository does not contain a resolved `grammar.json`.
This explicit mode needs Tree-sitter 0.26 or newer on `PATH`.

> **Warning:** This command evaluates `grammar.js` and its imports as
> JavaScript. Use it only with code that you trust.

```sh
go run ./cmd/grammargen doctor \
  -js-cli ./grammar.js \
  -sample ./examples/example.txt

go run ./cmd/grammargen emit \
  -js-cli ./grammar.js \
  -bin ./language.bin
```

The command asks Tree-sitter to generate only its structured files. It imports
the temporary `grammar.json` through `ImportGrammarJSON`, then removes it.

The grammar's external token declarations stay in the imported grammar. You
must still register a compatible Go external scanner for runtime parsing.

The older `-js` flag remains a best-effort pure-Go importer. It does not execute
JavaScript, but it cannot resolve all helpers or `require()` calls.

### Option C: write the Go DSL directly

For small DSLs there is no need for a JavaScript grammar at all. The
builder functions live in `grammargen/grammar.go`: `NewGrammar`, `Define`,
`Str`, `Pat`, `Sym`, `Seq`, `Choice`, `Repeat`, `Repeat1`, `Optional`,
`Token`, `ImmToken`, `Field`, `Prec`, `PrecLeft`, `PrecRight`,
`PrecDynamic`, `Alias`, plus combinators like `CommaSep1` and `SepBy1`, and
grammar-level setters `SetExtras`, `SetConflicts`, `SetExternals`,
`SetInline`, `SetWord`, `SetSupertypes`.

The rest of this guide uses this toy key/value config language:

```go
package kvconf

import "github.com/odvcencio/gotreesitter/grammargen"

// Grammar returns the kvconf grammar. First rule defined = start rule.
func Grammar() *grammargen.Grammar {
    g := grammargen.NewGrammar("kvconf")

    g.Define("document", grammargen.Repeat(grammargen.Sym("entry")))

    g.Define("entry", grammargen.Seq(
        grammargen.Field("key", grammargen.Sym("identifier")),
        grammargen.Str("="),
        grammargen.Field("value", grammargen.Sym("_value")),
    ))

    // Leading "_" makes a rule hidden (no node in the tree).
    g.Define("_value", grammargen.Choice(
        grammargen.Sym("number"),
        grammargen.Sym("string"),
    ))

    g.Define("identifier", grammargen.Pat(`[A-Za-z_][A-Za-z0-9_]*`))
    g.Define("number", grammargen.Pat(`[0-9]+`))
    g.Define("string", grammargen.Pat(`"[^"]*"`))
    g.Define("comment", grammargen.Token(grammargen.Pat(`#[^\n]*`)))

    // Extras are skipped/attached anywhere: whitespace pattern + comments.
    g.SetExtras(grammargen.Pat(`\s`), grammargen.Sym("comment"))

    return g
}
```

## Step 2 — generate and parse

Here is a complete program: it compiles the grammar, writes the blob, and
parses a sample.

```go
package main

import (
    "fmt"
    "log"
    "os"

    gts "github.com/odvcencio/gotreesitter"
    "github.com/odvcencio/gotreesitter/grammargen"

    "example.com/kvconf"
)

func main() {
    lang, blob, err := grammargen.GenerateLanguageAndBlob(kvconf.Grammar())
    if err != nil {
        log.Fatalf("generate: %v", err)
    }
    if err := os.WriteFile("kvconf.bin", blob, 0o644); err != nil {
        log.Fatal(err)
    }

    src := []byte("name = \"fable\"\nport = 8080\n")
    tree, err := gts.NewParser(lang).Parse(src)
    if err != nil {
        log.Fatalf("parse: %v", err)
    }
    root := tree.RootNode()
    fmt.Println(root.SExpr(lang))
    // (document (entry (identifier) (string)) (entry (identifier) (number)))
    //
    // SExpr prints named nodes only (no anonymous "=", no field prefixes).
    // Fields are queried structurally: entryNode.ChildByFieldName("key", lang).
    if root.HasError() {
        log.Fatal("syntax errors in sample")
    }
}
```

Generation for a small grammar takes milliseconds; for large imported
grammars it can take seconds to minutes (see "Known limits"). That is why
you generate the blob once, at build time, and ship the blob.

The same generation is available from the CLI, including a `grammar.json`
front-end and an authoring `doctor`:

```sh
# grammar.json -> blob
go run ./cmd/grammargen emit -json src/grammar.json -bin kvconf.bin

# grammar.json -> Go DSL source (vendor the grammar as code)
go run ./cmd/grammargen emit -json src/grammar.json -go kvconf_grammar.go -pkg kvconf

# validate + generate + run embedded tests + parse a sample, with a report
go run ./cmd/grammargen doctor -json src/grammar.json -sample testdata/example.kvconf
```

(In this repo, prefix `GOWORK=off` to `go run`/`go test` commands.)

## Step 3 — load the blob at runtime

Three doors, cheapest first:

**Registry-free, grammargen-free (recommended for DSL tools).** This links
only the runtime; it does not link the ~200-grammar registry.

```go
//go:embed kvconf.bin
var kvconfBlob []byte

lang, err := gts.LoadLanguage(kvconfBlob) // load_language.go
tree, err := gts.NewParser(lang).Parse(src)
```

Or use `taproot/walk`, which adds caching and a CST walker but still needs
no registry:

```go
root, w, err := walk.ParseFromBlob("kvconf", kvconfBlob, src)
```

**taproot with generation fallback.** `taproot.ParseFromBlob` loads the
blob when present and falls back to building from the DSL when the blob is
empty or corrupt; results are cached per name:

```go
root, w, err := taproot.ParseFromBlob("kvconf", kvconfBlob, kvconf.Grammar, src)
// or, no blob at all:
root, w, err = taproot.Parse("kvconf", kvconf.Grammar, src)
```

`taproot.Language(name, build)` and `taproot.LanguageFromBlob(name, blob,
build)` are the underlying language-only entry points.

**Via the grammars registry.** Use `grammars.LoadLanguage(name, blob)`
instead of `gotreesitter.LoadLanguage(blob)` when the language has an
external scanner or lex-state table registered under `name` — it calls
`grammars.AttachLanguageSupport` for you (see `docs/external-scanners.md`).

**Typed query wrappers.** Generate typed Go match structs for `.scm` queries
against your custom grammar using `cmd/tsquery -blob` (which validates the
query against your compiled `.bin` blob) or `-no-validate` (when building
the grammar only in Go without a `.bin` file on disk):

```sh
go run github.com/odvcencio/gotreesitter/cmd/tsquery \
    -input queries/entries.scm -blob kvconf.bin \
    -output entries_query.go -package kvconf
```

## Distributing a language as its own Go module

This is the pawnkit counterfactual: what the fork should have been — a
small module that depends on gotreesitter and registers itself. Here is
the module layout:

```
github.com/pawnkit/gotreesitter-pawn/
├── go.mod                  // require github.com/odvcencio/gotreesitter vX.Y.Z
├── pawn.bin                // generated blob, checked in
├── grammar.json            // the source of truth the blob was generated from
├── queries/highlights.scm
├── queries/tags.scm
├── scanner.go              // Go port of scanner.c (see docs/external-scanners.md)
└── pawn.go                 // the code below
```

```go
// Package pawn registers the Pawn grammar with gotreesitter.
// Import for side effects:
//
//	import _ "github.com/pawnkit/gotreesitter-pawn"
package pawn

import (
    _ "embed"
    "sync"

    gts "github.com/odvcencio/gotreesitter"
    "github.com/odvcencio/gotreesitter/grammars"
)

//go:embed pawn.bin
var pawnBlob []byte

//go:embed queries/highlights.scm
var highlightQuery string

//go:embed queries/tags.scm
var tagsQuery string

var (
    once    sync.Once
    lang    *gts.Language
    langErr error
)

// Language loads the embedded Pawn blob once and attaches the scanner.
func Language() (*gts.Language, error) {
    once.Do(func() {
        lang, langErr = gts.LoadLanguage(pawnBlob)
        if langErr != nil {
            return
        }
        // ExternalScanner is a public field on Language. grammargen-built
        // blobs already carry ExternalSymbols and ExternalLexStates; only
        // the scanner implementation itself lives in Go code.
        lang.ExternalScanner = NewPawnScanner(lang)
    })
    return lang, langErr
}

func init() {
    grammars.RegisterExtension(grammars.ExtensionEntry{
        Name:             "pawn",
        Extensions:       []string{".pwn"}, // ".inc" is already claimed by the built-in pascal entry
        Aliases:          []string{"pawno"}, // markdown fence aliases
        GenerateLanguage: Language,
        GrammarSource:    grammars.GrammarSourceGrammargenBlob,
        HighlightQuery:   highlightQuery,
        TagsQuery:        tagsQuery,
    })
}
```

After `import _ "github.com/pawnkit/gotreesitter-pawn"`, everything the
registry powers works: `grammars.DetectLanguage("gamemodes/x.pwn")`,
`grammars.DetectLanguageByName("pawn")`, markdown fence highlighting
through the aliases, and `grammars.AllLanguages()` listing.

Semantics worth knowing (all from `grammars/registry.go`):

- **Replace-by-name.** `Register` replaces an existing entry with the same
  `Name`, so you can even shadow a built-in grammar with your own build.
  `RegisterExtension` adds a caching loader and fence aliases.
- **Fence aliases.** `RegisterExtension` trims spaces and lowercases aliases,
  so `" Pawno "` and `"pawno"` resolve to the same grammar. Registering the
  extension again replaces its aliases. An empty list removes all aliases
  the extension still owns. Direct grammar names and Linguist names take
  priority over extension aliases.
- **Extension collisions and multi-dot matching.** `DetectLanguage` checks
  exact filenames first, then up to four dot-suffixes longest-first (so
  `.d.ts` or `.blade.php` beats `.ts` or `.php`), checking registered
  extensions before the built-in Linguist table. For any given suffix, the
  first registered entry owning it wins (`buildExtIndex`). Built-ins register
  before your `init` runs, so a suffix already claimed by a built-in stays
  theirs unless you `Register` over that language name itself.
- **`RegisterExtension` has no `Shebangs` or `TokenSourceFactory` fields.**
  It accepts `GrammarSource` and `TagsQuery`; an empty `GrammarSource`
  defaults to `GrammarSourceGrammargen`. For the other fields, call
  `grammars.Register` directly with a full `grammars.LangEntry`. These are
  public fields, including `TokenSourceFactory func(src []byte, lang
  *gotreesitter.Language) gotreesitter.TokenSource` for hand-written token
  sources.
- **Runtime language gating.** If the process sets `GOTREESITTER_GRAMMAR_SET`
  (a comma-separated allow-list; empty/unset means allow all — see
  `grammars/language_set_runtime.go`), `Register` silently drops languages
  not in the set. If your language can be deployed into environments that
  use this variable, document that users must include your name. The
  `grammar_set_core` build tag applies a compile-time allow-list the same
  way.

## Runtime execution and `grammar.json` extensions

Custom `LoadLanguage`, `grammargen`, and hand-constructed `*gotreesitter.Language`
grammars — including grammars with custom unregistered `ExternalScanner`
implementations — parse universally on `internal/ccore` with no upstream PR
required. For incremental edits, uncertified custom languages and unregistered
external scanners fail closed to a fresh parse on `internal/ccore` rather than
guessing reuse (see [v1-migration.md](v1-migration.md)).

`grammargen.ImportGrammarJSON` and `ExportGrammarJSON` still accept and
round-trip the optional `"gotreesitter": { "wantsForest": true }` extension key
on `grammargen.Grammar.WantsForest` for compatibility with existing
`grammar.json` files. At runtime in `v1.0`, the legacy `Language.WantsForest`
flag and legacy `glr_forest.go` toggles (`SetGLRForestEnabled`,
`SetGLRForestRecover`) have been removed because `internal/ccore` handles GLR
and ambiguity parsing directly.

## External scanners

If your grammar has an `externals` array, the generated Language carries
`ExternalSymbols` and a precise `ExternalLexStates` validity table
automatically. Token recognition itself needs a Go implementation of the
five-method `gotreesitter.ExternalScanner` interface (`Create`, `Destroy`,
`Serialize`, `Deserialize`, `Scan`) attached to `Language.ExternalScanner`
(both public). Legacy hint interfaces such as `StatelessExternalScanner` or
`CheckpointedExternalScanner` were removed in `v1.0` — implement
`gotreesitter.ExternalScanner` directly. See
[external-scanners.md](external-scanners.md) for how to write and test one.

## What still requires an upstream PR

For the core flow — compile, load, register, parse, attach a custom
`ExternalScanner`, and run queries/highlighting/tagging/outlines — **nothing**.
Things that genuinely still need an upstream PR:

- **Becoming a built-in**: embedding your blob in `grammars/grammar_blobs/`,
  passing the graduation gate to add a certificate in
  `testdata/ccore_certificates.json` (which unlocks incremental subtree reuse
  and included-range reuse by blob SHA-256), and adding a registry entry.
- **Hand-written TokenSource registered by name**: the name-keyed factory
  registry (`registerTokenSourceFactory` in
  `grammars/runtime/token_source_factory_registry.go`) is unexported. Out of
  tree, set `LangEntry.TokenSourceFactory` on your own `grammars.Register` entry
  and call
  `Parser.ParseWithTokenSource(src, entry.TokenSourceFactory(src, lang))`
  — `internal/ccore` serves ordinary caller `TokenSource` streams directly.
- **Import shape hints**: `applyImportGrammarShapeHints` in
  `grammargen/import_grammarjson.go` switches on the grammar *name* to apply
  per-language generation hints (`BinaryRepeatMode`, `ExactPrefixStates`, and
  similar settings). Every one of those hints is also a public field on
  `grammargen.Grammar`, so you can set them yourself after `ImportGrammarJSON`
  returns. A PR is needed only to make a hint automatic when importing your
  grammar by name.

## Known limits: grammargen state budgets

The state budgets and environment variables below apply to the legacy table
passes (`Grammar.TableBuilder == ""`, the default for `ImportGrammarJSON` and
the DSL). With `TableBuilder = grammargen.TableBuilderTreeSitter`, tables are
built by `internal/tablebuild` and those budgets and variables do not apply.
The uint32 state-ID cap, the uint16 parse-action group index and the missing
generation timeout apply to both builders.

Verified against `grammargen/lr.go` and `grammargen/assemble.go` (legacy table passes):

- **Runtime state IDs are uint32.** `StateID` was widened from uint16
  for large grammars (the legacy builder produced about 67,000 states
  for COBOL; the shipped COBOL blob is built by `internal/tablebuild`). The only
  hard cap on state count is uint32 max (`lr.go`, "Cap at uint32 max").
- **The precise external-scanner LR(1) builder has a 20,000-state budget**
  (`preciseStateBudget`, override with
  `GOT_LR_PRECISE_EXTERNAL_STATE_BUDGET`). Exceeding it — or exceeding
  65,535 item sets on that path — is *not* an error: generation
  transparently rebuilds with the DeRemer/Pennello LALR pipeline. You lose
  LR(1) precision (possible parse differences in scanner-adjacent states),
  not the build. Grammars with more than 5,000 productions skip the
  precise builder outright, as do grammars with 24 or more external
  tokens, unless `Grammar.PreferPreciseExternalLexStates` is set.
- **LALR LR0 budgets are opt-in and fail hard.** `GOT_LALR_LR0_STATE_BUDGET`
  / `GOT_LALR_LR0_CORE_BUDGET` (unset means unlimited) abort generation
  with `build LR tables: LALR LR0 state budget exceeded (...)`. Use them in
  CI to catch a grammar change that explodes the automaton, rather than
  discovering it as a multi-minute build.
- **The nonterminal-extra chain budget fails hard.**
  `GOT_LR_EXTRA_CHAIN_STATE_BUDGET` (a positive integer) replaces the
  computed synthetic-state cap for nonterminal-extra chains
  (`max(24 × mainStateCount, 50000)` when unset). It only changes whether
  generation stops: exceeding the cap aborts generation with an
  `ExtraChainSyntheticStateBudgetError`, and a grammar that builds within
  the cap produces the same tables whatever the cap is. Raising it for
  diagnosis lets a pathological extra chain keep minting states, so it can
  trade a fast error for a long, memory-hungry build.
- **Parse-action group indexes are uint16.** Table cells index into
  `ParseActions`, so a grammar needs to stay under 65,535 *distinct* action
  groups. Semantic deduplication in `buildParseTables`
  (`grammargen/assemble.go`) keeps even Markdown (50k+ productions, 78k+
  raw groups) under the limit. Generation fails with a `parse action
  group` uint16 table-limit error if dedup is insufficient.
- **No built-in generation timeout.** Pathological grammars can take a long
  time. Wrap generation with
  `grammargen.GenerateLanguageAndBlobWithContext(ctx, g)` and a deadline.

Scale reality check: pawnkit's real tree-sitter-pawn parser has 6,818
states, 333 symbols, 128 tokens, and 5 external tokens. Five is below the
default 24-token cutoff for selecting the precise builder. Checking the build
budgets requires the generation-time item-set, production, and action-group
counts, which these published numbers do not include. You need a COBOL-class
grammar before state budgets become your problem.

## Blob provenance discipline

This is hard-learned; treat it as policy. See
[grammar-format-v1.md](grammar-format-v1.md) for the complete binary wire
specification and [versioning.md](versioning.md) for `v1.x` compatibility rules.

- Newly generated blobs from `EncodeLanguageBlob` /
  `grammargen.GenerateLanguageAndBlob` carry the `GTSVER1\0` outer version
  header (`SchemaVersion = 1`, `MinRuntimeVersion`, `GeneratorVersion`), an
  optional `GTSLEX\x01\x00` lexer end-state extension (`MinRuntimeVersion = 2`),
  and — when `LargeStateGotos` is non-empty — a deterministic `GTSBLOB\0`
  envelope with a sorted trailer. All 206 shipped blobs use the more compact
  **GTSV3** structured binary payload (`GTSV3\x00\x00\x01`, **-51.5%** size;
  repacked via `cmd/repack_blobs`). Older headerless blobs remain accepted by
  `gotreesitter.LoadLanguage`. Always load blobs through
  `gotreesitter.LoadLanguage` (or `grammars.LoadLanguage`) rather than assuming
  a raw gzip header.
- The legacy inner `encoding/gob` payload ignores removed exported fields and
  zero-fills newly added fields on older blobs; GTSV3 versions its structured
  payload independently. While `BlobRuntimeVersion`
  catches unsafe incompatibilities fail-closed, checking in `grammar.json` next
  to the blob and regenerating on `gotreesitter` upgrades keeps tables fresh and
  reproducible:

  ```sh
  go run github.com/odvcencio/gotreesitter/cmd/grammargen emit \
      -json grammar.json -bin pawn.bin
  ```

- Pin exact blob identity with `Language.GrammarBlobSHA256()` (SHA-256 over the
  raw bytes passed to `LoadLanguage`). `Language.CompatibleWithRuntime()` checks
  only the grammar ABI version (`LanguageVersion`, 13–15, where 0 is treated as
  compatible), and `Language.BlobInfo()` reports header metadata.
- Decode paths differ: `gotreesitter.LoadLanguage` decodes and validates the
  blob standalone (running `InferGeneratedRepeatAuxMetadata`).
  `grammars.LoadLanguage(name, data)` and the built-in embedded loaders
  (`grammars.<Lang>Language()`, `grammars/<name>.Language()`) decode through
  `decodeLanguageBlobData`, which also runs table compaction,
  `repairNoLookaheadLexModes`, sidecar ABI 15 reserved-word attachment, and
  built-in decode repairs, and then attach the registered external scanner
  and external lex states.
