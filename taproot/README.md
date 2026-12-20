# taproot

Package `taproot` is the front-end harness for `grammargen`-backed DSLs,
combining grammar caching, parsing, and CST navigation via `Walker`.

- Import **`taproot/walk`** when embedding a pre-generated `.bin` blob so your
  binary does not link `grammargen` or the 206-grammar registry.
- Import **`taproot`** when you also want the `grammargen` DSL build-from-source
  fallback when no blob is present.
- Import **`taproot/diag`** for syntax-error diagnostic formatting.

Stopped-early parses return `(nil, nil, err)` matching
`gotreesitter.ErrParseStoppedEarly`; check with `errors.Is` and check
`root == nil || walker == nil` before calling methods on `walker`. See
[docs/api-guide.md](../docs/api-guide.md#taproot-dsl-harness) and
[docs/v1-migration.md](../docs/v1-migration.md#7-taproot-stopped-parses-return-no-tree).
