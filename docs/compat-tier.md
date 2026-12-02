# Result-compatibility tier (retired in v1.0)

> **Status: Retired and removed.** The legacy post-parse result-compatibility
> tier (`parser_result_*.go`, `internal/compat/result_compat_ownership_v1.json`,
> and `parser_result_test/`) was deleted in
> [#1929](https://github.com/odvcencio/gotreesitter/pull/1929) when the legacy
> Go parser engine was removed and `internal/ccore` became universal across all
> 206 bundled grammars.

## Historical context

Before `v1.0.0-rc.1`, the legacy Go GLR parser used bounded post-parse rewrite
passes (`parser_result_<language>*.go`) governed by an ownership registry at
`internal/compat/result_compat_ownership_v1.json` to reconcile tree selection,
error recovery, aliasing, and trivia attachment with the C reference oracle.

That entire layer is now gone:

- All **206 of 206** bundled grammars parse universally through
  `internal/ccore` without post-parse language-specific rewrite passes.
- `cmd/v1guard` enforces **0** language-name comparisons in engine files (D6 in
  [v1-design.md](v1-design.md#rules)), with an empty
  [`cmd/v1guard/language_allowlist.txt`](../cmd/v1guard/language_allowlist.txt).
- Legacy result-compatibility API symbols (`ResultCompatibility*`,
  `Language.NativeResultCompatibility`, `Language.NativeUnaryWrapperFlattening`,
  `UnaryWrapperFlatteningRule`, `NormalizationPassRuntime`, and
  `ParseNoResultCompatibilityBenchmarkOnly`) were removed in `v1.0.0-rc.1`; see
  [v1-migration.md](v1-migration.md).

Do not reintroduce language-keyed post-parse rewrites in `internal/ccore` or
`internal/engine`. Any grammar-level difference must be solved through a generic
engine mechanism in `internal/ccore`, a grammar/table fix in `grammargen` /
`ts2go`, or an external scanner fix in `grammars/runtime/`.

See [architecture.md](architecture.md), [repository-map.md](repository-map.md),
and [c-parity-boards.md](c-parity-boards.md) for the current runtime structure
and parity suites.
