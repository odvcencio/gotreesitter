# grep

Package `grep` provides structural code search, match, and rewrite over
tree-sitter parse trees using AST-grep-inspired patterns (`$NAME`, `$$$ARGS`,
`$_`, `$E:type`) compiled to S-expression queries.

```go
results, err := grep.Match(lang, `func $NAME($$$PARAMS) error`, source)
if err != nil {
    return err
}
defer grep.ReleaseResults(results)
for _, r := range results {
    fmt.Printf("found: %s\n", r.Captures["NAME"].Text)
}
```

For rewrites:

```go
result, err := grep.Replace(lang, `$E.unwrap()`, `$E.expect("failed")`, source)
if err != nil {
    return err
}
output := grep.ApplyEdits(source, result.Edits)
```

Always call `grep.ReleaseResults` (or `QueryResult.Release`) when done with
results whose capture nodes reference a parsed tree. See
[docs/api-guide.md](../docs/api-guide.md#source-rewriting) and [doc.go](doc.go)
for full query syntax and lifetime details.
