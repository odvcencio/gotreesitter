# Versioning and Compatibility Policy

`gotreesitter` follows [Semantic Versioning 2.0.0](https://semver.org/spec/v2.0.0.html)
and Go module compatibility rules starting at `v1.0.0`.

This policy separates three versioning axes that evolve at different speeds:

1. **Go module API** (`vMAJOR.MINOR.PATCH` tags on `github.com/odvcencio/gotreesitter`)
2. **Bundled grammar tables and queries** (content identity via `Language.GrammarBlobSHA256()`)
3. **Grammar binary wire format** (schema and runtime compatibility versions in
   [grammar-format-v1.md](grammar-format-v1.md))

## Go module compatibility (`v1.x.y`)

### Covered packages

The `v1` Go API compatibility guarantee covers the exported symbols, types,
method signatures, and documented behavioral contracts of:

- `github.com/odvcencio/gotreesitter` (the root runtime package)
- `github.com/odvcencio/gotreesitter/grammars` and standalone
  `github.com/odvcencio/gotreesitter/grammars/<name>` packages
- `github.com/odvcencio/gotreesitter/grammargen` and `grammargen/grammarjs`
- `github.com/odvcencio/gotreesitter/taproot`, `taproot/walk`, and `taproot/diag`
- `github.com/odvcencio/gotreesitter/overlay`
- `github.com/odvcencio/gotreesitter/grep`

`wasm/runtime` (`//go:build js && wasm`) is a `package main` WebAssembly
command rather than an importable Go library package; its public surface is the
JavaScript/WASM runtime API exposed on `globalThis.gotreesitter` (`parse`,
`query`, `highlight`, `loadBlob`, `open`, `update`, `close`, `queryDocument`,
`highlightDocument`). `wasm/grammargen` is also a `package main` WebAssembly
command, not a library package.

The following paths are **not** part of the Go library API compatibility
contract:

- Anything under `internal/` (Go enforces this at compile time)
- Test and parity harnesses (`roottest/`, `cgo_harness/`, `corpuscheck/`)
- Maintainer automation commands under `cmd/` (such as `cmd/v1guard`,
  `cmd/v1layout`, `cmd/citestplan`, `cmd/ccorecert`, `cmd/facadegen`,
  `cmd/grammardashboard`, `cmd/releasegate`, `cmd/benchgate`, and
  `cmd/parity_report`). User-facing CLI flags on `cmd/gotreesitter`,
  `cmd/grammargen`, `cmd/ts2go`, and `cmd/tsquery` are kept
  backward-compatible within `v1.x` unless an explicit deprecation note says
  otherwise.

### Version increments

- **Patch releases (`v1.x.y`)**: Bug fixes, correctness and recovery fixes,
  scanner fixes, performance improvements, and documentation updates. No
  breaking Go API changes.
- **Minor releases (`v1.x.0`)**: Backward-compatible API additions, new bundled
  grammars, query/grammar table refreshes, and new runtime capabilities. No
  breaking Go API changes.
- **Major releases (`v2.0.0+`)**: Incompatible changes to exported Go APIs,
  published under a new Go module path suffix (`/v2`) per Go module versioning.
- **Release candidates (`v1.0.0-rc.N`)**: Prerelease builds that stabilize the
  `v1.0.0` contract. Any breaking adjustments between `-rc.N` tags are called
  out in [`CHANGELOG.md`](../CHANGELOG.md) and [v1-migration.md](v1-migration.md).
  Once `v1.0.0` is tagged, the `v1` public API is frozen for all `v1.x`
  releases.

### Deprecations

Exported APIs that are superseded during `v1.x` receive a standard Go
`// Deprecated: ...` doc comment naming the replacement. Deprecated symbols
remain compiling and functional throughout the `v1.x` series and are only
removed in a future major version (`v2.0.0`).

### Runtime dependencies and Go toolchain support

- **Zero third-party runtime dependencies**: The root runtime package
  (`gotreesitter`), `grammars`, `grammargen`, `overlay`, `grep`, `taproot`, and
  all runtime `internal/*` packages import only the Go standard library.
  (Third-party entries in
  `go.mod` are used only by commands under `cmd/`: `golang.org/x/sync` by
  `cmd/ts2go`, and `gopkg.in/yaml.v3` by `cmd/citestplan`, `cmd/gen_linguist`,
  and `cmd/releasegate` tests.)
- **Go version**: `go.mod` currently specifies `go 1.22.0`. Bumping the minimum
  supported Go version occurs only in a minor (`v1.x.0`) release when required
  by toolchain or standard-library features, and is recorded in `CHANGELOG.md`.

## Grammar and query update policy

Go API compatibility and concrete syntax tree (CST) output are distinct:

- **Grammar table updates**: Bundled grammars under `grammars/grammar_blobs/`
  follow upstream language grammars and in-repo `grammargen` definitions (see
  [grammar-ownership.md](grammar-ownership.md) and
  [grammar-dashboard.md](grammar-dashboard.md)). Updating a grammar, fixing a
  parser or recovery defect, or updating an external scanner can change produced
  CST node types, field assignments, error recovery shapes, or scanner
  checkpoint bytes in a minor or patch release without incrementing the Go
  module major version.
- **Bundled query updates**: Highlight, tags, and injection queries shipped in
  `grammars` track upstream conventions and bug fixes and may refine capture
  names or patterns in minor releases. Significant grammar or query changes are
  called out in `CHANGELOG.md` under **Upgrade notes**.
- **Pinning exact grammar behavior**: Consumers that require byte-identical
  grammar tables across upgrades should:
  1. Pin the `github.com/odvcencio/gotreesitter` version in `go.mod`, or
  2. Record `Language.GrammarBlobSHA256()` alongside their certification checks
     and verify it after dependency upgrades, or
  3. Embed a specific grammar blob and load it directly with
     `gotreesitter.LoadLanguage` or `grammars.LoadLanguage`.

## Independent grammar-blob format versioning

The binary grammar-blob wire format is versioned independently of
`gotreesitter` module releases (see [grammar-format-v1.md](grammar-format-v1.md)):

- **Header schema version (`SchemaVersion`)**: Versions the framing layout of
  the outer `GTSVER1\0` header (currently `1`).
- **Blob runtime version (`BlobRuntimeVersion`)**: Versions the runtime reader
  contract required to decode a blob faithfully (currently `2`). It increments
  only when an older runtime would silently misinterpret a newly encoded
  feature.
- **Grammar ABI (`LanguageVersion`)**: Tracks the upstream tree-sitter parse
  table ABI (`MinCompatibleLanguageVersion = 13` through
  `RuntimeLanguageVersion = 15`).

Compatibility rules across `v1.x`:

- Every `v1.x` runtime writes GTSV3 blobs (`GTSV3\x00\x00\x01`). It reads these and
  the gob blobs that `v0.x` and the release candidates up to `v1.0.0-rc.4` wrote, with
  or without a version header, if their `MinRuntimeVersion` is at or below the
  runtime's `BlobRuntimeVersion`.
- Pre-GTSV3 runtimes fail closed on `GTSV3\x00\x00\x01` payloads (their magic
  bytes intentionally differ from gzip and `GTSBLOB\0`).
- Any blob whose `MinRuntimeVersion` exceeds the runtime's `BlobRuntimeVersion`,
  or whose `SchemaVersion`, GTSV3 format version, or envelope flags are unknown,
  fails closed at `LoadLanguage` with an explicit error rather than silently
  misparsing.

## Related documentation

- [v1-migration.md](v1-migration.md) — Upgrade guide from `v0.59.0` to `v1.0`
- [grammar-format-v1.md](grammar-format-v1.md) — Binary grammar-blob wire format
  and compatibility specification
- [releasing.md](releasing.md) — Release checklist and publication gates
- [CHANGELOG.md](../CHANGELOG.md) — Versioned release notes and upgrade notes
