# Migrating from v0.59.0 to v1.0

`v1.0.0-rc.1` retires the legacy Go parser engine, makes the pure-Go parser core
(`internal/ccore`) universal across every grammar and parse entry point, and
trims the root `gotreesitter` package to a small, stable facade over
`internal/engine` and `internal/scanner`.

Most callers that parse, query, highlight, tag, outline, or rewrite code using
the standard public API (`NewParser`, `Parse`, `ParseIncremental`, `NewQuery`,
`NewHighlighter`, `NewTagger`, `NewOutliner`, `grammars.ParseFile`) need no code
changes. Breaking removals target legacy dual-engine route switches,
experimental GLR/forest hooks, internal telemetry fields, legacy scanner hint
interfaces, and deprecated synthetic node constructors.

For long-term `v1.x` compatibility guarantees, see [versioning.md](versioning.md).
For the binary grammar blob contract, see [grammar-format-v1.md](grammar-format-v1.md).

## If the compiler reports a missing name

These are the removed names that we found in use in public code.

| Missing name | What to do |
| --- | --- |
| `ExtractDefinitionSpans`, `ExtractCalls`, `ExtractHeritage`, `ExtractImports`, `NewFactProgram`, `FactAll`, `DefinitionSpan`, `CallRef`, `HeritageRef`, `ImportRef` | Import them from canopy, see [below](#fact-functions-from-canopy). |
| `Parser.SetAdmissionCandidateRoute`, `Language.WantsForest`, `Language.CRecoveryCostCompetitionEnabledByDefault`, `DiagnoseCRecoveryGate` | Delete the line. One parser serves every language, so there is nothing to select. |
| `Parser.ParseForestExperimental` | Call `Parser.Parse`. |
| `DrainArenaPools` | Delete the call. Released trees leave at most 128 MiB for the next parse, and memory that no parse has used for 30 seconds is dropped. |
| `QueryCapture.TextOverride` | Call `capture.Text(source)`, see [section 8](#8-querycapturetextoverride-after-v100-rc4). |
| `NewLeafNode`, `NewParentNode` | Parse a short text, see [the example](#replacing-newleafnode--newparentnode-in-tests). |
| `ParseRuntime.StackDepthLimit` | Delete the line. The limit no longer exists. |
| `ResetParseEnvConfigCacheForTests` | Delete the call. Every parse reads the environment variables again. |
| A table of `Language`, such as `ParseTable` or `LexStates`, and `RepairNoLookaheadLexModes` | See [section 12](#12-the-tables-of-language-after-v100-rc4). |
| `grammars.LookupExternalLexStates` | Load the grammar file with `grammars.LoadLanguage(name, data)`. It attaches the scanner and needs no such table. If your project holds copies of our grammar files, copy them again from the new version: with older copies, every edit parses the whole text. |
| `grammars/runtime.TokenSourceFactory`, `grammars.NewJSONTokenSourceOrEOF` | Call `Parser.Parse`. No built-in language needs a lexer of its own, see [section 9](#9-hand-written-lexers-after-v100-rc4). |

### Fact functions from canopy

The functions that list definitions, calls, imports and heritage are now in the package
`m31labs.dev/canopy/pkg/facts`.

1. Run `go get m31labs.dev/canopy@v0.20.0`. Canopy needs Go 1.26.
2. Write `facts.` instead of `gotreesitter.` before these names:

```go
import "m31labs.dev/canopy/pkg/facts"

// Before
calls := gotreesitter.ExtractCalls(tree)
// After
calls := facts.ExtractCalls(tree)
```

The functions take and return the same as before. Some structs have new fields, so name
the fields when you build one. `tree.EnclosingDefinition(offset)` is now
`facts.EnclosingDefinition(tree, offset)`, and `DeclarationRules`, `SignatureRules` and
`CallArgumentRules` moved from `grammars` to `facts`.

## Summary of runtime changes

- **Universal parser core (`internal/ccore`)**: All **206 of 206** bundled
  grammars, custom `LoadLanguage` and `grammargen` grammars, and ordinary caller
  `TokenSource` streams parse through `internal/ccore`. The legacy parser engine
  and dual-engine routing layer have been removed.
- **Included ranges across all 206 grammars**: Shipped certificates now grant
  **206/206** fresh parse, error recovery, clean incremental reuse, and
  included-range parsing (`Fresh`, `Recover`, `Incr`, `Ranges`), **118/118**
  bound external scanners (`Scanner`), **206/206** error-tree incremental reuse
  (`ErrReuse`), and **11/206** native ambiguity forest parsing (`Forest`).
- **Fail-closed incremental fallback**: `ParseIncremental` reuses unchanged
  subtrees on certified grammars and registered external scanners. When an old
  tree cannot be proven reuse-safe — including uncertified custom or modified
  grammars, unregistered custom external scanners, changed scanner/table
  bindings, caller `TokenSource` streams, explicit `ParseWorkLimits`,
  released or cross-language trees, or mismatched edits — the parser falls back cleanly to
  a fresh parse on `internal/ccore` and sets
  `IncrementalParseProfile.ReuseUnsupported`. `ReuseUnsupportedReason` is
  `configured_work_limits` for explicit work limits and the generic
  `ccore_fresh` for the other cases listed here.
- **Minimal root facade**: The root `gotreesitter` package now consists of 12 Go
  files (9 deterministic facade files generated by `cmd/facadegen` and 3
  test/build-tag files) backed by `internal/engine`, the pure-stdlib
  `internal/scanner` leaf, unified `internal/query`, and `internal/ccore`.
- **Syntax-fact extraction moved to Canopy**: `FactProgram`, `DeclarationRule`,
  `SignatureRule`, `CallArgumentRule`, `ExtractDefinitionSpans`, `ExtractCalls`,
  `ExtractHeritage`, `EnclosingDefinition`, `Tree.EnclosingDefinition`,
  `ExtractImports*`, and `grammars.{DeclarationRules,SignatureRules,CallArgumentRules}`
  moved to `m31labs.dev/canopy/pkg/facts`, see [the steps](#fact-functions-from-canopy).
- **Zero-`*Node`-header consumer fast paths**: `Tagger.TagTree` and
  `Outliner.OutlineTree` traverse parsed `internal/ccore` trees directly
  through `ccore.NodeReader` without interning public `*Node` headers. Trees
  with an offset fall back transparently to the `*Node` path.
- **Preserved public lexer APIs**: `Token`, `TokenSource` and `TokenSourceFactory`
  remain exported and supported.
- **Query capture order (`QueryCursor.NextCapture`)**: On JavaScript `f(x)`
  with the two-pattern query
  `(call_expression function: (identifier) @fn arguments: (arguments (identifier) @arg))`
  and `(identifier) @id`, the old sequence was `id:f fn:f arg:x id:x` and
  the new sequence is `fn:f id:f arg:x id:x`.
  - Captures come in document order across matches, by start byte and
    then pattern index, as C's `ts_query_cursor_next_capture` returns
    them.
  - Predicates are checked on the captures a match holds at the moment
    a capture is returned. A match that fails is dropped, and captures
    of that match already returned stay returned, so `NextCapture` can
    return nothing for a match that `NextMatch` returns. For example, on
    JavaScript `a + b;` with the query
    `((binary_expression left: (_) right: [(identifier) @r (_)]) @x (#not-eq? @x @r))`,
    `NextMatch` returns one match and `NextCapture` returns no capture,
    because `@x` is returned first, before `@r` exists, and the predicate
    needs both. The C bindings do the same.
  - Captures outside the cursor's byte or point range are skipped;
    `NextMatch` is unchanged.
  - One node can be returned more than once: each match that captures
    it returns it, including matches that never finish. Matches that
    split from one match after the node was returned share that return,
    so a node can also come back fewer times than `NextMatch` matches
    hold it.
  - `NextMatch` after `NextCapture` skips the matches that
    `NextCapture` started; this differs from C.
  - With `SetMaxMatches`, each match counts once, on its first capture
    that passes the predicates, even when that capture is disabled or
    removed by a directive. The stream ends at the first capture of the
    match after the limit, so later captures of matches already counted
    are not returned. Under a limit, `NextCapture` and `NextMatch` can
    therefore return different sets.
  - `NextCapture` no longer buffers a match's captures. For a pattern
    without directives, it allocates nothing per capture.
  - To keep the old order, call `NextMatch` and loop over each match's
    captures.
- **Queries compile as in C (after `v1.0.0-rc.4`)**: `NewQuery` accepts the
  queries that tree-sitter accepts, and some forms that only this module knew are
  errors now. See [Adapting queries](#adapting-queries-after-v100-rc4).

## Breaking API removals (v0.59.0 → v1.0.0-rc.1)

The root package removes **628** exported declarations and struct fields
previously tied to the legacy parser engine, internal diagnostics, or syntax-fact
extractors moved to Canopy, along with
three legacy root build tags (`gts_merge_census`, `gts_workcount`, and `perf`).
The authoritative list is checked in at
[`.github/apidiff-accepted-breaks.txt`](../.github/apidiff-accepted-breaks.txt).

### 1. Legacy dual-engine route switches and admission counters

Because `internal/ccore` is now the only parser engine, all admission-routing
switches and fallback counters have been removed:

- `(*Parser).SetAdmissionCandidateRoute`
- `(*Parser).ClearAdmissionCandidateRoute`
- `(*Parser).SetCompactCertificationTelemetry`
- `(*Parser).DiagnosticEnableDropCohortCertificateAdmissionForTest`
- `SetAdmissionCandidateRouteDefault`
- `AdmissionCandidateRouteDefault`
- `AdmissionCandidateCounters`
- `AdmissionCandidateLastFallbackReason`
- `ResetAdmissionCandidateCounters`
- `WithHighlighterAdmissionCandidateRoute`

**Migration**: Delete calls to these functions and options. All grammars parse
on `internal/ccore` by default.

### 2. Experimental forest, GLR tracing, ambiguity profiling, and work limits

- **Forest APIs removed**: `(*Parser).ParseForestExperimental`,
  `(*Tree).UsedForestFastPath`, `LanguageWantsForest`, `Language.WantsForest`,
  `Language.AutomaticForestEnabledByDefault`,
  `Language.AutomaticForestMemoryAllowanceBytes`, `SetGLRForestEnabled`,
  `SetGLRForestRecover`, `(*Parser).ForestCapTieStats`,
  `(*Parser).ForestDeclineInfo`, `ForestCapTieStats`, `ForestCapTieReceipt`, and
  `ParseRuntime.ForestFastPath`.
  - **Migration**: Call `(*Parser).Parse` directly; `internal/ccore` handles GLR
    and ambiguity-forest parsing internally.
- **GLR trace and ambiguity profiling removed/moved**: `(*Parser).SetGLRTrace`,
  `WithParserPoolGLRTrace`, `(*Parser).SetAmbiguityProfile`,
  `WithParserPoolAmbiguityProfile`, `AmbiguityProfile`, `AmbiguityKey`,
  `AmbiguityStat`, and `NewAmbiguityProfile` (moved to `internal/diag` for
  internal diagnostics).
  - **Migration**: Use `(*Parser).SetLogger`, `WithParserPoolLogger`, or
    `(*Parser).SetProgressCallback` for public parse observation.
- **Work limits**: `ParseWorkLimits.StackDepthLimit` was removed.
  - **Migration**: Configure `IterationLimit` and `NodeLimit` on
    `ParseWorkLimits` instead.

### 3. Legacy external-scanner hint and checkpoint interfaces

All optional scanner hint interfaces used by the legacy engine have been
removed:

- `StatelessExternalScanner`
- `CheckpointedExternalScanner`
- `CheckpointlessExternalScannerReuse`
- `IncrementalReuseExternalScanner`
- `ErrorTreeIncrementalReuseExternalScanner`
- `IncrementalPrefixFrontierExternalScanner`
- `ASCIIEquivalenceExternalScanner`
- `FailurePreservingExternalScanner`
- `FailureStateRetainingExternalScanner`
- `ExternalScannerCheckpointIdentity`
- `ExternalScannerCheckpointIdentityProvider`
- `ExternalScannerFullParseRetryPolicy`,
  `ExternalScannerFullParseRetryDefault`,
  `ExternalScannerFullParseRetrySkipRepeat`, and
  `Language.ExternalScannerFullParseRetryPolicy`

**Migration**: Implement the five-method `gotreesitter.ExternalScanner`
interface (`Create`, `Destroy`, `Serialize`, `Deserialize`, `Scan`) directly.
Delete any extra legacy hint methods from custom scanner types. Attach it
through `Language.ExternalScanner`. The core parses with an unregistered
custom scanner, but it does not reuse subtrees: `ParseIncremental` reparses
fresh. `IncrementalParseProfile.ReuseUnsupported` is then true, and
`ReuseUnsupportedReason` is the generic `ccore_fresh`.

### 4. Legacy node constructors, benchmark hooks, and diagnostic/audit APIs

- **Synthetic node constructors**: `NewLeafNode` and `NewParentNode` were
  removed. Parse a real tree with `(*Parser).Parse` instead.
- **Benchmark-only parse hooks**: `ParseNoTreeBenchmarkOnly`,
  `ParseNoResultCompatibilityBenchmarkOnly`, and
  `ParseNoTreeWithExternalCheckpointsBenchmarkOnly` on `*Parser` and
  `*ParserPool` were removed. Use `(*Parser).Parse` or `(*ParserPool).Parse`.
- **Legacy arena, perf, interning, recovery-telemetry, and audit APIs**:
  `ArenaBreakdown`, `(*Tree).ArenaBreakdown`, `ArenaProfile`,
  `ArenaProfileSnapshot`, `EnableArenaBreakdown`, `EnableArenaProfile`,
  `ResetArenaProfile`, `DrainArenaPools`, `PerfCounters`,
  `PerfCountersSnapshot`, `ResetPerfCounters`, `EnableRuntimeAudit`,
  `EnableGLREquivAudit`, `DebugDFA`, `SetInternLeavesObserveEnabled`,
  `SetInternLeavesSubstituteEnabled`, `InternObservationStats`, `InternStatsFor`,
  `SetRawShapeElisionDisabledForDiagnostics`,
  `ResetParseEnvConfigCacheForTests`, `(*Parser).InferredRootSymbol`,
  `(*Parser).DebugCNodeMemoCacheStats`, `(*Parser).DebugCNodeMemoOperationStats`,
  `(*Parser).DebugRecoveryRuntimeStats`, `(*Parser).DebugRecoveryRuntimeAttempts`,
  `(*Tree).RecoveryNodeMemoRuntime`, `EnableRecoveryRuntimeTelemetry`,
  `RecoveryRuntimeStats`, `RecoveryRuntimeAttempts`,
  `RecoveryRuntimeAttemptStats`, `RecoveryNodeMemoRuntime`,
  `RecoveryNodeMemoTier*`, `CRecoveryGateDiagnostics`, `DiagnoseCRecoveryGate`,
  `CertifyCRecoveryCostCompetition`, `CertifyGeneratedCRecoveryCostCompetition`,
  `CRecoverEOFBareRootReceipted*`, `CompactRecoverEOFArtifactReceipt`,
  `CompactRecoveryTerminalAliasRule`, `ConflictPolicy*`, `ReduceChainHint`,
  `ReduceChainTerminal*`, `ResultCompatibility*`, `LegacyMergeAdmission*`,
  `(*Language).CertifyLegacyReductionContinuations`,
  `FullParseAcceptedErrorRetryProfile`, `IncrementalRetryCause*`,
  `UnaryWrapperFlatteningRule`, `MergeEventCensusBuilt`,
  `NormalizationPassRuntime`, `ParseActionTiming`, `ParseReduceTiming`,
  `ParseEquivStateRuntime`, `PendingParent*Stats`, and `ReduceChildPathRuntime`.

### 5. Trimmed fields on `Language`, `ParseRuntime`, and `IncrementalParseProfile`

- **`Language`** drops 41 legacy certification, conflict-policy, forest, retry,
  and result-compatibility fields (such as `ConflictPolicies`,
  `Compact*Certified`, `CRecoveryCostCompetition*`, `FullParse*`,
  `LegacyMergeAdmission`, `LineContinuationEscapeByte`,
  `NativeResultCompatibility`, `NativeUnaryWrapperFlattening`,
  `ReduceChainHints`, `SmallSourceReuse*`, `WantsForest`, `AutomaticForest*`,
  and `ExternalScannerFullParseRetryPolicy`). Standard parse tables, lex tables,
  metadata, supertypes, fields, aliases, and external scanner fields remain
  unchanged.
- **`ParseRuntime`** drops 313 legacy internal timing, GSS, merge, arena,
  equivalence-cache, pending-parent, recovery, and stop-diagnostic fields. The
  surviving public fields are:
  `StopReason`, `IncrementalOldTreeReuseRoute`, `SourceLen`,
  `ExpectedEOFByte`, `RootEndByte`, `Truncated`, `TokenSourceEOFEarly`,
  `TokensConsumed`, `LastTokenEndByte`, `LastTokenSymbol`, `LastTokenWasEOF`,
  `IterationLimit`, `NodeLimit`, `MemoryBudgetBytes`, `MemoryBudgetStopSource`,
  `RuntimeHeapGrowthBytes`, `RuntimeSysGrowthBytes`, `Iterations`,
  `NodesAllocated`, `ArenaBytesAllocated`, `MaxStacksSeen`, `SingleStackTokens`,
  and `MultiStackTokens`.
- **`IncrementalParseProfile`** drops 86 legacy internal timing, GSS, merge, and
  rejection-counter fields. The surviving public fields are:
  `ReparseNanos`, `ReusedSubtrees`, `ReusedBytes`,
  `NewNodesAllocated`, `ReuseUnsupported`, `ReuseUnsupportedReason`,
  `OldTreeReuseRoute`, `MaxStacksSeen`, `StopReason`, `TokensConsumed`,
  `LastTokenEndByte`, `ExpectedEOFByte`, `ArenaBytesAllocated`,
  `SingleStackTokens`, and `MultiStackTokens`.

### 6. Removed root build tags

The root package no longer defines the `gts_merge_census`, `gts_workcount`, or
`perf` build tags. Remove those flags from any build or test commands. Only the
standard `race` build constraint remains on the root package.

### 7. Taproot stopped parses return no tree

`taproot.Parse`, `taproot.ParseFromBlob`, `taproot/walk.ParseWithLanguage`,
and `taproot/walk.ParseFromBlob` reject stopped-early parses instead of
publishing their partial tree. A stopped parse returns a nil root, a nil
Walker, and an error matching `gotreesitter.ErrParseStoppedEarly`.
Other parse failures return the same nil root and Walker with a
non-stopped error; only a completed parse returns a non-nil root and
Walker (with a syntax error when the tree has error/missing nodes).

**Migration**: check for a stopped parse, and any other failure via
`root == nil`, before using the root:

```go
root, walker, err := walk.ParseWithLanguage(lang, src)
if errors.Is(err, gotreesitter.ErrParseStoppedEarly) {
    return err // root and walker are nil; do not use them
}
if root == nil || walker == nil {
    return err // other parse failure: also nil root/walker; do not use them
}
if err != nil {
    // Syntax error on a completed parse: root and walker are non-nil.
}
```

### 8. `QueryCapture.TextOverride` (after `v1.0.0-rc.4`)

The field held the text that a `#strip!` or `#offset!` directive left of a capture.
`capture.Text(source)` returns that text, and the text of the node if no directive
changed it, as before.

### 9. Hand-written lexers (after `v1.0.0-rc.4`)

`grammars` and `grammars/runtime` no longer have the lexers `New<Name>TokenSource` and
`New<Name>TokenSourceOrEOF` for `Authzed`, `C`, `Generic`, `HTML`, `Java`, `Lua` and
`Toml`, nor their types such as `JavaTokenSource`. `NewGoTokenSource` stays.

**Migration**: parse with the grammar's own tables.

```go
// Before
tree, err := parser.ParseWithTokenSource(src, grammars.NewJavaTokenSourceOrEOF(src, lang))
// After
tree, err := parser.Parse(src)
```

The trees are those that `LangEntry.Parse` already returned. `NewCTokenSource` hid
some text that the C grammar does not know, such as `__has_include("x.h")` in an `#if`
line; with the grammar's tables that is an `ERROR` node.

`LangEntry.TokenSourceFactory` is nil for every built-in language. Code that checks it
for nil needs no change.

### 10. One table builder in `grammargen` (after `v1.0.0-rc.4`)

`grammargen` builds tables with its port of the tree-sitter generator, which
`TableBuilder = TableBuilderTreeSitter` used to select. The builder that ran without
that setting is gone. The tables now equal those that `tree-sitter generate` v0.27.1
writes for the same grammar. Grammar files that an earlier version wrote still load and
parse.

**Migration**, if you build grammars with `grammargen`:

1. Delete the lines that set one of these fields of `Grammar`. They tuned the old
   builder: `AllExternalTokensInRecovery`, `BinaryRepeatForParents`, `BinaryRepeatMode`,
   `CCompatibleParseActions`, `ChoiceLiftThreshold`, `CompactParseStates`,
   `DefaultAliasDisplays`, `EffectiveProductionMetadata`, `EnableLRSplitting`,
   `ExactPrefixStates`, `ExplicitLexerEOF`, `ExternalLexerOnly`,
   `ExternalReduceFollowLookaheads`, `FlattenGeneratedRepeatAux`,
   `PreferExpressionOperatorIdentifierReduces`, `PreferParenthesizedCallDoBlockReduces`,
   `PreferPreciseExternalLexStates`, `PreferRemoteCallOperatorReduces`,
   `PreferStabClauseLeftArrowReduces`, `PreserveHiddenChoicePassthrough`,
   `PreserveKeywordIdentifierConflicts`, `PriorityInlinePatterns`,
   `RecoveryLookaheadTokens`, `ReuseRepeatAuxForParents`, `SeparateErrorLexMode`,
   `SuppressEquivalentExternalReduceLookaheads`, `TableBuilder`, `TableBuilderExactEOF`
   and `WantsForest`.
2. Build the grammar. What tree-sitter refuses is now an error:
   - `Unresolved conflict …`: neither precedence nor associativity decides, and the
     grammar does not declare the conflict. The old builder picked one reading without a
     word. Add each list of rules that the error names with `SetConflicts`, or give the
     rules a precedence. A declared conflict keeps every reading, and the parser follows
     them all until one fails.
   - `The rule … matches the empty string`: use the rule as `Optional(Sym(…))` and let
     it match at least one token.
   - `Non-terminal symbol … cannot be used as the word token`: `Word` must name a rule
     that is one token. Put `Token(…)` around it, or name another rule.
   - `Reserved word … must be a token`: the word must occur in the grammar.
3. Write your grammar file and your tests' expected trees again. Look symbols up by name:
   their numbers change.

```go
// Before
g.EnableLRSplitting = true
g.BinaryRepeatMode = true
lang, err := grammargen.GenerateLanguage(g)
// After
g.SetConflicts([]string{"call_expression", "type_expression"})
lang, err := grammargen.GenerateLanguage(g)
```

Also gone or changed:

- `Normalize`, `NormalizedGrammar`, `LRTables` and the types they are made of
  (`Production`, `SymbolInfo`, `SymbolKind`, `Assoc`, `TerminalPattern`, `AliasInfo`,
  `FieldAssign`), `ConflictDiag`, `ConflictKind`, `ExtraChainSyntheticStateBudgetError`,
  `YAMLCoreGrammar`, and the fields `Conflicts`, `SplitCandidates` and `SplitResult` of
  `GenerateReport`. A grammar without an undeclared conflict builds; one with a conflict
  returns an error that describes it.
- `MarkdownGrammar` is the upstream grammar without changes. If you extend it, use the
  upstream names of its rules.
- `Language.LanguageVersion` is always 15. A grammar without supertypes and reserved
  words used to get 14. For a C runtime that takes 14 at most, set it to 14 before you
  call `EmitC`; that works for the same grammars as before.
- `grammar.json` files have no `"gotreesitter": {"wantsForest": …}` entry any more. The
  importer ignores it.
- `cmd/grammargen` no longer has `-lr-split`, `-table-builder`, `doctor -conflicts`, the
  grammar `yaml-core`, and the entries `conflicts`, `glr_conflicts` and
  `conflict_details` of `doctor -format json`.
- The environment variables `GTS_GRAMMARGEN_DISABLE_LEX_MINIMIZE`,
  `GTS_GRAMMARGEN_TRACE_PHASES`, `GOT_DEBUG_SPLIT`, `GOT_DEBUG_LALR`,
  `GOT_DEBUG_LALR_LOOKAHEADS`, `GOT_LALR_LR0_STATE_BUDGET`, `GOT_LALR_LR0_CORE_BUDGET`,
  `GOT_LR_EXTRA_CHAIN_STATE_BUDGET` and `GOT_LR_PRECISE_EXTERNAL_STATE_BUDGET` have no
  effect.

### 11. `Node.Edit` and `NewTree` (after `v1.0.0-rc.4`)

**`Node.Edit`**: delete the call. `Tree.Edit` also moves the nodes that you hold:

```go
fn := tree.RootNode().Child(0)
tree.Edit(edit)
start := fn.StartByte() // after the edit
```

In C you call `ts_node_edit` for each node that you keep. Here such a call after
`Tree.Edit` moved every node of the tree a second time, and the next `ParseIncremental`
then reused nothing. If you called `Node.Edit` without `Tree.Edit`, call `Tree.Edit`
instead.

**`NewTree`** made a tree from a node. With `NewLeafNode` and `NewParentNode` gone, that
could only be a node of a parsed tree. Parse the text instead, or keep the node and its
tree. A tree without a root, for a test, is a released one: `tree.Release()` leaves
`tree.RootNode()` nil.

### 12. The tables of `Language` (after `v1.0.0-rc.4`)

`Language` still has the names, the counts and the scanner of a grammar. Its parse and
lexer tables are private now, as in C, so that a later version can store them in another
way. These fields stay: `Name`, `LanguageVersion`, `Metadata`, `SymbolCount`,
`TokenCount`, `ExternalTokenCount`, `StateCount`, `FieldCount`, `SymbolNames`,
`SymbolMetadata`, `FieldNames`, `SupertypeSymbols`, `ExternalScanner`, `ExternalSymbols`
and `ExternalLexStates`.

**Look for one thing that the compiler cannot find:** code that reads or writes a
`Language` with `encoding/gob` or `encoding/json`. It still compiles and runs without an
error, but the tables are missing. `Parse` fails with a language that was read this way,
and `LoadLanguage` refuses a file that was written this way. Call
`gotreesitter.LoadLanguage(data)` and `gotreesitter.EncodeLanguageBlob(lang)` instead.

`LoadLanguage` reads the files of all earlier versions. Only the Swift files of `v0.16.0`
to `v0.43.1` are larger than its limit when they are unpacked. Copy that file again from
the new version, or set `gotreesitter.MaxDecompressedBlobSize = 320 << 20` before you
load it.

| Before | After |
| --- | --- |
| `gob.NewDecoder(r).Decode(&lang)` | `lang, err := gotreesitter.LoadLanguage(data)` |
| `gob.NewEncoder(w).Encode(lang)` | `data, err := gotreesitter.EncodeLanguageBlob(lang)` |
| `RepairNoLookaheadLexModes(lang)` | Delete the call. `LoadLanguage` marks the states that need it. The call marked more of them, and correct files of Haskell, Swift, reStructuredText, Org, PureScript and Norg then had errors that they do not have in C. |
| `InferGeneratedRepeatAuxMetadata(lang)` | Delete the call. Nothing needs it. |
| `UnwrapLanguageBlobVersionHeader(data)` | `LoadLanguage(data)`, then `lang.BlobInfo()` |
| `ReadAllGzipWithSizeHint`, `Wrap…` and `Unwrap…` of the version header and the envelope, `EncodeLargeStateGotosTrailer`, `DecodeLargeStateGotosTrailer` | `LoadLanguage` and `EncodeLanguageBlob` read and write the whole file. |
| the sum of the table sizes | `lang.Size()` |
| `len(lang.LexStates) > 0` | Delete the check. Every built-in language has its lexer tables, and `Parse` returns an error for a language without them. |
| a copy of a language with another scanner | Load the file again, for example with `data := grammars.BlobByName("python")`, and set `ExternalScanner`. |
| a `Language` with tables of your own | Write the grammar with `grammargen` and call `GenerateLanguage`. |
| `NewLexer(lang.LexStates, source)` | Parse the text and read the leaves of the tree. |

The types `Lexer`, `LexState`, `LexMode`, `LexTransition`, `ParseAction`,
`ParseActionEntry`, `ParseActionType`, `FieldMapEntry` and `ProductionSignature` are gone
too.

`EncodeLanguageBlob`, `grammargen` and `ts2go` write grammar files in the format that the
built-in grammars have had since `v1.0.0-rc.3`. The files are about half as large and
load faster. Versions before `v1.0.0-rc.3` cannot read them.

### 13. Stop reasons and duplicate names (after `v1.0.0-rc.4`)

These names had no effect any more, or were a second spelling of another one:

| Before | After |
| --- | --- |
| `tree.RetryStopReason()`, `ParseRuntime.RetryStopReason` | Delete the check. It has returned `none` for every tree since `v1.0.0-rc.1`. When a timeout or a cancellation ends a parse, `tree.ParseStopReason()` says so. |
| `ParseStopNoStacksAlive`, `ParseStopStackDepthLimit`, `ParseStopReuseBudget`, `ParseStopInvariantViolation` | Delete the case. No parse has ended for these reasons since `v1.0.0-rc.1`. |
| `SymbolMetadata.GeneratedRepeatAux` | Nothing replaces it. The names of these symbols end in `_repeat` and a number. |
| `grammargen.JSGrammar`, `JSXGrammar` and `JavascriptGrammar` | `grammargen.JavaScriptGrammar` |
| `grammargen.TSGrammar` and `TypescriptGrammar` | `grammargen.TypeScriptGrammar` |
| `grammargen.TsxGrammar` | `grammargen.TSXGrammar` |

`QueryCursor.SetByteRange` and `SetPointRange` now return a `bool`. It is false, as in C,
when the end of the range lies before its start; the cursor then keeps the range it had.
Your calls stay as they are. Only an interface of yours that lists one of these methods
needs the new result.

## Before and after examples

### Adapting queries (after `v1.0.0-rc.4`)

A query that works in tree-sitter needs no change. `NewQuery` returns an error for
these forms, which it used to accept. The error names the line and the column.

| Before | After |
| --- | --- |
| `(identifier) @id (#eq? @id "x")` | `((identifier) @id (#eq? @id "x"))` |
| `((identifier) @id (#count? @id > 2))` | `((identifier) @id (#count? @id ">" 2))` |
| `(variable_declarator name: identifier @n)` | `(variable_declarator name: (identifier) @n)` |
| `[. (identifier) . (number)]` | `[(identifier) (number)]` |
| `(identifier) @a/b` | `(identifier) @a.b` |
| a token that the grammar does not have, such as `"no_such_token"` | leave it out |

An alternation cannot test the same capture in two of its branches. Tree-sitter
applies each predicate of an alternation to the whole pattern, so the first query
below would find nothing there. Write a pattern for each branch, or give each branch
a capture name of its own:

```scheme
; Before
[((identifier) @x (#eq? @x "a")) ((number) @x (#eq? @x "1"))]
; After
((identifier) @x (#eq? @x "a"))
((number) @x (#eq? @x "1"))
```

These results changed:

- `#has-ancestor?`, `#has-parent?`, their `#not-` forms and `#is-exported?` pass if
  the match has no node for the capture, as the text predicates did already. Only
  `#count?` can fail there, because it counts zero nodes.
- In `[(identifier) @inner] @outer`, `@inner` now comes before `@outer`.
- `Query.IsPatternRooted` and `IsPatternNonLocal` answer as C does.
  `IsPatternGuaranteedAtStep` does too, and takes a byte offset in the query instead
  of a pattern and a step.
- `NewQuery` returns an error if the language is nil.

`Pattern`, `QueryStep` and `Query.StepIsDefinite` are gone. So are
`ValidateQueryPatterns`, `PatternIssue`, `PatternIssueKind` and
`PatternIssueImpossibleChild`: to find patterns that can never match, compile with
`NewQueryWithOptions(source, lang, WithStrictPatternValidation())`, which reports the
first one as an error.

### Removing route switches and forest opt-ins

```go
// Before (v0.59.0)
p := gotreesitter.NewParser(lang)
p.SetAdmissionCandidateRoute(true)
tree, ok := p.ParseForestExperimental(src)
if !ok {
    tree, err = p.Parse(src)
}

// After (v1.0)
p := gotreesitter.NewParser(lang)
tree, err := p.Parse(src)
```

### Replacing GLR tracing with `SetLogger` or `SetProgressCallback`

```go
// Before (v0.59.0)
p := gotreesitter.NewParser(lang)
p.SetGLRTrace(true)
prof := gotreesitter.NewAmbiguityProfile()
p.SetAmbiguityProfile(prof)

// After (v1.0)
p := gotreesitter.NewParser(lang)
p.SetLogger(func(kind gotreesitter.ParserLogType, msg string) {
    log.Printf("[%v] %s", kind, msg)
})
p.SetProgressCallback(func(state gotreesitter.ParseState) bool {
    return false // return true to cancel the parse with ParseStopCancelled
})
```

### Updating `ParseWorkLimits`

```go
// Before (v0.59.0)
p.SetParseWorkLimits(gotreesitter.ParseWorkLimits{
    IterationLimit:  200_000,
    StackDepthLimit: 8_192,
    NodeLimit:       1_000_000,
})

// After (v1.0)
p.SetParseWorkLimits(gotreesitter.ParseWorkLimits{
    IterationLimit: 200_000,
    NodeLimit:      1_000_000,
})
```

### Symbols, parse states and the match limit (after `v1.0.0-rc.4`)

Functions with the name of a C function now give the answers of that function. Two of them
keep their name and return something else, `Node.Symbol` and `Node.ParseState`:

| Before | Now |
| --- | --- |
| `node.ParseState()`, the state after the node | `node.NextParseState()` |
| `node.PreGotoState()`, the state before the node | `node.ParseState()` |
| 0 if the tree holds no state for the node | 65535, as in C. State 0 is a state of the grammar. |
| `node.Symbol()`, to tell rules apart that make the same type of node | `node.GrammarSymbol()`, which leaves aliases out too |
| `lang.PublicSymbol(node.Symbol())`, `lang.PublicSymbolForNamedness(node.Symbol(), node.IsNamed())` | `node.Symbol()` |
| `lang.QuerySymbolByName(name)` | `lang.SymbolForName(name, true)` |
| `cursor.SetMatchLimit(n)` | `cursor.SetMaxMatches(n)` |

**`Node.Symbol`** is the same for all named nodes of one type. Many grammars have several
symbols for a type, and a node had any of them, so a comparison like this one missed nodes.
In tree-sitter's own `parser.c` it found none of the 606 calls:

```go
call, _ := lang.SymbolForName("call_expression", true)
if node.Symbol() == call {
```

**`Language.SymbolByName`** looks for a named node type first, then for a token, and only
then for a hidden rule. `lang.SymbolByName("lambda")` for Python used to return the keyword
and now returns the expression. The symbol for the end of the file is 0 in every grammar;
do not look it up by its name, `end`, because some languages have a keyword `end`.

**`QueryCursor.SetMaxMatches`** has a new name because C's
`ts_query_cursor_set_match_limit` does something else: it limits the matches in progress and
drops the earliest one when there are more. With a limit of 3, the query `(number) @n` finds
all ten numbers of a JSON list in C, and it found three here. If you port a program that
calls the function of C, drop the call: a `QueryCursor` has no such limit, and
`SetMatchWorkBudget` bounds its work.

### Simplifying a custom `ExternalScanner`

```go
// Before (v0.59.0)
type myScanner struct{}
func (myScanner) ExternalScannerIsStateless() bool { return true }
func (myScanner) SupportsIncrementalReuse() bool   { return true }
// ... plus Create, Destroy, Serialize, Deserialize, Scan

// After (v1.0) — implement gotreesitter.ExternalScanner directly
type myScanner struct{}
func (myScanner) Create() any                              { return nil }
func (myScanner) Destroy(payload any)                      {}
func (myScanner) Serialize(payload any, buf []byte) int    { return 0 }
func (myScanner) Deserialize(payload any, buf []byte)      {}
func (myScanner) Scan(payload any, l *gotreesitter.ExternalLexer, valid []bool) bool {
    return false // no token here; set l.SetResultSymbol(...) and return true to emit one
}
```

### Replacing `NewLeafNode` / `NewParentNode` in tests

```go
// Before (v0.59.0)
leaf := gotreesitter.NewLeafNode(sym, true, 0, 3, startPt, endPt)
root := gotreesitter.NewParentNode(rootSym, true, []*gotreesitter.Node{leaf}, nil, 0)
tree := gotreesitter.NewTree(root, src, lang)

// After (v1.0) — parse a real tree for the target language
tree, err := gotreesitter.NewParser(lang).Parse(src)
if err != nil {
    t.Fatal(err)
}
defer tree.Release()
```

### Checking incremental reuse with the trimmed profile

```go
// After (v1.0)
newTree, prof, err := p.ParseIncrementalProfiled(nextSrc, oldTree)
if err != nil {
    return err
}
defer newTree.Release()
if prof.ReuseUnsupported {
    log.Printf("reparsed fresh: %s", prof.ReuseUnsupportedReason)
} else {
    log.Printf("reused %d subtrees (%d bytes)", prof.ReusedSubtrees, prof.ReusedBytes)
}
```

### Replacing the combined parse methods (after `v1.0.0-rc.4`)

Methods that combined several options in their name are gone. `ParseWith` and
`ParseWithStrict` take the same options one by one, on a `Parser` and on a
`ParserPool`.

```go
// Before
tree, err = p.ParseIncrementalStrict(src, old)
tree, err = p.ParseIncrementalWithTokenSourceStrict(src, old, tokens)
tree, profile, err = p.ParseIncrementalWithTokenSourceProfiled(src, old, tokens)

// After
result, err = p.ParseWithStrict(src, gotreesitter.WithOldTree(old))
result, err = p.ParseWithStrict(src, gotreesitter.WithOldTree(old), gotreesitter.WithTokenSource(tokens))
result, err = p.ParseWith(src, gotreesitter.WithOldTree(old), gotreesitter.WithTokenSource(tokens),
    gotreesitter.WithProfiling())
// The tree is result.Tree and the profile is result.Profile.
```

If you passed a `TokenSourceFactory` with an old tree, call the factory yourself and
pass what it returns to `WithTokenSource`.

The methods whose names contain `UTF16Bytes` are gone from `Parser`, `ParserPool`,
`InjectionParser`, `Highlighter` and `Tagger`, and so are `SetIncludedUTF16ByteRanges`
and `IncludedRangesForUTF16Bytes`. Decode the bytes, then call the method for UTF-16
units:

```go
// Before
tree, err := p.ParseUTF16Bytes(data, gotreesitter.UTF16LittleEndian)

// After
units, err := gotreesitter.DecodeUTF16Bytes(data, gotreesitter.UTF16LittleEndian)
if err != nil {
    return err
}
tree, err := p.ParseUTF16(units)
```

UTF-16 text with a `TokenSourceFactory` has no replacement. Convert the text to UTF-8
and call `ParseWithTokenSourceFactory`.

## Custom grammar blobs

If your project embeds grammar blobs that an earlier version of `grammargen` or
`ts2go` wrote, generate them again with the new version and run your corpus checks
again. Your old blobs still load with `LoadLanguage`. The new ones have a smaller
format, which versions before `v1.0.0-rc.3` cannot read; see
[grammar-format-v1.md](grammar-format-v1.md) for the specification.

A blob that `grammargen` made before `v0.58.0` can hold two tokens for one word, such as
`on`. The `v1.0` runtime takes one of them for a word, as C does, and a rule that needs
the other one then ends in an `ERROR`. If a text that used to parse has errors now,
generate the blob again.
