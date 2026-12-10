# Serve protocol v1

Start a persistent worker with `gotreesitter serve` (or
`gotreesitter serve -protocol-version 1`).

The worker reads one JSON request per line (NDJSON) from `stdin` and writes one
compact JSON response per line to `stdout`. Grammars, parsers, compiled queries,
highlighters, taggers, and outliners are lazily initialized and cached for the
lifetime of the process.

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
  lifecycle keyed by `id`. `edit` computes a minimal byte edit and incrementally
  reparses the retained tree. If the reparse fails, `edit` releases the tree and
  removes the document `id`, so a later request on that `id` fails with
  `document_not_found` and the client must `open` it again.
  `query_document` queries the retained tree without reparsing.
- `shutdown` — releases all retained trees, replies `{"shutdown": true}`, and
  exits `0`. Closing `stdin` (EOF) also exits `0`.
