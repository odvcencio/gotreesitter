# gotreesitter

Pure-Go [tree-sitter](https://tree-sitter.github.io/) runtime. No CGo, no C toolchain. It cross-compiles to any `GOOS`/`GOARCH` target Go supports, including `wasip1`.

The widely used Go bindings (`smacker/go-tree-sitter` and
`tree-sitter/go-tree-sitter`) wrap the C runtime through CGo. That needs a C
cross-toolchain per target, breaks `go install` for downstream users without a
C compiler, and hides bugs from `go test -race`. gotreesitter has no C
dependency: the parser, lexer, query engine, incremental reparsing, arena
allocator, external scanners, and tree cursor are all implemented in Go. The
grammar blob is the only input.

Docs site: <https://gotreesitter.m31labs.dev>. Try it in the browser:
<https://gotreesitter.m31labs.dev/playground>.

## Install

```sh
go get github.com/odvcencio/gotreesitter
```

gotreesitter loads the same parse-table format that tree-sitter's C runtime uses. `ts2go` extracts grammar tables from upstream `parser.c` files, compresses them into binary blobs, and deserializes them on first use. 206 grammars ship in the registry.

The current release is **v0.59.0**. The current prerelease is **v1.0.0-rc.3**. All **206 of 206** built-in grammars, custom `LoadLanguage` / `grammargen`
grammars, and caller `TokenSource` streams parse universally through
`internal/ccore`, gotreesitter's pure-Go parser core (the legacy parser engine
has been removed, and the root `gotreesitter` package is a 16-file generated
facade over `internal/engine` and `internal/scanner`). Every built-in grammar
passed the graduation gate: trees and subtree reuse match the C reference
runtime.

Shipped certificates grant **206/206** fresh parse, error recovery, clean
incremental reuse, included-range parsing, and error-tree incremental reuse
(`Fresh`, `Recover`, `Incr`, `Ranges`, `ErrReuse`), **118/118** bound external
scanners (`Scanner`), and **11/206** native ambiguity forest parsing
(`Forest`). All 206 shipped grammar blobs are fresh (`179` fresh `ts2go`, `27`
`grammargen`-owned, `0` stale). Uncertified custom languages and modified
configurations parse on `internal/ccore` and use fresh reparses for incremental
edits until certified.

The `internal/ccore` engine also serves the registry helpers (`LangEntry.Parse`,
`ParseContext`, `ParseStrict`, `grammars.ParseFile`, `ParseFilePooled`,
`LangEntry.NewHighlighter`, and `ParseIncrementalWithTokenSource` with
registered factories). For `authzed`, `c`, `cpp`, and `java`, certificates carry
the `table-v1` scan provider so these helpers lex with the grammar's own tables
and return the same trees as `Parser.Parse`.

For editor invalidation, edit the old tree before reparsing. Use
DiffChangedRanges(oldTree, newTree) for syntax changes. Include
oldTree.ChangedRanges() when query predicates read source text, since a
text edit can preserve the syntax tree shape. Node pointers are scoped to
their tree.

See [CHANGELOG.md](CHANGELOG.md) for every certified grammar, upgrade notes and
fixes, `testdata/ccore_certificates.json` for the exact grammar blobs, and
[docs/v1-design.md](docs/v1-design.md) for engine requirements and validation
gates. The [roadmap](docs/roadmap.md) tracks certification and release progress.

## Quick start

```go
package main

import (
    "fmt"

    "github.com/odvcencio/gotreesitter"
    golang "github.com/odvcencio/gotreesitter/grammars/go"
)

func main() {
    lang := golang.Language()
    parser := gotreesitter.NewParser(lang)

    tree, _ := parser.Parse([]byte("package main\n\nfunc main() {}\n"))
    fmt.Println(tree.RootNode().SExpr(lang))
}
```

The standalone grammar package links the selected grammar without the full
catalog. For automatic language detection, import `grammars` and use
`grammars.DetectLanguage("main.go")` to resolve a filename to a `LangEntry`.
See [build tags](docs/build-tags.md) for other ways to select grammars.

To detect the language and parse in one call, use `grammars.ParseFile`. The
caller must release the returned tree:

```go
bt, err := grammars.ParseFile("main.go", src)
if err != nil {
    return err
}
defer bt.Release()
```

Each grammar is also a standalone package exporting `Language()`,
`HighlightQuery()`, and `TagsQuery()`, so a binary that needs one language
does not import the whole catalog:

```go
import "github.com/odvcencio/gotreesitter/grammars/typescript"

lang := typescript.Language()
```

## Features

- **206 grammars**, all producing error-free trees on smoke samples and certified on `ccore`; 118 ship a hand-written Go external scanner.
- **Incremental reparsing** that reuses unchanged tree content by reference, plus a no-edit fast path with zero allocations.
- **Queries** with the full S-expression pattern language and all standard tree-sitter predicates and directives.
- **Typed query codegen** (`cmd/tsquery`) that generates Go structs and match helpers from `.scm` files, including custom `.bin` grammars via `-blob` or `-no-validate`.
- **Injection parsing** for multi-language documents (HTML+JS+CSS, Markdown+code fences, Vue/Svelte).
- **Highlighting, tagging, and file outlines** built on standalone `HighlightQuery()` / `TagsQuery()` and `grammars` registry helpers.
- **UTF-16 input and editor coordinates**, so editor integrations do not hand-convert offsets.
- **Source rewriting & recursive structural grep** (`gotreesitter grep`, `Edit`/`InputEdit` records ready for incremental reparse).
- **Persistent CLI worker (`gotreesitter serve`) and cross-platform bindings** for Node/TypeScript (`@m31labs/gotreesitter`), Python (`gotreesitter`), Rust (`gotreesitter-cli`), browser WebAssembly (`@m31labs/gotreesitter-wasm`), WASI, Homebrew, Scoop, Nix, Docker, and GitHub Actions. See the [distribution guide](docs/distribution.md) and [WebAssembly guide](wasm/README.md).
- **Build-tag-selected grammar embedding** (external blobs, a curated core set, or a hand-picked subset) for smaller binaries.

## Agent skill

Agents working with gotreesitter should use the [using-gotreesitter](https://github.com/odvcencio/m31labs-skills/blob/main/skills/using-gotreesitter/SKILL.md) skill.

## Documentation

| Topic | Where |
|---|---|
| Installing and embedding (Go, CLI, Homebrew, Scoop, Nix, Docker, npm, Python, Rust, WASM, WASI) | [docs/distribution.md](docs/distribution.md) |
| Parsing, queries, injections, incremental reparse, UTF-16, cursor, highlighting, tagging, outlines | [docs/api-guide.md](docs/api-guide.md) |
| Migrating from v0.59.0 to v1.0 | [docs/v1-migration.md](docs/v1-migration.md) |
| Semantic versioning and compatibility policy | [docs/versioning.md](docs/versioning.md) |
| Grammar Format v1 binary specification | [docs/grammar-format-v1.md](docs/grammar-format-v1.md) |
| Grammar status dashboard (all 206 grammars) | [docs/grammar-dashboard.md](docs/grammar-dashboard.md) |
| Runtime architecture (parser, lexer, scanners, arena, query engine, grammar loading) | [docs/architecture.md](docs/architecture.md) |
| Build tags and environment variables | [docs/build-tags.md](docs/build-tags.md) |
| Supported languages, query feature matrix, adding a language | [docs/languages.md](docs/languages.md) |
| Building, testing, and sending a pull request | [CONTRIBUTING.md](CONTRIBUTING.md) |
| Benchmarks and methodology | [docs/benchmarks.md](docs/benchmarks.md) |
| Engine requirements and validation | [docs/v1-design.md](docs/v1-design.md) |
| Docs site and playground | <https://gotreesitter.m31labs.dev>, <https://gotreesitter.m31labs.dev/playground> |
| Root facade and repository layout | [docs/repository-map.md](docs/repository-map.md) |
| Retired result-compatibility tier record | [docs/compat-tier.md](docs/compat-tier.md) |
| Adding a grammar outside this repo | [docs/authoring-languages.md](docs/authoring-languages.md) |
| External scanner certification and fallback | [docs/external-scanners.md](docs/external-scanners.md) |
| Release process | [docs/releasing.md](docs/releasing.md) |
| Full changelog | [CHANGELOG.md](CHANGELOG.md), [docs/changelog/](docs/changelog/) |

## License

[MIT](LICENSE). The default `grammars` import currently includes four
copyleft grammars: caddy, disassembly and jq (GPL-3.0) and nim (MPL-2.0). Build
with `-tags gotreesitter_no_copyleft` to leave them out. See
[docs/licensing.md](docs/licensing.md).
