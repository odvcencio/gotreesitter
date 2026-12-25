# C parity boards

This document is the board index for the strict C-oracle parity program.
Each board names a test under `cgo_harness/`, its scope, and its latest
verified count. Update the counts when a board moves.

All 206 bundled grammars now parse universally through `internal/ccore` (the
compact scheduler and legacy Go parser engine have been removed), and all
public queries execute through `internal/query`.

## Query semantics

Test: `cgo_harness/parity_query_semantics_test.go`
(`TestParityQuerySemantics`). Each case runs one query on one source through
both `gotreesitter` and the C reference oracle and compares captures. A query
rejected by the C compiler should be rejected by Go too.

Count: 107 cases, 104 agree, 3 tracked divergences (where the C query
compiler rejects a supertype pattern on ABI 15 grammars because `identifier` is
not a listed subtype of `expression` while Go compiles it, tracked in
[issue #1545](https://github.com/odvcencio/gotreesitter/issues/1545); on ABI 14
grammars such as `luau`, `(expression (identifier) @i)` compiles and agrees on
both sides). `WithStrictPatternValidation` makes Go refuse such a pattern too.

| Case | Owner board | Cause |
| --- | --- | --- |
| javascript `(expression (identifier) @i)` | query compiler (issue #1545) | `identifier` is not a listed subtype of `expression` in the ABI 15 subtype map; C reports `Impossible pattern`, Go compiles it. |
| python `(expression (identifier) @i)` | query compiler (issue #1545) | `identifier` is not a listed subtype of `expression` in the ABI 15 subtype map; C reports `Impossible pattern`, Go compiles it. |
| javascript `(expression . (identifier) @i)` | query compiler (issue #1545) | `identifier` is not a listed subtype of `expression` in the ABI 15 subtype map; C reports `Impossible pattern`, Go compiles it. |

Semantics shared with the C reference query cursor:

- A node type is a visible or supertype named symbol. Hidden rule names and
  anonymous tokens are not node types.
- A supertype pattern is a wildcard step with a supertype requirement. The node
  must carry the supertype among hidden wrappers elided during reduction.
  `super/sub` keeps the subtype symbol and adds the requirement.
- A wildcard root with a concrete first child is never tested; the root only
  needs to exist and not be an `ERROR` node.
- A wildcard never matches an `ERROR` node.
- An anchor before a child pattern ignores anonymous siblings, except after an
  unnamed wildcard.

`NewQuery` compiles with a port of C's `ts_query_new` and differs from it on
purpose in these cases:

- A pattern that no tree can match compiles. C refuses it (`Impossible pattern`),
  and so does `NewQueryWithOptions` with `WithStrictPatternValidation()`. The check
  reads the parse tables and takes up to 0.5 seconds for one query.
- A predicate behind the parentheses of its pattern is an error, as in
  `(identifier) @id (#eq? @id "x")`. C takes it for a pattern of its own, so it has
  no effect on the pattern before it.
- A predicate in one branch of an alternation is an error if its capture also
  occurs outside this branch, as in
  `[((a) @x (#eq? @x "1")) ((b) @x (#eq? @x "2"))]`. C applies both predicates to
  either branch, so this query would match nothing.
- An alternation that starts a branch of another one keeps all its branches. In
  `[[(a) (b)] (c)]`, C forgets `(b)`.
- With `SetMaxStartDepth`, a pattern with a wildcard root, such as
  `(_ (number) @n)`, also matches at the deepest node that the limit allows. C does
  not go to the children of that node, so it misses the match.

`TestParityQueryAPI` (`cgo_harness/parity_query_api_test.go`) compares `Query` with
C for every highlight and tags query that gotreesitter ships: 290 queries with 7,160
patterns in 206 languages. The compiled steps, the names and positions, and the answers
of `IsPatternRooted`, `IsPatternNonLocal` and `CaptureQuantifierForID` are equal. So are the matches and the
captures in a sample of each language, for the patterns whose predicates the C binding
evaluates.
`IsPatternGuaranteedAtStep` is false for 23 patterns for which C says true, because
grammar files do not hold the list of primary states that C's analysis reads.

Generated exact queries: `TestParityQueryExactTop50Generated`
(`cgo_harness/parity_query_top50_test.go`; requires `GTS_PARITY_MODE=top50` or
`exhaustive`) builds queries from each top-50 language's smoke sample and
compares captures. Routing public `Query` execution through `internal/query`
aligned contiguous sibling-run match emission, completion ordering, and capture
coverage with the C reference runtime
([#1863](https://github.com/odvcencio/gotreesitter/pull/1863),
[#1934](https://github.com/odvcencio/gotreesitter/pull/1934)).

## Highlight parity

Test: `cgo_harness/parity_highlight_test.go` (`TestParityHighlight`,
`GTS_PARITY_MODE=exhaustive`). Capture-level comparison of every bundled
highlight query.

Count: 206 languages, 206 agree, 0 skipped, 0 tolerance entries. The test skips a
language when the C query compiler rejects its bundled highlight query; C accepts
all of them.

## Supertype map

Test: `cgo_harness/parity_supertype_map_test.go` (`TestParitySupertypeMap`).
Compares `Language.SupertypeSymbols` and `SupertypeChildren` against the C
language supertype tables. `GTS_PARITY_SUPERTYPE_MAP_STRICT=1` fails on any
divergence.

Count: 69 grammars with supertypes, 36 agree, 33 diverge, 0 without a C
reference.

Two root causes are visible in the report:

- Older blob-decoded maps carry shifted symbol numbers from extraction, causing
  a supertype to pick up a stray symbol and omit its last real subtype.
- Some `grammargen` maps record production right-hand sides directly without
  expanding hidden nonterminals to visible members.

Because shipped blobs are pinned by `GrammarBlobSHA256()`, supertype-map
rebuilds ship as scoped grammar blob updates.

## Recovery

Test: `cgo_harness/parity_recovery_board_test.go` (`TestParityRecoveryBoard` and
`TestParityRecoveryBoardRatchetContract`). Each case parses one malformed source
on the C reference oracle and on `gotreesitter` (`internal/ccore`), then
compares the trees node by node (`FirstDivergenceDumpV1`, including `HasError`
on the root and every descendant).

`TestParityRecoveryBoard` enforces the non-weakening CI ratchet
(`parityRecoveryBoardMinAgree = 79`, exceeding the v1.0 release gate floor of
60 of 79 in [v1-design.md](v1-design.md#v10-release-gate), plus 100% `HasError`
agreement and zero skipped cases) in the `parity-cgo` `smoke` shard.
`GTS_PARITY_RECOVERY_STRICT=1` also fails on any divergence.

```sh
cd cgo_harness && go test -v -tags 'cgo treesitter_c_parity' -run '^TestParityRecoveryBoard$|^TestParityRecoveryBoardRatchetContract$' -count=1 .
```

Count: **79 of 79** agree node by node, and **79 of 79** agree on `HasError()`
across all eight board languages:

| Language | Cases | `internal/ccore` agree | `HasError` agree |
| --- | --- | --- | --- |
| `c` | 8 | 8 | 8 |
| `go` | 10 | 10 | 10 |
| `java` | 8 | 8 | 8 |
| `javascript` | 17 | 17 | 17 |
| `json` | 6 | 6 | 6 |
| `python` | 14 | 14 | 14 |
| `rust` | 10 | 10 | 10 |
| `typescript` | 6 | 6 | 6 |
| **Total** | **79** | **79** | **79** |

Key recovery invariants matched by `internal/ccore`:

- An absorbed leaf carries no error bit; only a missing leaf carries leaf error
  cost, while the surrounding `ERROR` node carries the container error state.
- A keyword stays a keyword when the parse state has an action for it or
  reserves it; otherwise the lexer falls back to the word token and lets the
  parser report the error on that token.
- A missing leaf is a relevant child and inherits fields (only extras are
  skipped).
- Accepted versions stay out of stack merges so competing end-of-input recovery
  derivations resolve by error cost and dynamic precedence.
- An `ERROR` node preserves fields attached through hidden children.

## Graduation known differences

Fresh-tree graduation parity has **0** known differences across all 206 bundled
grammars. [`cgo_harness/testdata/graduation_known_differences.txt`](../cgo_harness/testdata/graduation_known_differences.txt)
records 148 owner-approved `c_incremental_vs_fresh` witnesses across 5 grammars
(`dart`: 1, `powershell`: 66, `prolog`: 72, `tablegen`: 2, `twig`: 7) where the
C oracle's own incremental tree differs from its fresh tree and `internal/ccore`
matches C's fresh tree.
