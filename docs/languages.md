# Supported languages

206 grammars ship in the registry. All 206 are certified on `internal/ccore` (28 `GrammarMaintenanceOwn` via `grammargen` and 178 mirrored from upstream) and produce error-free parse trees on smoke samples. Run `go run ./cmd/parity_report` for current status.

- 118 external scanners (hand-written Go implementations of upstream C scanners, all bound and certified on `internal/ccore`)
- Every language uses the DFA lexer generated from its grammar tables. `grammars.NewGoTokenSource` is the one hand-written lexer that is left, for callers that need Go's automatic semicolons as tokens.

## Parse quality

`grammars.ParseSupportFor(name)` and `grammars.AuditParseSupport()`
report each grammar's `Backend`: `dfa` (generated DFA lexer, plus the
registered external scanner when the grammar needs one), `token_source`
(an entry that you registered with a `TokenSourceFactory`), `dfa-partial` (the grammar needs an
external scanner and none is registered, so external tokens are never
produced), or `unsupported` (incompatible ABI or no lexer tables).
All 206 built-in grammars report `dfa`. `LangEntry.Quality` still exists, but nothing
sets it, so it is always empty.

Having every required component does not
guarantee error-free trees on all inputs. Check
`tree.RootNode().HasError()` at runtime, and `tree.ParseStoppedEarly()` when
you set a timeout, a memory budget or work limits (see
[api-guide.md](api-guide.md#strict-parsing-and-partial-trees)).

<details>
<summary>Full language list (206)</summary>

`ada`, `agda`, `angular`, `apex`, `arduino`, `asm`, `astro`, `authzed`, `awk`, `bash`, `bass`, `beancount`, `bibtex`, `bicep`, `bitbake`, `blade`, `brightscript`, `c`, `c_sharp`, `caddy`, `cairo`, `capnp`, `chatito`, `circom`, `clojure`, `cmake`, `cobol`, `comment`, `commonlisp`, `cooklang`, `corn`, `cpon`, `cpp`, `crystal`, `css`, `csv`, `cuda`, `cue`, `cylc`, `d`, `dart`, `desktop`, `devicetree`, `dhall`, `diff`, `disassembly`, `djot`, `dockerfile`, `dot`, `doxygen`, `dtd`, `earthfile`, `ebnf`, `editorconfig`, `eds`, `eex`, `elisp`, `elixir`, `elm`, `elsa`, `embedded_template`, `enforce`, `erlang`, `facility`, `faust`, `fennel`, `fidl`, `firrtl`, `fish`, `foam`, `forth`, `fortran`, `fsharp`, `gdscript`, `git_config`, `git_rebase`, `gitattributes`, `gitcommit`, `gitignore`, `gleam`, `glsl`, `gn`, `go`, `godot_resource`, `gomod`, `graphql`, `groovy`, `hack`, `hare`, `haskell`, `haxe`, `hcl`, `heex`, `hlsl`, `html`, `http`, `hurl`, `hyprlang`, `ini`, `janet`, `java`, `javascript`, `jinja2`, `jq`, `jsdoc`, `json`, `json5`, `jsonnet`, `julia`, `just`, `kconfig`, `kdl`, `kotlin`, `ledger`, `less`, `linkerscript`, `liquid`, `llvm`, `lua`, `luau`, `make`, `markdown`, `markdown_inline`, `matlab`, `mermaid`, `meson`, `mojo`, `move`, `nginx`, `nickel`, `nim`, `ninja`, `nix`, `norg`, `nushell`, `objc`, `ocaml`, `odin`, `org`, `pascal`, `pem`, `perl`, `php`, `pkl`, `powershell`, `prisma`, `prolog`, `promql`, `properties`, `proto`, `pug`, `puppet`, `purescript`, `python`, `ql`, `r`, `racket`, `regex`, `rego`, `requirements`, `rescript`, `robot`, `ron`, `rst`, `ruby`, `rust`, `scala`, `scheme`, `scss`, `smithy`, `solidity`, `sparql`, `sql`, `squirrel`, `ssh_config`, `starlark`, `svelte`, `swift`, `tablegen`, `tcl`, `teal`, `templ`, `textproto`, `thrift`, `tlaplus`, `tmux`, `todotxt`, `toml`, `tsx`, `turtle`, `twig`, `typescript`, `typst`, `uxntal`, `v`, `verilog`, `vhdl`, `vimdoc`, `vue`, `wat`, `wgsl`, `wolfram`, `xml`, `yaml`, `yuck`, `zig`

</details>

## Query API

| Feature | Status |
|---|---|
| Compile + execute (`NewQuery`, `Execute`, `ExecuteNode`) | supported |
| Cursor streaming (`Exec`, `NextMatch`, `NextCapture`) | supported |
| Structural quantifiers (`?`, `*`, `+`) | supported |
| Alternation (`[...]`) | supported |
| Field matching (`name: (identifier)`) | supported |
| `#eq?` / `#not-eq?` | supported |
| `#match?` / `#not-match?` | supported |
| `#any-of?` / `#not-any-of?` | supported |
| `#lua-match?` / `#not-lua-match?` | supported |
| `#contains?` / `#not-contains?` | supported, with one text |
| `#has-ancestor?` / `#not-has-ancestor?` | supported |
| `#has-parent?` / `#not-has-parent?` | supported |
| `#is?` / `#is-not?` | recorded as metadata (`PropertyPredicatesForPattern`); does not filter matches |
| `#any-eq?` / `#any-not-eq?` | supported |
| `#any-match?` / `#any-not-match?` | supported |
| `#select-adjacent!` | supported |
| `#strip!` | supported |
| `#count?` (`">"`, `"<"`, `">="`, `"<="`, `"=="`, `"!="`) | supported; the operator needs its quotes |
| `#is-exported?` | supported |
| `#set!` directive | supported (read with `SetValues`) |
| `#set! @capture key value` | accepted; `SetValues` and highlight priorities ignore it |
| `#offset!` directive | supported (adjusts `QueryCapture.ByteRange`, `PointRange`, `Range`, and `Text`) |
| `SetValues` (read `#set!` metadata from matches) | supported |

All shipped highlight and tags queries compile (`206/206` highlight, `84/84` tags; tags queries are inferred from grammar symbols).

Text predicates follow the tree-sitter CLI 0.27.1 on purpose, matching
`tree-sitter query`: the `#any-*` string forms (`#any-eq?`, `#any-not-eq?`,
`#any-match?`, `#any-not-match?`) never reject a match, because they pass both
when one node satisfies the predicate and when none does. Every predicate passes
on a capture with zero nodes, except `#count?`, which counts zero.

## Adding a language

### Optional native Lean grammar

The Lean 4 grammar is an opt-in package during its default-fleet graduation.
It is authored with grammargen's Go domain-specific language (DSL). It does
not import another tree-sitter grammar.

```go
import _ "github.com/odvcencio/gotreesitter/grammars/lean"
```

The import registers `.lean`, `lean`, and `lean4` detection. Direct users can
call `lean.Language()` instead. The package includes highlights, outline tags,
and a Go scanner for nested comments.

Lean modules can extend their parser at runtime. The fixed grammar gives core
declarations stable nodes and preserves extension-specific lines as
`custom_command` nodes.

> Adding a language to your own project does **not** require forking this
> repo or following the in-tree steps below. See
> [docs/authoring-languages.md](authoring-languages.md) for the
> out-of-tree pipeline (grammar.json → blob → `LoadLanguage` /
> `RegisterExtension`) and
> [docs/external-scanners.md](external-scanners.md) for external
> scanners in Go. The steps below are for grammars embedded in this repo.

1. Add the grammar repo to `grammars/languages.manifest`
2. Add the new entry to `grammars/languages.lock` without moving other
   pins: `go run ./cmd/grammar_updater -lock grammars/languages.lock -sync-manifest -sync-manifest-only -write -report grammars/grammar_updates.json`
3. Generate tables from the pinned lock:
   `go run ./cmd/ts2go -manifest grammars/languages.lock -outdir ./grammars -package grammars`.
   Batch mode converts every lock entry except the 28 grammargen-owned
   grammars, so commit only the new grammar's generated files. Its highlight
   query is `grammars/internal/highlightqueries/upstream/<name>.scm`.
4. Add a smoke sample to `ParseSmokeSamples` in
   `grammars/smoke_samples.go`.
5. Add the grammar to `licenses/grammars.json` and run
   `go run ./cmd/gen_license_notices`.
6. Run `go run ./cmd/gen_linguist -manifest grammars/languages.manifest -languages-yml grammars/languages.yml`.
7. Run `go run ./cmd/gen_grammar_packages`.
8. Run `go run ./cmd/gen_subset_blob_embeds`.
9. Add the certificate record through the
   [graduation gate](v1-design.md#graduation-gate-one-language) and run
   `go run ./cmd/ccorecert`.
10. Run `go run ./cmd/grammardashboard -write-md docs/grammar-dashboard.md`.
11. Verify with `go run ./cmd/parity_report`. The graduation gate in step 9
    compares the grammar with pinned C. (`run_single_grammar_parity.sh` covers
    only the grammargen import-parity set that its `--list` prints, so it
    rejects a new grammar.)

`grammars.DetectLanguage(filename)` matches exact filenames first, then checks
up to four dot-suffixes longest-first (so multi-dot extensions like `.d.ts`,
`.blade.php`, and `.html.erb` beat single-dot fallbacks), consulting registered
extensions before the built-in Linguist table.

## Grammar lock updates

- `grammars/languages.lock` stores pinned refs for grammar update + parity automation.
- `cmd/grammar_updater` refreshes refs and emits a machine-readable report.
- `.github/workflows/grammar-lock-update.yml` creates or updates one
  "Grammar updates available" issue labeled `grammar-updates` on scheduled
  and manual runs. It reports current and new refs, upstream compare links,
  scanner-facing changes, and held-back reasons, then closes the issue when
  nothing is pending. It leaves the lock and generated blobs unchanged.
- Each grammar update needs its own PR with regenerated blobs, CI results,
  and per-grammar locked-C parity results.
- Hand-written scanner ports can also declare `ExternalScannerSpec` metadata
  with upstream source hashes and external-token names. When a grammar update
  changes `src/scanner.c` or the external-token list, treat it as scanner
  work: update the Go scanner binding/port before replacing generated blobs.
  A change to `grammar.json` only, with unchanged externals, follows the
  grammar's ownership class: a Mirror grammar bumps its lock commit and
  regenerates its blob with `cmd/ts2go` from the pinned `parser.c`; an
  Own grammar updates its Go DSL and regenerates its blob with
  `cmd/grammargen` (see [grammar-ownership.md](grammar-ownership.md)).
  Both then run per-grammar parity.

- Each shipped ts2go blob must equal a fresh conversion of its pinned,
  patched `parser.c` by the current `cmd/ts2go`, compared as decoded tables.
  The heavy CI tier checks this (`ts2go_blob_freshness`); any stale blobs are
  listed in `cmd/ts2go/testdata/blob_freshness_allowlist.txt` (currently empty),
  and a PR that regenerates one removes its line. To run the check locally:

  ```sh
  go run ./cmd/ts2go -manifest grammars/languages.lock -fetch-sources /tmp/ts2go-sources
  GTS_TS2GO_SOURCES=/tmp/ts2go-sources go test ./cmd/ts2go -run '^TestTS2GoBlobFreshness$' -count=1 -v
  ```

  The fetch regenerates `parser.c` for the patched grammars, so it needs npm
  and `tree-sitter` 0.24.7 (the parity image has both).

Manual refresh:

```sh
go run ./cmd/grammar_updater \
  -lock grammars/languages.lock \
  -allow-list grammars/update_tier1_core100.txt \
  -max-updates 10 \
  -write \
  -report grammars/grammar_updates.json
```
