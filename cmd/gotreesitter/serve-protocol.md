# Serve protocol v1

Start a persistent worker with `gotreesitter serve` (or
`gotreesitter serve -protocol-version 1`). `serve` is in v1.0.0-rc.3 and
newer. `@latest` installs v0.59.0, which lacks it, so name the version:
`go install github.com/odvcencio/gotreesitter/cmd/gotreesitter@v1.0.0-rc.4`.

The worker reads one JSON request per line (NDJSON) from `stdin` and writes one
compact JSON response per line to `stdout`. Grammars, parsers, highlighters,
taggers, and outliners are created on first use and kept for the life of the
process. Compiled queries are cached per language, up to 256; when the cache
is full, it is cleared.

## Envelopes

Request:

```json
{"id": 1, "method": "query", "params": {"language": "go", "query": "(identifier) @x", "source": "package p\n"}}
```

- `id` is an optional arbitrary JSON value echoed back in the response.
- `method` selects the operation.
- `params` is an optional JSON object.

Success response:

```json
{"id": 1, "ok": true, "result": {...}}
```

Error response:

```json
{"id": 1, "ok": false, "error": {"code": "unknown_language", "message": "unknown language \"foo\""}}
```

Per-request errors do not terminate the worker. Standard error codes:
`invalid_request`, `unknown_language`, `invalid_blob`, `invalid_query`,
`parse_stopped_early`, `no_highlight_query`, `no_tags_query`,
`document_not_found`, `internal_error`.

A line that is not valid JSON gets an `invalid_request` error with no `id`.
Blank lines are ignored. A request on the last line without a trailing
newline is still answered.

## Methods

- `ping` — returns `{"protocol_version": 1}`.
- `languages` — returns built-in and loaded custom languages with extensions and
  highlight/tags availability.
- `load_blob` — registers a compiled `.bin` grammar blob under `name` using
  either `path` or `blob_base64` (plus optional `highlight_query` and
  `tags_query`).
- `parse` — parses `source` using `language` (or filename in `file`); set
  `include_tree: true` (optional `max_nodes`, default `20000`) to include the
  structured CST alongside `sexp` and `has_error`.
- `query` — runs `query` against a single `source` (`{"matches": [...]}`) or a
  batch of `sources` (`{"results": [...]}`).
- `highlight` — returns `{"ranges": [...]}`.
- `tags` — returns `{"tags": [...]}`.
- `outline` — returns `{"symbols": [...], "report": ...}`.
- `grep` — runs structural pattern matching (`pattern`, `source`), or structural
  rewrite when `replacement` is provided.
- `open` / `edit` / `query_document` / `close` — stateful incremental document
  lifecycle keyed by the string `params.id` (not the envelope `id`). Example:
  `{"id": 9, "method": "open", "params": {"id": "main.go", "language": "go", "source": "package main\n"}}`.
  `edit` computes a minimal byte edit and incrementally
  reparses the retained tree. If the reparse fails, `edit` releases the tree and
  removes the document `id`, so a later request on that `id` fails with
  `document_not_found` and the client must `open` it again.
  `query_document` queries the retained tree without reparsing.
- `shutdown` — releases all retained trees, replies `{"shutdown": true}`, and
  exits `0`. Closing `stdin` (EOF) also exits `0`.

## Results

Most methods use snake_case keys. Their `start`/`end` values are 1-based
`line:column` strings.

`highlight`, `tags`, and `outline` entries use Go field names (PascalCase).
In `tags` and `outline`, `Range` and `NameRange` have keys `StartByte`,
`EndByte`, `StartPoint`, and `EndPoint`; the points have zero-based `Row`
and `Column`. `highlight` ranges have byte offsets only, with no points.

Empty results: `query` and `query_document` return `"matches": null` when
nothing matches, and each entry of a `query` `"results"` list is `null` for
a document with no matches. `highlight` returns `"ranges": null` when empty.
`grep` match returns `"matches": []` when nothing matches.

| Method | Result |
| --- | --- |
| `ping` | `{"protocol_version": 1}` |
| `parse` | `{"language": ..., "has_error": ..., "sexp": ...}`, plus `"tree"` only when `include_tree: true`. Tree nodes use `type`, `named`, `start`, `end` (1-based `line:column`), `start_byte`, and `end_byte`, with `field`, `missing`, `error`, `truncated`, and `children` omitted when not set |
| `query` (`source`) | `{"matches": [{"pattern": ..., "captures": [{"name": ..., "type": ..., "start": ..., "end": ..., "start_byte": ..., "end_byte": ..., "text": ...}]}]}` |
| `query` (`sources`) | `{"results": [[...], ...]}`, with one entry per source. When both `source` and `sources` are sent, `sources` wins |
| `highlight` | `{"ranges": [{"StartByte": ..., "EndByte": ..., "Capture": ..., "PatternIndex": ...}]}` |
| `tags` | `{"tags": [{"Kind": ..., "Name": ..., "Range": {...}, "NameRange": {...}}]}` |
| `outline` | `{"symbols": [{"Kind": ..., "Name": ..., "NodeType": ..., "Range": {...}, "NameRange": {...}, "Owner": ..., "Children": [...] or null}], "report": {...}}`. Leaf symbols have `"Children": null`. `report` uses Go field names: `Symbols`, `OmittedNoName`, `OmittedDuplicate`, `OmittedNameConflict`, `OmittedConflict`, `OmittedOverlap`, `OmittedInvalidNameRange`, `OmittedMultipleDefinitions`, `OwnerRuleMisses`, `DeclineReason`, `Truncated`, `TreeHasError` |
| `load_blob` | `{"name": ..., "symbol_count": ...}` |
| `languages` | `{"languages": [{"name": ..., "extensions": [...] (omitted when empty), "has_highlight": ..., "has_tags": ..., "custom": true (only for loaded blobs)}]}` |
| `grep` (match) | `{"matches": [{"start": ..., "end": ..., "start_byte": ..., "end_byte": ..., "text": ...}]}` |
| `grep` (rewrite) | `{"output": ..., "edits": <number of edits>, "diagnostics": [...message strings]}` |
| `open`, `edit` | `{"id": ..., "language": ..., "version": ..., "has_error": ..., "sexp": ...}` |
| `query_document` | `{"id": ..., "version": ..., "matches": [...]}` |
| `close` | `{"id": ..., "closed": ...}`. Closing an unknown id returns `"closed": false`, not `document_not_found` |
| `shutdown` | `{"shutdown": true}` |
