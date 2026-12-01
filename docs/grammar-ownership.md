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
It records every Tier 1 class and owned grammar provenance. It also records a
small number of Own grammars outside Tier 1, such as regex.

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
[yaml_grammar.go](../grammargen/yaml_grammar.go). Its canonical external scanner
is [yaml_scanner.go](../grammars/runtime/yaml_scanner.go).

The source is tree-sitter-yaml commit
`a1c4812a73ec5e089de8e441fdea3a921e8d5079`, under the MIT license. The Go DSL
is the release source. The checked-in blob is an output, not an editable input.

`yamlExternalScannerSpec` in
[yaml_scanner.go](../grammars/runtime/yaml_scanner.go) pins that commit and the
SHA-256 of each upstream scanner source file the Go port tracks. Update those
pins with every YAML grammar bump.

The owned scanner accepts quoted scalar continuation and closing delimiters
after a line break. The equivalent pinned C overlay is
[tree-sitter-yaml-multiline-quoted-scalars.patch](../grammars/patches/tree-sitter-yaml-multiline-quoted-scalars.patch).

The C overlay exists only for differential testing. `cmd/ts2go` does not
generate YAML artifacts. Grammargen owns the YAML release artifact.

YAML has 113 external scanner tokens. `YAMLGrammar` requires precise external
lexer states. The old reduced state builder lost required context in a
Kubernetes multi-document stream.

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
  "cd /workspace/cgo_harness && go test . -tags treesitter_c_parity \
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
tree-sitter-go's `grammar.json`, with no external token. The shipped blob is
built from that text by `internal/tablebuild`, the port of the tree-sitter
generator's table builder (release v0.27.1), through the recipe field
`Grammar.TableBuilder`. The tables equal the generator's `parser.c` for the
pinned grammar commit. The scanner for the earlier recipe's
`_automatic_semicolon` token, [go_scanner.go](../grammars/runtime/go_scanner.go),
is no longer registered; it stays for the compact scheduler's frozen Go
artifact (`internal/frozengo/go.bin`).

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
bash cgo_harness/docker/run_parity_in_docker.sh --no-build \
  -- "cd /workspace/cgo_harness && go test . -tags 'treesitter_c_parity gts_parsercorephase0' \
  -run '^(TestGoCompactIncrementalExecution.*Parity|TestGoCompactRecoveryVersionTurnsLockedC|TestStage6GoCompactCertification)$' \
  -count=1 -parallel 1"
```

`TestGrammargenOwnedBlobsAreReproducible` requires the regenerated blob to
decode to the same `*gotreesitter.Language` as the shipped blob. The Docker
suites require matching tree shape, spans, fields, node names, and the
certified compact/recovery route.

Regenerating the Go blob moves internal LALR state and production numbers.
These numbers are not part of the public contract. A handful of
`gts_parsercorephase0`-tagged tests in the root package pin them anyway, as
does `grammars/runtime/runtime_profiles.go`'s `"go"` certification entry.
Some pin the exact blob SHA-256; a few also pin exact internal state IDs or
work-item counts. Update all of them together with the blob. Run
`rg -n "<old-sha256-prefix>"` to find every pinned site.

## TSX grammargen source

TSX is Tier 1 and Mirror, so `grammars/grammar_blobs/tsx.bin` comes from the
upstream import, not from grammargen. The grammargen definition in
[tsx_grammar.go](../grammargen/tsx_grammar.go) is hand-written source, not
generated output. It builds TSX from `TypeScriptGrammar` and applies four edits:

1. Rename the grammar to `tsx`.
2. Drop `type_assertion` from `expression`.
3. Add `_jsx_element` to `expression`, after `primary_expression`.
4. Replace the `primary_type`/`type_parameter` conflict with
   `jsx_opening_element`/`type_parameter`, and add the conflict
   `jsx_namespace_name`/`primary_type`.

A TypeScript grammar change reaches TSX with no second edit. Member order and
conflict order carry through to the parse tables, so keep the edits in place.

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
