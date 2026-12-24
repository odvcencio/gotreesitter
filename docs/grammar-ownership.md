# Grammar ownership policy

## Decision

gotreesitter ships local grammar corrections when upstream maintenance does
not meet user needs. Upstream review does not block a gotreesitter release.

Use upstream as a source, history, test set, and C compatibility oracle. Do
not let upstream response time control a user fix.

## Maintenance model

The priority tier defines the user commitment. The maintenance class defines
source custody. The labels are independent.

### Classes

| Class | Source custody | Update rule |
| --- | --- | --- |
| Mirror | Lock and import upstream source. | Adopt upstream only after review. |
| Lead | Keep pinned local overlays. | Remove an overlay after equivalent upstream proof. |
| Own | Store canonical editable source in this repository. | Use grammargen to emit the shipped blob. |

An Own grammar keeps its upstream source as a compatibility baseline. It does
not wait for an upstream merge before it ships.

## Tier 1

Tier 1 contains 30 critical grammar artifacts. Each Tier 1 grammar provides:

- Direct correctness intake.
- Reproducible artifacts.
- Realistic regression fixtures.
- Stable node, field, and query interfaces.
- Reviewed upstream reconciliation.

The initial Tier 1 set is:

| | | |
| --- | --- | --- |
| Bash | C | C++ |
| C# | CSS | Elixir |
| Go | GraphQL | HCL |
| HTML | Java | JavaScript |
| JSON | Kotlin | Lua |
| Markdown | Nix | PHP |
| Python | Ruby | Rust |
| Scala | SQL | Swift |
| TOML | TSX | TypeScript |
| XML | YAML | Zig |

The code manifest is [grammar_ownership.go](../grammars/grammar_ownership.go).
It records every Tier 1 class and all **28** `GrammarMaintenanceOwn` grammars
(7 Tier 1: `go`, `javascript`, `python`, `swift`, `tsx`, `typescript`, `yaml`; 21 Tier 2:
`regex` plus the 20 Go-DSL-owned grammars added in v0.59.0). See
[Owned grammars catalog](#owned-grammars-catalog-28-grammars).

Review Tier 1 at each major release. Replace a current member before adding a
new member beyond 30. Record an explicit capacity decision for an exception.

## Ownership consistency

An Own grammar's ownership row and its registered `GrammarSource` must
agree. `GrammarMaintenanceOwn` holds if and only if the registry resolves
the grammar to `GrammarSourceGrammargenBlob`.

`Register` enforces one direction through `applyGrammarOwnership` in
grammar_ownership.go. An Own grammar's static `GrammarSourceTS2GoBlob` or
`GrammarSourceUnknown` value upgrades to `GrammarSourceGrammargenBlob` at
registration time.

`TestGrammarOwnershipConsistency` in
[grammar_ownership_consistency_test.go](../grammars/grammar_ownership_consistency_test.go)
checks both directions for every registered grammar. A registry entry
cannot advertise `GrammarSourceGrammargenBlob` without a matching Own row.
An Own row cannot go stale against a registry entry that stops advertising
`GrammarSourceGrammargenBlob`.

## YAML ownership

YAML is Tier 1 and Own. Its canonical grammar source is
[yaml_grammar.go](../grammargen/yaml_grammar.go) (`yamlUpstreamGrammar`, emitted
from the pinned `src/grammar.json`), wrapped by `YAMLGrammar()` in
[yaml_tablebuild.go](../grammargen/yaml_tablebuild.go) (`TableBuilderTreeSitter`).
Its canonical external scanner is
[yaml_scanner.go](../grammars/runtime/yaml_scanner.go).

The source is tree-sitter-yaml commit
`a1c4812a73ec5e089de8e441fdea3a921e8d5079`, under the MIT license.

`yamlExternalScannerSpec` in
[yaml_scanner.go](../grammars/runtime/yaml_scanner.go) pins that commit and the
SHA-256 of each upstream scanner source file the Go port tracks. Update those
pins with every YAML grammar bump.

The owned scanner accepts quoted scalar continuation and closing delimiters
after a line break. The equivalent pinned C overlay is
[tree-sitter-yaml-multiline-quoted-scalars.patch](../grammars/patches/tree-sitter-yaml-multiline-quoted-scalars.patch).

The C overlay exists only for differential testing. `cmd/ts2go` does not
generate YAML artifacts. Grammargen owns the YAML release artifact.

All 113 tokens of YAML come from its external scanner. The lexer therefore
starts in a state that accepts the end of the text at any place, as the pinned
`parser.c` does. That state decides what a syntax error becomes.

To take a new version of the grammar, write the Go source from its
`src/grammar.json`, and set the commit and the version in `yaml_tablebuild.go`:

```sh
go run ./cmd/grammargen -json <path>/src/grammar.json -func yamlUpstreamGrammar -go grammargen/yaml_grammar.go
```

Regenerate the blob with:

```sh
go run ./cmd/grammargen emit yaml -bin grammars/grammar_blobs/yaml.bin
```

Run the focused evidence with:

```sh
go test ./grammargen -run '^TestYAML' -count=1
go test ./grammargen -run '^TestGrammargenOwnedBlobsAreReproducible$/^yaml$' -count=1
go test ./grammars -run '^TestYAMLSingleQuotedMultilineScalarWithoutIndent$' -count=1
bash cgo_harness/docker/run_parity_in_docker.sh --no-build -- \
  "cd /workspace/cgo_harness && go test . -tags 'cgo treesitter_c_parity' \
  -run '^TestYAMLOwnedGrammarLockedCParity$' -count=1 -parallel 1"
```

The reproducibility test requires the regenerated blob to decode to the same
`*gotreesitter.Language` as the shipped blob (see
`grammargen/blob_reproducibility_test.go` for why the check compares decoded
tables, not raw bytes). The C test requires matching tree shape, spans,
fields, and node names.

## Go ownership

Go is Tier 1 and Own. Its canonical grammar source is
[go_grammar.go](../grammargen/go_grammar.go), `GoCoreGrammar()`: the text of
tree-sitter-go's `grammar.json`, with no external token, plus four overlays
mirrored in the C oracle:

- [Method type parameters](../grammars/patches/tree-sitter-go-method-type-parameters.patch)
  add `type_parameters` to `method_declaration` (`tree-sitter/tree-sitter-go#198`).
- [Const groups](../grammars/patches/tree-sitter-go-syntax.patch) allow
  the last spec to end without a semicolon or newline before `)`
  (`tree-sitter/tree-sitter-go#206`).
- [Empty initializers](../grammars/patches/tree-sitter-go-syntax.patch)
  permit `if ; x {}` and `switch ; v.(type) {}` without creating an
  `initializer` field (`tree-sitter/tree-sitter-go#205`).
- [Go 1.26 new arguments](../grammars/patches/tree-sitter-go-syntax.patch)
  allow an expression in the first position of the argument list shared by
  `new` and `make`. Ambiguous arguments retain the type interpretation
  (`tree-sitter/tree-sitter-go#202`).

The shipped blob is built from that text by `internal/tablebuild`, the port of
the tree-sitter generator's table builder (release v0.27.1), through the recipe
field `Grammar.TableBuilder`. The tables for the unmodified pinned baseline
(`goUpstreamCoreGrammar()`) equal the generator's `parser.c` for the pinned
grammar commit. The scanner for the earlier recipe's
`_automatic_semicolon` token, [go_scanner.go](../grammars/runtime/go_scanner.go),
is no longer registered for the default Go grammar, and no language binds it. The
type `GoExternalScanner` remains in the package.

Regenerate the blob with:

```sh
go run ./cmd/grammargen -bin grammars/grammar_blobs/go.bin go
```

The builder has no `-lr-split` option, and `cmd/grammargen` fails if you pass
it for Go.

Run the focused evidence with:

```sh
go test ./grammargen -run '^TestGrammargenOwnedBlobsAreReproducible$/^go$' -count=1
bash cgo_harness/docker/run_single_grammar_parity.sh go_lang --no-build
```

`TestGrammargenOwnedBlobsAreReproducible` requires the regenerated blob to
decode to the same `*gotreesitter.Language` as the shipped blob. The Docker
suite requires matching tree shape, spans, fields, and node names against pinned
C. Any blob change must also update that blob's record in
`testdata/ccore_certificates.json` through the
[graduation gate](v1-design.md#graduation-gate-one-language), then render
`internal/ccore/certified/gen.go` with `go run ./cmd/ccorecert`.

## JavaScript, TypeScript, and TSX ownership

JavaScript, TypeScript, and TSX are Tier 1 and Own. Their canonical grammar
sources are:

- [javascript_grammar.go](../grammargen/javascript_grammar.go) (`javascriptUpstreamGrammar`, emitted verbatim from pinned `tree-sitter-javascript` 0.25.0 `src/grammar.json`),
- [typescript_grammar.go](../grammargen/typescript_grammar.go) (`typescriptUpstreamGrammar`, emitted verbatim from pinned `tree-sitter-typescript` 0.23.2 plus the `import_type` / variance / tuple-label / generic-tagged-template overlay),
- [javascript_tablebuild.go](../grammargen/javascript_tablebuild.go) (`JavaScriptGrammar` and `TypeScriptGrammar`, setting `TableBuilderTreeSitter`, grammar versions, and ES2018 tagged-template invalid backslash escape support via `applyES2018TaggedTemplateEscapes`), and
- [tsx_grammar.go](../grammargen/tsx_grammar.go) (`TSXGrammar`, which derives TSX from `TypeScriptGrammar` with four edits so any TypeScript fix reaches TSX with no second copy of the rules: rename to `tsx`, drop `type_assertion` from `expression`, insert `_jsx_element` after `primary_expression`, and update the two JSX/type-parameter conflicts).

All three build tables with `internal/tablebuild` (`TableBuilderTreeSitter`),
matching the tree-sitter v0.27.1 generator at ABI 15 (`javascript`: 1,879
states, 264 symbols, 14 reserved-word sets of width 35; `typescript`: 5,984
states, 385 symbols; `tsx`: 6,091 states, 402 symbols). Their canonical
external scanners are [javascript_scanner.go](../grammars/runtime/javascript_scanner.go),
[typescript_scanner.go](../grammars/runtime/typescript_scanner.go), and
[tsx_scanner.go](../grammars/runtime/tsx_scanner.go).

The equivalent pinned C overlays for differential testing live in
[tree-sitter-javascript-jsx-text-ampersand.patch](../grammars/patches/tree-sitter-javascript-jsx-text-ampersand.patch),
[tree-sitter-javascript-tagged-template-escapes.patch](../grammars/patches/tree-sitter-javascript-tagged-template-escapes.patch),
[tree-sitter-typescript-import-type.patch](../grammars/patches/tree-sitter-typescript-import-type.patch),
and [tree-sitter-tsx-jsx-text-ampersand.patch](../grammars/patches/tree-sitter-tsx-jsx-text-ampersand.patch).

Regenerate the blobs with:

```sh
go run ./cmd/grammargen emit javascript -bin grammars/grammar_blobs/javascript.bin
go run ./cmd/grammargen emit typescript -bin grammars/grammar_blobs/typescript.bin
go run ./cmd/grammargen emit tsx -bin grammars/grammar_blobs/tsx.bin
```

None of these recipes take `-lr-split`.

## Regex ownership

Regex is grammargen-owned (`grammars/registry_builtin_gen.go`'s `"regex"`
entry sets `GrammarSourceGrammargenBlob`), but it has no
`cmd/grammargen` builtin grammar function. Its canonical source is
upstream's own resolved `grammar.json`, imported with `ImportGrammarJSON`.
Regex is not in the Tier 1 set.

The pinned upstream commit is `b2ac15e27fce703d2f37a79ccd94a5c0cbe9720b`
(tag `0.25.0`) of
[tree-sitter/tree-sitter-regex](https://github.com/tree-sitter/tree-sitter-regex),
MIT license, matching `grammars/languages.lock`'s `regex` entry. A pinned
copy of that commit's `src/grammar.json` lives at
[regex_upstream_grammar.json](../grammargen/testdata/regex_upstream_grammar.json)
(sha256
`a2e6cef007b68b11ea646d866e58747686b167c24789c1092958e9c77b27c6f6`), so the
reproducibility test does not need network access or a live checkout.

Regenerate the blob with:

```sh
go run ./cmd/grammargen -table-builder tree-sitter \
  -json grammargen/testdata/regex_upstream_grammar.json \
  -bin grammars/grammar_blobs/regex.bin
```

The shipped `regex.bin` is built from that pinned `grammar.json` with
`internal/tablebuild` (`-table-builder tree-sitter`), so its tables match
tree-sitter-regex's pinned `parser.c`. Do not pass `-lr-split`: the
tree-sitter table builder has no LR split option. `TestRegexImportCharacterClassRangeParity`
separately sets `BinaryRepeatMode = true` before parsing two samples — that is
a smaller, independently-correct construction it uses for a behavioral check,
not the recipe that reproduces the shipped blob's tables.

Run the focused evidence with:

```sh
go test ./grammargen -run '^TestGrammargenOwnedBlobsAreReproducible$/^regex$' -count=1
go test ./grammargen -run '^TestRegexImportCharacterClassRangeParity$' -count=1
bash cgo_harness/docker/run_single_grammar_parity.sh regex
```

`TestGrammargenOwnedBlobsAreReproducible` requires the regenerated blob to
decode to the same `*gotreesitter.Language` as the shipped blob. The Docker
run compares the imported grammar's real-corpus parse output against the
tree-sitter C parser for 25 regex-pattern samples.

## Swift ownership

Swift is Tier 1 and Own. Its canonical grammar source is
[swift_grammar.go](../grammargen/swift_grammar.go), the text of
tree-sitter-swift's `grammar.json` (`swiftUpstreamGrammar()`, emitted with
`cmd/grammargen`), with no change of its own. `SwiftGrammar()` in
[swift_tablebuild.go](../grammargen/swift_tablebuild.go) adds only the table
builder and the grammar version. Its canonical external scanner is
[swift_scanner.go](../grammars/runtime/swift_scanner.go), a port of the
pinned `src/scanner.c`.

The pinned upstream commit is `171fa3bc343233fe07f5e17205aaada33d778825`
(release 0.7.4) of
[alex-pinkus/tree-sitter-swift](https://github.com/alex-pinkus/tree-sitter-swift),
MIT license, matching `grammars/languages.lock`'s `swift` entry.
`tree-sitter/tree-sitter-swift` is the abandoned upstream origin.
`alex-pinkus/tree-sitter-swift` is the actively maintained fork gotreesitter
follows. See `CHANGELOG.md` for the switch.

That commit holds `src/grammar.json` and `src/node-types.json` but no
`parser.c`. The C oracle is `src/parser.c` as the unmodified tree-sitter
generator writes it from `src/grammar.json`, at ABI 15: release v0.27.2, the
newest at the pin (v0.27.1 writes the same file; v0.27.2 differs from v0.27.1
only in how it merges states of a grammar with reserved words, and Swift has
none). The parity image builds both releases from their crates.io source under
`/opt/tree-sitter-cli/<version>`, and `cgo_harness/parity_c_loader_cgo.go`
(`parityPinnedGenerators`) selects v0.27.2 for Swift. The shipped blob is built
by `internal/tablebuild` (the recipe field `Grammar.TableBuilder`), the port
of the generator's table builder, and its tables equal that `parser.c`: 11,522
states, 567 symbols, 222 tokens, 274 production ids, 47 fields, 34 external
tokens.

Regenerate the blob with:

```sh
go run ./cmd/grammargen -bin grammars/grammar_blobs/swift.bin swift
```

The builder has no `-lr-split` option, and `cmd/grammargen` fails if you pass
it for Swift.

Regenerate the reference set that `internal/tablebuild/testdata/swift` was
written from (inside the parity image):

```sh
bash cgo_harness/docker/tablebuild_reference.sh swift --also-cli 0.27.2
```

Run the focused evidence with:

```sh
go test ./grammargen -run '^(TestSwiftGrammarEqualsPinnedGrammarJSON|TestSwiftBlobEqualsPinnedTables)$' -count=1
go test ./grammargen -run '^TestGrammargenOwnedBlobsAreReproducible$/^swift$' -count=1
go test ./grammars -run '^TestGrammargenBlobProvenance$/^swift$' -count=1
go test ./internal/tablebuild -run '^(TestL1|TestL2|TestL3|TestL4|TestL5)$' -count=1
bash cgo_harness/docker/run_single_grammar_parity.sh swift
```

`TestSwiftGrammarEqualsPinnedGrammarJSON` (layer L0) requires the exported
grammar to equal the pinned `grammar.json`. `TestSwiftBlobEqualsPinnedTables`
(layer L6) requires the blob to decode to a `Language` equal to the one that
`cmd/ts2go` reads from the generator's `parser.c`. The Docker suite compares
tree shape, spans, fields, and node names against the tree-sitter C parser.

## Python ownership

Python is Tier 1 and Own. Its canonical grammar source is
[python_grammar.go](../grammargen/python_grammar.go) (`pythonUpstreamGrammar`, emitted verbatim from pinned `tree-sitter-python` 0.25.0 `src/grammar.json`), wrapped by `PythonGrammar()` in [python_tablebuild.go](../grammargen/python_tablebuild.go) (`TableBuilderTreeSitter`, version `[0,25,0]`, and `applyPythonPEP696TypeParameterDefaults` implementing PEP 696 type parameter defaults ahead of `tree-sitter/tree-sitter-python#366`). Its canonical external scanner is [python_scanner.go](../grammars/runtime/python_scanner.go).

The equivalent pinned C overlay for differential testing lives in [tree-sitter-python-pep696-type-parameters.patch](../grammars/patches/tree-sitter-python-pep696-type-parameters.patch).

Regenerate the blob with:

```sh
go run ./cmd/grammargen emit python -bin grammars/grammar_blobs/python.bin
```

Run the focused evidence with:

```sh
go test ./grammargen -run '^TestGrammargenOwnedBlobsAreReproducible$/^python$' -count=1
go test ./grammars -run '^TestPythonPEP696' -count=1
bash cgo_harness/docker/run_single_grammar_parity.sh python
```

## Owned grammars catalog (28 grammars)

All **28** `GrammarMaintenanceOwn` entries in
[grammar_ownership.go](../grammars/grammar_ownership.go) are built by
`cmd/grammargen` (`go`, `javascript`, `python`, `regex`, `swift`, `tsx`,
`typescript`, `yaml`, plus the 20 grammars moved from upstream-blocked `ts2go` builds in
[#1911](https://github.com/odvcencio/gotreesitter/pull/1911)–[#1914](https://github.com/odvcencio/gotreesitter/pull/1914)). Every entry is
verified by `TestGrammargenOwnedBlobsAreReproducible` in
[blob_reproducibility_test.go](../grammargen/blob_reproducibility_test.go)
(and [blob_reproducibility_disassembly_test.go](../grammargen/blob_reproducibility_disassembly_test.go)
when not building with `-tags gotreesitter_no_copyleft`).

All owned grammars build tables with `internal/tablebuild`
(`TableBuilderTreeSitter`); `regex` reaches it by importing its pinned
`grammar.json` with `ImportGrammarJSON` and `-table-builder tree-sitter`;
`earthfile` additionally sets
`TableBuilderExactEOF` (now a no-op: the table builder always writes C's end-of-input step, including `ADVANCE_MAP(0, ...)` transitions). None of these recipes take `-lr-split`.

| Grammar | Tier | License | Pinned upstream commit | Table builder / recipe | Regenerate command |
| --- | --- | --- | --- | --- | --- |
| `cobol` | 2 | MIT | `e99dbdc3` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit cobol -bin grammars/grammar_blobs/cobol.bin` |
| `disassembly` | 2 | GPL-3.0 (`!gotreesitter_no_copyleft`) | `0229c021` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit disassembly -bin grammars/grammar_blobs/disassembly.bin` |
| `dot` | 2 | MIT | `80327abb` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit dot -bin grammars/grammar_blobs/dot.bin` |
| `earthfile` | 2 | MIT | `5baef887` | `TableBuilderTreeSitter` + `TableBuilderExactEOF` | `go run ./cmd/grammargen emit earthfile -bin grammars/grammar_blobs/earthfile.bin` |
| `fish` | 2 | Unlicense | `fa2143f5` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit fish -bin grammars/grammar_blobs/fish.bin` |
| `fsharp` | 2 | MIT | `b576ecf7` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit fsharp -bin grammars/grammar_blobs/fsharp.bin` |
| `gn` | 2 | MIT | `bc06955b` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit gn -bin grammars/grammar_blobs/gn.bin` |
| `go` | 1 | MIT | `2346a3ab` | `TableBuilderTreeSitter` (`GoCoreGrammar`) | `go run ./cmd/grammargen emit go -bin grammars/grammar_blobs/go.bin` |
| `heex` | 2 | MIT | `b5a7cb5f` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit heex -bin grammars/grammar_blobs/heex.bin` |
| `http` | 2 | MIT | `db8b4398` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit http -bin grammars/grammar_blobs/http.bin` |
| `hurl` | 2 | Apache-2.0 | `597efbd7` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit hurl -bin grammars/grammar_blobs/hurl.bin` |
| `javascript` | 1 | MIT | `58404d8c` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit javascript -bin grammars/grammar_blobs/javascript.bin` |
| `jq` | 2 | GPL-3.0 (`!gotreesitter_no_copyleft`) | `1e139eba` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit jq -bin grammars/grammar_blobs/jq.bin` |
| `jsonnet` | 2 | MIT | `ddd075f1` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit jsonnet -bin grammars/grammar_blobs/jsonnet.bin` |
| `liquid` | 2 | MIT | `fa11c7ba` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit liquid -bin grammars/grammar_blobs/liquid.bin` |
| `nickel` | 2 | MIT | `b5b6cc3b` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit nickel -bin grammars/grammar_blobs/nickel.bin` |
| `properties` | 2 | MIT | `6310671b` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit properties -bin grammars/grammar_blobs/properties.bin` |
| `python` | 1 | MIT | `26855eab` | `TableBuilderTreeSitter` (`PythonGrammar`) | `go run ./cmd/grammargen emit python -bin grammars/grammar_blobs/python.bin` |
| `regex` | 2 | MIT | `b2ac15e2` | `TableBuilderTreeSitter` (`ImportGrammarJSON`) | `go run ./cmd/grammargen -table-builder tree-sitter -json grammargen/testdata/regex_upstream_grammar.json -bin grammars/grammar_blobs/regex.bin` |
| `requirements` | 2 | MIT | `caeb2ba8` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit requirements -bin grammars/grammar_blobs/requirements.bin` |
| `robot` | 2 | ISC | `278958ff` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit robot -bin grammars/grammar_blobs/robot.bin` |
| `rst` | 2 | MIT | `4e562e15` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit rst -bin grammars/grammar_blobs/rst.bin` |
| `squirrel` | 2 | MIT | `072c9697` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit squirrel -bin grammars/grammar_blobs/squirrel.bin` |
| `swift` | 1 | MIT | `171fa3bc` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit swift -bin grammars/grammar_blobs/swift.bin` |
| `tsx` | 1 | MIT | `75b3874e` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit tsx -bin grammars/grammar_blobs/tsx.bin` |
| `typescript` | 1 | MIT | `75b3874e` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit typescript -bin grammars/grammar_blobs/typescript.bin` |
| `uxntal` | 2 | MIT | `ad9b638b` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit uxntal -bin grammars/grammar_blobs/uxntal.bin` |
| `yaml` | 1 | MIT | `a1c4812a` | `TableBuilderTreeSitter` | `go run ./cmd/grammargen emit yaml -bin grammars/grammar_blobs/yaml.bin` |

Verify reproducibility and provenance for any owned grammar with:

```sh
go test ./grammargen -run '^TestGrammargenOwnedBlobsAreReproducible$/^<lang>$' -count=1
go test ./grammars -run '^(TestGrammarOwnershipConsistency|TestGrammargenBlobProvenance)$' -count=1
```

`TestGrammargenBlobProvenance` covers every owned grammar except `yaml`;
YAML's evidence is listed under [YAML ownership](#yaml-ownership).

## Change and release gate

Use this sequence for every Lead or Own grammar change:

1. Capture a minimal valid source.
2. Add a realistic user fixture.
3. Change the canonical source layer.
4. Regenerate every affected artifact.
5. Build the matching C oracle.
6. Compare full trees and classify each difference.
7. Measure parse time, allocation, and peak memory.
8. Ship when the gates pass.

Do not edit a generated blob by hand. Do not adopt an upstream update without
the same evidence. Preserve the local fixture when upstream absorbs a fix.

## Weekly grammar update reports

The weekly `grammar-lock-update` workflow plans candidate commits in
`grammars/update_tier1_core100.txt` and runs `cmd/grammar_update_guard` to
check scanner-facing files and external tokens. It creates or updates one
open issue titled "Grammar updates available" with the `grammar-updates`
label. The issue lists each available update's current and new refs, an
upstream compare link, scanner-facing changes, and held-back reasons. The
workflow closes the issue when no updates remain in that scope.

The workflow leaves the lock and generated blobs unchanged. Each grammar
update needs its own PR with regenerated blobs, CI results, and per-grammar
locked-C parity results. A scanner-facing change also needs a reviewed Go
scanner port before the update can proceed. The plan, scanner report,
held-back list, and issue body remain available as workflow artifacts.

## Automation rule

Use a manifest entry for each pinned overlay. Do not add grammar-name branches
for individual fixes. An overlay must fail when it no longer applies.

Use language-specific Docker parity runs for C validation. Run one grammar at
a time while a failure is under investigation.
