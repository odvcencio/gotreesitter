# Batch query protocol v1

Start `gotreesitter query -batch -batch-version 1 -l <language> -q <query>`,
or pass `-blob <file.bin>` instead of `-l` to use a compiled grammar blob.
Use `-f <query-file>` to read the query from a file. The language and query
apply to every document in the process. `-batch` defaults to version 1.
Batch mode is not in any release yet (first planned: v1.0.0-rc.3). Build
the CLI from `main`.

## Requests

Send each UTF-8 source document as a JSON string on stdin, followed by a
newline. Encode newlines inside the document as JSON escapes. The final
request can end at EOF. An empty input stream contains zero documents, and
the JSON string `""` contains one empty document.

## Results

The executable writes one compact JSON value and a newline for each
completed document, in input order. Each value uses the `query -json`
result format. A document with zero matches returns `null`.

- A match has a zero-based `pattern` index and a `captures` array.
  `captures` is `null` when the match has zero captures.
- A capture has `name`, `type`, `start`, `end`, `start_byte`, `end_byte`,
  and `text`.
- The `start` and `end` strings use one-based line and byte-column
  positions. The byte offsets are zero-based, with an exclusive end.
  Positions refer to the decoded UTF-8 document.

## Exit codes

- `0` means the process handled every document through EOF.
- `1` means a parse stopped early. Stderr identifies the one-based
  document number and the stop reason.
- `2` means invalid arguments, an unsupported version, an invalid query, a
  malformed request, or an I/O error. Diagnostics go to stderr.

The process stops at the first failure. Results already written for
earlier documents are complete. A document that stops during parsing
produces no result. Clients should check the exit status even when they
received results.

In Node.js, `queryBatch()` rejects when the process exits with a nonzero
status. The error includes the raw output in `error.stdout` and diagnostics
in `error.stderr`. Read complete lines from `error.stdout` to recover results
for earlier documents.
