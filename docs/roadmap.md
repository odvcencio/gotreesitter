# Roadmap

v0.59.0 completes core certification across all **206 of 206** built-in grammars (including all 50 top-50, 100 top-100, and 30 Tier 1 grammars) and removes the compact scheduler ([#1858](https://github.com/odvcencio/gotreesitter/pull/1858)). What remains for `v1.0.0-rc.1` is retiring the legacy engine and completing the generated root facade. The certified core in `internal/ccore` matches pinned C (tree-sitter 0.27.1).

The [v1 design](v1-design.md) defines the rules and gates.
This page says where the work stands, what is left, and how progress is measured.
For the CI-checked per-grammar matrix across all 206 bundled grammars, see the [grammar status dashboard](grammar-dashboard.md).
The counts below are from [main at `b7d45f4e5`](https://github.com/odvcencio/gotreesitter/commit/b7d45f4e575a1d2df407d92fe141bb28cf35f23f). Each row names the files to recount from.

## Where we are

| Measure | Now | Target | Source |
| --- | --- | --- | --- |
| Certified grammars | 206 of 206 | 206, less any owner-approved known differences | [Grammar status dashboard](grammar-dashboard.md), [certificates by blob hash](../testdata/ccore_certificates.json), and the [route reachability table](../roottest/admission/testdata/route_reachability.golden) |
| Certified top-50 grammars | 50 of 50 | 50 | the same files and the [top-50 membership](v1-design.md#top-50-membership) |
| Certified top-100 grammars | 100 of 100 | 100 for v0.59.0 (done) | the same files and the [minor-release cohort](#the-top-100-for-the-next-minor-release) |
| Root Go files | 449 | 120, then 25 | [`cmd/v1layout/root_files.txt`](../cmd/v1layout/root_files.txt); `rootBudget` in [`cmd/v1layout/main.go`](../cmd/v1layout/main.go) |
| Stale grammar blobs | 76 | 0 | [`cmd/ts2go/testdata/blob_freshness_allowlist.txt`](../cmd/ts2go/testdata/blob_freshness_allowlist.txt) |
| Known differences from the C oracle | 9 | 0, or owner-approved | [`cgo_harness/c_oracle_known_differences_test.go`](../cgo_harness/c_oracle_known_differences_test.go) |
| Language-name comparisons in engine files (D6) | 277 rows (460 uses, 33 through parameters; 91 env reads) | 0 | [`cmd/v1guard/language_allowlist.txt`](../cmd/v1guard/language_allowlist.txt) and `go run ./cmd/v1guard` |
| Recovery parity board | 79 of 79 (`HasError`: 79 of 79) | at least 60 of 79, 100% `HasError` | [C parity boards](c-parity-boards.md#recovery) (`TestParityRecoveryBoard`) |

A certificate lets the core serve a grammar's exact blob in the modes it passed at the [graduation gate](v1-design.md#graduation-gate-one-language). At this snapshot, all 206 grammars carry `Fresh`, `Recover`, and `Incr` (and all 118 grammars with external scanners carry `Scanner`). 141 of 206 carry `Ranges` for included-range parsing, 163 of 206 carry `ErrReuse` for incremental parsing through syntax errors, and 11 carry `Forest` for fresh native forest epochs (`arduino`, `awk`, `gitattributes`, `gitignore`, `javascript`, `json5`, `kdl`, `nix`, `prisma`, `squirrel`, and `uxntal`). Authzed, C, C++, and Java carry the registered `table-v1` scan provider. The core serves all 206 when a logger, progress callback, or `SetParseWorkLimits` is set, and returns an empty stopped tree when an early parse stop fires ([#1877](https://github.com/odvcencio/gotreesitter/pull/1877)). Across all 26 measured entry points, 4,162 cells run on core (77.7%), 884 fall back to legacy, and 310 skip (`parser_parse` is 206 of 206 on core). [Route reachability table](../roottest/admission/testdata/route_reachability.golden)

One older engine remains:

- The **legacy engine** is the root GLR parser. Every built-in grammar is now certified, so the legacy engine serves only explicit opt-outs (`SetAdmissionCandidateRoute(false)`) and uncertified option declines from the core (for example, included ranges on the 65 grammars without `Ranges` or a custom caller `TokenSource`). (The compact scheduler was retired and removed in [#1858](https://github.com/odvcencio/gotreesitter/pull/1858).)

## Stage 1: certify grammars (complete)

Stage 1 is complete: all 206 of 206 built-in grammars have passed the graduation gate and ship with certificates on `internal/ccore` (50 of 50 top-50, 100 of 100 top-100, 106 of 106 long-tail, 30 of 30 Tier 1).

### The top 100 for the next minor release

Start with the [v1 top 50](v1-design.md#top-50-membership) and add `json5`, `gomod`, `ini`, `d`, `awk`, and `elm` for positions 51 through 56. The list for positions 57 through 100 is:

```text
markdown_inline jsdoc regex comment fsharp cuda glsl hlsl wgsl
verilog vhdl fortran ada cobol commonlisp scheme racket elisp nim
crystal gleam purescript luau gdscript astro angular twig jinja2 heex
embedded_template prisma nginx fish gitignore git_rebase gitcommit
git_config diff meson starlark bicep csv llvm less
```

All 50 top-50 grammars and all 100 top-100 grammars are certified on `b7d45f4e5` (0 remaining in the [grammar status dashboard](grammar-dashboard.md#uncertified-cohort-backlog)) and ship in v0.59.0 under the [top-100 release and documentation checklist](releasing.md#the-top-100-minor-release).

### Remaining grammar hygiene

All 206 bundled grammars are certified. Ongoing hygiene tracks shrinking the 76 stale entries in the [blob freshness allowlist](../cmd/ts2go/testdata/blob_freshness_allowlist.txt), expanding `Ranges` (65 grammars remaining) and `ErrReuse` (43 grammars remaining), and retiring the 9 remaining entries in [`c_oracle_known_differences_test.go`](../cgo_harness/c_oracle_known_differences_test.go).

Lean 4 is opt-in and needs an admission census run before it joins the 206-grammar catalog.

## Stage 2: delete the older engines

Engine removal requires the owner's approval. With Stage 1 complete and the compact scheduler removed, retiring the legacy engine and completing the generated root facade are the remaining structural steps before `v1.0.0-rc.1`.

1. **Track which engine serves each case.** The [route reachability test](../roottest/admission/route_reachability_test.go) records the engine that serves each measured entry point and option for each certified grammar. Use its table to track shrinking legacy coverage (currently 884 legacy cells of 5,356 total).
2. **Close the remaining public route gaps.** Parse stops, `SetParseWorkLimits`, `SetLogger`, `SetProgressCallback`, and observers are now served on the core ([#1840](https://github.com/odvcencio/gotreesitter/pull/1840), [#1877](https://github.com/odvcencio/gotreesitter/pull/1877), closing [#1822](https://github.com/odvcencio/gotreesitter/issues/1822)). Remaining gaps are expanding `Ranges` to the other 65 grammars, expanding `ErrReuse` to the other 43 grammars, and graduating ordinary caller `TokenSource` support.
3. **Delete the compact scheduler.** Done ([#1858](https://github.com/odvcencio/gotreesitter/pull/1858)): `internal/parsercorephase0/` and its root/test/CI scaffolding have been removed, leaving only the fail-closed public switch stub until v1.0.
4. **Delete the legacy arms of certified grammars.** Possible once step 2 makes them unreachable and the gate's baseline no longer depends on the legacy engine's default route.
5. **Delete the legacy engine.** All 206 built-in grammars have now graduated ([v1 design](v1-design.md#rules)); deletion awaits completion of step 2/4 and owner approval.
6. **Build the root facade.** Generated defined types and forwarding methods (D9) replace the root engine files; the public `Node` must stop being the legacy node first.

### Public API changes for v1

| Public path | v1 outcome |
| --- | --- |
| A parse stop fires | Return an empty stopped tree with its stop reason (already active on certified routes since [#1877](https://github.com/odvcencio/gotreesitter/pull/1877)). |
| `SetParseWorkLimits` | Serve iteration and node limits on the core (done in [#1877](https://github.com/odvcencio/gotreesitter/pull/1877)). Remove `StackDepthLimit`. |
| `SetGLRTrace` | Remove the public method. |
| `SetAmbiguityProfile` | Move ambiguity profiling to `internal/diag`. |
| `GOT_PARSE_PROGRESS` | Replace it with `SetProgressCallback` (added in [#1840](https://github.com/odvcencio/gotreesitter/pull/1840)), following C's progress callback. |
| Ordinary caller `TokenSource` | Serve it on the core and add a graduation check for the token stream. |
| `ParseForestExperimental` | Remove the public method and keep forest parsing inside the core. |

### Root file targets

`cmd/v1layout` enforces a ceiling that falls with each move. [Repository map](repository-map.md#root-file-limits)

| Root `.go` files at most | After |
| --- | --- |
| 449 | now (`rootBudget`, tightened from 621 after [#1858](https://github.com/odvcencio/gotreesitter/pull/1858) retired the compact scheduler) |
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
