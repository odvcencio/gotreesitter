# Roadmap

The next minor release follows core certification of the top 100 grammars. v1 finishes certification across the 206 supported grammars, retires the two older engines, and completes the generated root facade. The certified core in `internal/ccore` matches pinned C (tree-sitter 0.27.1).

The [v1 design](v1-design.md) defines the rules and gates.
This page says where the work stands, what is left, and how progress is measured.
For the CI-checked per-grammar matrix across all 206 bundled grammars, see the [grammar status dashboard](grammar-dashboard.md).
The counts below are from [main at `26ff8da39`](https://github.com/odvcencio/gotreesitter/commit/26ff8da3900596079fb799f4f30eb8447b120037). Each row names the files to recount from.

## Where we are

| Measure | Now | Target | Source |
| --- | --- | --- | --- |
| Certified grammars | 97 of 206 | 206, less any owner-approved known differences | [Grammar status dashboard](grammar-dashboard.md), [certificates by blob hash](../testdata/ccore_certificates.json), and the [route reachability table](../roottest/admission/testdata/route_reachability.golden) |
| Certified top-50 grammars | 49 of 50 | 50 | the same files and the [top-50 membership](v1-design.md#top-50-membership) |
| Certified top-100 grammars | 73 of 100 | 100 for the next minor release | the same files and the [minor-release cohort](#the-top-100-for-the-next-minor-release) |
| Root Go files | 621 | 120, then 25 | [`cmd/v1layout/root_files.txt`](../cmd/v1layout/root_files.txt); `rootBudget` in [`cmd/v1layout/main.go`](../cmd/v1layout/main.go) |
| Stale grammar blobs | 177 | 0 | [`cmd/ts2go/testdata/blob_freshness_allowlist.txt`](../cmd/ts2go/testdata/blob_freshness_allowlist.txt) |
| Known differences from the C oracle | 20 | 0, or owner-approved | [`cgo_harness/c_oracle_known_differences_test.go`](../cgo_harness/c_oracle_known_differences_test.go) |
| Language-name comparisons in engine files (D6) | 285 rows | 0 | [`cmd/v1guard/language_allowlist.txt`](../cmd/v1guard/language_allowlist.txt) |
| Recovery parity board | 79 of 79 (`HasError`: 79 of 79) | at least 60 of 79, 100% `HasError` | [C parity boards](c-parity-boards.md#recovery) (`TestParityRecoveryBoard`) |

A certificate lets the core serve a grammar's exact blob in the modes it passed at the [graduation gate](v1-design.md#graduation-gate-one-language). At this snapshot, Go, Haskell, JSON, Svelte, and Vue carry `Ranges` for included-range parsing. JavaScript, Nix, and Prisma carry `Forest` for fresh native forest epochs. Git Rebase, Haskell, PowerShell, Prisma, SCSS, Svelte, Twig, and Vue carry `ErrReuse` for incremental parsing through syntax errors. C, C++, and Java have certificates for the registered `table-v1` scan provider. The core serves all 97 when a logger or progress callback is set. [Route reachability table](../roottest/admission/testdata/route_reachability.golden)

Two older engines remain:

- The **compact scheduler** (`internal/parsercorephase0` and the root `parsercore_phase0*.go` files) is frozen and off by default.
- The **legacy engine** is the root GLR parser. It still serves every uncertified grammar and every decline from the core.

## Stage 1: certify grammars

Each grammar passes the graduation gate on its own. A pull request may include several certificates with the gate results for each grammar. Certificate-only changes and scanner ports can proceed beside table work.

### The top 100 for the next minor release

Start with the [v1 top 50](v1-design.md#top-50-membership) and add `json5`, `gomod`, `ini`, `d`, `awk`, and `elm` for positions 51 through 56. The working list for positions 57 through 100 is:

```text
markdown_inline jsdoc regex comment fsharp cuda glsl hlsl wgsl
verilog vhdl fortran ada cobol commonlisp scheme racket elisp nim
crystal gleam purescript luau gdscript astro angular twig jinja2 heex
embedded_template prisma nginx fish gitignore git_rebase gitcommit
git_config diff meson starlark bicep csv llvm less
```

At this snapshot, one of the top 50 still needs a certificate: Swift (see the [grammar status dashboard](grammar-dashboard.md#uncertified-cohort-backlog) for the remaining 26 grammars in positions 51 through 100).

Once all 100 have certificates on the candidate, follow the [top-100 release and documentation checklist](releasing.md#the-top-100-minor-release) to ship the cohort in one minor release.

### The remaining v1 grammar work

Certify each remaining grammar or document an approved known difference.
A known difference needs proof that the grammar cannot graduate, a minimal witness, the blocking mechanism traced to a table or grammar property, the reason no generic mechanism serves it, and the repository owner's approval. [Known-difference rule](v1-design.md#rules)
The blocker class of each grammar comes from its gate run. The usual classes are a scanner port, table equality with the upstream grammar, a stale blob, and a query difference.
The [blob freshness allowlist](../cmd/ts2go/testdata/blob_freshness_allowlist.txt) tracks which pinned grammars still need regenerated blobs.

Lean 4 is opt-in and needs an admission census run before it joins the count.

## Stage 2: delete the older engines

Engine removal requires the owner's approval.

1. **Track which engine serves each case.** The [route reachability test](../roottest/admission/route_reachability_test.go) records the engine that serves each measured entry point and option for each certified grammar. Use its table to track shrinking legacy coverage.
2. **Close the remaining public route gaps.** Expand included ranges grammar by grammar through the graduation gate. Land compatible additions as they are ready, announce removals in the minor release, and make the breaking changes in v1. [Core route tracker](https://github.com/odvcencio/gotreesitter/issues/1822)
3. **Delete the compact scheduler.** It is off by default with an empty allowlist. The `gts_no_parsercorephase0` build already compiles it out; `cmd/v1layout/api/gts_no_parsercorephase0.txt` lists the API lines that go with it.
4. **Delete the legacy arms of certified grammars.** Possible once step 2 makes them unreachable and the gate's baseline no longer depends on the legacy engine's default route.
5. **Delete the legacy engine.** The design allows this only after every grammar it supports has graduated ([v1 design](v1-design.md#rules)).
6. **Build the root facade.** Generated defined types and forwarding methods (D9) replace the root engine files; the public `Node` must stop being the legacy node first.

### Public API changes for v1

| Public path | v1 outcome |
| --- | --- |
| A parse stop fires | Return an empty stopped tree with its stop reason. |
| `SetParseWorkLimits` | Serve iteration and node limits on the core. Remove the stack-depth limit. |
| `SetGLRTrace` | Remove the public method. |
| `SetAmbiguityProfile` | Move ambiguity profiling to `internal/diag`. |
| `GOT_PARSE_PROGRESS` | Replace it with `SetProgressCallback`, following C's progress callback. |
| Ordinary caller `TokenSource` | Serve it on the core and add a graduation check for the token stream. |
| `ParseForestExperimental` | Remove the public method and keep forest parsing inside the core. |

### Root file targets

`cmd/v1layout` enforces a ceiling that falls with each move. [Repository map](repository-map.md#root-file-limits)

| Root `.go` files at most | After |
| --- | --- |
| 621 | now (`rootBudget`) |
| 550 | A regression-test folder and a corpus store exist, and the generated grammar shims are merged. |
| 500 | An existing engine subsystem moves into `internal/`. |
| 120 | The legacy engine files and their tests are deleted. |
| 25 | Only the generated facade, examples, and a contract test remain. |

## Stage 3: v1

The [v1.0 release gate](v1-design.md#v10-release-gate) is the list. In short:

- Every top-50 grammar certified, the older engines retired, and the generated root facade complete.
- Every other grammar certified, or recorded as an owner-approved known difference.
- The D13 speed targets met: engine floor for all 206, tuned for the top 50.
- Subtree reuse for every top-50 grammar, and 99th-percentile edit latency at most 20 ms at 137 KiB.
- Recovery parity on at least 60 of 79 cases, and the same `HasError` result as C (now 79 of 79 and ratcheted in CI; see [C parity boards](c-parity-boards.md#recovery)).
- The v1 API, the versioning policy, and grammar format v1 published.
- The [dashboard for all 206 grammars](grammar-dashboard.md) published and kept current by `cmd/grammardashboard -check` in CI.
- Tests passing on the six platform targets.

Recurring measurement is still needed for the D13 speed targets for the core.

## How progress is measured

Progress is the count of certified grammars, the shrinking of the lists above, and the nightly runs.
Recount each number from its source file rather than from this page.

- **Certified grammars and release cohorts**: `go run ./cmd/grammardashboard -check` (keeps [grammar-dashboard.md](grammar-dashboard.md) aligned with certificates, blobs, route reachability, ownership, and cohort lists).
- **Root Go files**: `go run ./cmd/v1layout`; `rootBudget` falls with each move.
- **Stale blobs and known differences**: their allowlists may only shrink.
- **D6 language-name rows and environment rows**: `go run ./cmd/v1guard` against its baselines.
- **Counters before timing**: work counters must not rise and reuse counters must not fall (D10). A PR may move a guarded counter only under the [R3 rule](v1-design.md#r3-counter-ledger-changes), and agents never approve an exception.
- **Nightly runs**: the fuzz and heavy-tier nights in a row that finish green, from the Actions history.

## References

- [Grammar status dashboard](grammar-dashboard.md) for the CI-checked 206-grammar certification, route, and freshness matrix.
- [v1 design](v1-design.md) for engine requirements and validation gates.
- [Repository map](repository-map.md) for file locations and ownership.
- [AGENTS.md](../AGENTS.md) for the required workflow and prose rules.
- [Release process](releasing.md) for publication procedures.
- [CHANGELOG.md](../CHANGELOG.md) and its [archive](changelog/) for shipped evidence.

Keep status in pull requests and their linked issues.
Attach reproducible evidence to PRs or release assets.
