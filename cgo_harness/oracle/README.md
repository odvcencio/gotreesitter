# Locked C oracle sources

The separate cgo harness replaces `github.com/tree-sitter/go-tree-sitter`
with `internal/coracle`. The production Go binding sources come from the
commit in `COracleBindingCommit`, without resolving the vanished release tag.
The C runtime sources and headers come independently from the commit in
`COracleRuntimeCommit`. Grammar sources still come from `grammars/languages.lock`.
The root module has no dependency on this module or on cgo.

Run `GOWORK=off python3 cgo_harness/oracle/refresh_sources.py` from the
repository root to reproduce the sources from those commits. The script
fetches each commit, verifies its full hash, copies production binding and
runtime inputs, and applies `binding_compat.patch`, `subtree_counters.patch`
and `query_steps.patch`. The local module excludes
upstream test grammar dependencies. `upstream.json` records the upstream
runtime tree object IDs, every compiled source hash, and the binding patch
hash and the hash of each runtime patch. `--verify` checks the local sources
without fetching anything.
`TestCOracleVendoredSources` checks the same bytes against the manifest
embedded in the compiled binding. `COracleIdentity` rejects a manifest whose
pins differ from the harness contract and reports its SHA-256.

The binding patch keeps parser timeouts and cancellation through upstream
progress callbacks, which replace the removed C API functions. It also
releases synchronous callback and logger handles, checks the result of
assigning a language, and uses the supported language ABI accessor.
It adds `SetContainingByteRange` and `SetContainingPointRange`, which the
binding does not have, for the runtime's `ts_query_cursor_set_containing_*`.
The unused deprecated query timeout methods are omitted; queries retain
their explicit progress callback API. The vendored C runtime changes only by
two patches. `subtree_counters.patch` adds counters
for the subtrees that a parse creates (heap leaves, `ts_subtree_new_node`,
`ts_subtree_clone`, and the comparison trees of `ts_parser__select_children`).
They are compiled in only under the define `GTS_SUBTREE_COUNTERS`, which the
Go build tag `gts_subtree_counters` sets (`subtree_counters.go`). Without the
tag every counter site is an empty statement and the runtime behaves as the
pinned one. The graduation gate builds its harness with the tag (item 6).
`query_steps.patch` appends two read-only functions to the end of
`src/query.c` and adds `query_steps.go`: `gts_query_table_size` and
`gts_query_table_row` return the rows of a compiled query's tables (steps
with their flags, pattern map, patterns, step offsets, negated fields and
repeat symbols), which the public API does not expose. No existing function
changes, so every `query.c` line number from the pinned commit still holds.
`TestQueryCorpus` reads the tables for the L1 and L2 records of
`internal/query/testdata/cases.jsonl`.
`LICENSE` preserves the binding
notice, and `RUNTIME_LICENSE` preserves the upstream runtime notice.
