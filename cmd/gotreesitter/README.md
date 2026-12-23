# gotreesitter command

A command-line tool for the gotreesitter parser. It is pure Go, so it needs no C compiler.

## Install

```
go install github.com/odvcencio/gotreesitter/cmd/gotreesitter@v1.0.0-rc.4
```

`@latest` installs v0.59.0, which lacks `serve`, `-blob`, `query -batch`, `grep -json` and directory arguments to `grep`. They are in v1.0.0-rc.3 and newer, so name the version as above. The binary embeds all grammars. Build with `-tags 'grammar_subset grammar_subset_go'` (or another grammar tag set) to embed fewer grammars and shrink it; `binsize_test.go` guards this.

## Commands

```
gotreesitter parse main.go                      # syntax tree as an S-expression
gotreesitter parse -json config.json            # same, as JSON
gotreesitter parse -blob custom.bin app.conf    # parse with a custom .bin grammar blob
gotreesitter query -q '(function_declaration name: (identifier) @name)' main.go
gotreesitter highlight main.go                  # byte range, capture, text
gotreesitter tags main.go                       # symbol definitions and references
gotreesitter outline main.go                    # nested symbol outline
gotreesitter grep 'fmt.Println($X)' ./pkg       # match across files or directories (-json supported)
gotreesitter grep -r 'log.Print($X)' 'fmt.Println($X)' main.go   # rewrite (add -w to write)
gotreesitter serve                              # persistent NDJSON stdio worker (protocol v1)
gotreesitter test --root ~/gts-corpora/grammar_parity --langs json,go
gotreesitter languages
gotreesitter version                            # release, commit, Go version, platform
```

- The language comes from the file name or shebang. Pass `-l <name>` to choose a built-in language, or `-blob <file.bin>` on `parse`, `query`, and `grep` to load a custom compiled grammar blob. Use `-` as the file to read standard input. Then pass `-l` (or `-blob` on `parse`, `query` and `grep`), unless the first line is a shebang.
- Put flags before the file name.
- Positions are 1-based `line:column`.
- `tags` and `outline` need a tags query. About 84 of the 206 languages have one. Other languages exit with code 2 and say so.
- `test` runs upstream tree-sitter corpus files and compares each tree. It replaces the old `corpuscheck` command. It exits 2 if no language ran or a language named in `--langs` was skipped.

### Query multiple documents

Use `query -batch -l <language> -q <query>` to reuse one parser and query
across multiple documents. Pass each source as a JSON string on stdin.
The command writes one compact JSON result per line in input order, using
the same result format as `query -json`. Close stdin to finish the batch.

```sh
printf '%s\n' '"fun first() = 1\n"' '"fun second() = 2\n"' |
  gotreesitter query -batch -l kotlin -q '(function_declaration (simple_identifier) @name)'
```

If a parse stops early, the command exits 1 and names the failing document.
Results already written for earlier documents are complete.
Clients can select `-batch-version 1` explicitly.
See the [batch query protocol](../../npm/batch-protocol.md) for the wire format.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | Syntax errors found (`parse`), a parse stopped early (any parsing command), `grep -w` could not write a file, or corpus cases failed (`test`) |
| 2 | Usage or input error (unknown command, unknown language, bad query, unreadable file) |
