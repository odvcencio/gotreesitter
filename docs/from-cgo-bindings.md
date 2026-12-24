# Switching from a CGo binding

This page is for programs that use `github.com/tree-sitter/go-tree-sitter` (the official
binding) or `github.com/smacker/go-tree-sitter`. gotreesitter builds the same syntax trees
from the same version of a grammar and has almost the same functions, so most of the work is
renaming. Your program then builds without a C compiler.

## A program before and after

This lists the functions of a Go file with their lines. With the official binding:

```go
import (
    tree_sitter "github.com/tree-sitter/go-tree-sitter"
    tree_sitter_go "github.com/tree-sitter/tree-sitter-go/bindings/go"
)

lang := tree_sitter.NewLanguage(tree_sitter_go.Language())
parser := tree_sitter.NewParser()
defer parser.Close()
if err := parser.SetLanguage(lang); err != nil {
    return err
}
tree := parser.Parse(src, nil)
defer tree.Close()

query, queryErr := tree_sitter.NewQuery(lang, `(function_declaration name: (identifier) @name)`)
if queryErr != nil {
    return queryErr
}
defer query.Close()
cursor := tree_sitter.NewQueryCursor()
defer cursor.Close()
matches := cursor.Matches(query, tree.RootNode(), src)
for match := matches.Next(); match != nil; match = matches.Next() {
    for _, capture := range match.Captures {
        fmt.Println(capture.Node.Utf8Text(src), capture.Node.StartPosition().Row+1)
    }
}
```

With gotreesitter:

```go
import (
    "github.com/odvcencio/gotreesitter"
    golang "github.com/odvcencio/gotreesitter/grammars/go"
)

lang := golang.Language()
tree, err := gotreesitter.NewParser(lang).Parse(src)
if err != nil {
    return err
}
defer tree.Release()

query, err := gotreesitter.NewQuery(`(function_declaration name: (identifier) @name)`, lang)
if err != nil {
    return err
}
cursor := query.Exec(tree.RootNode(), lang, src)
for match, ok := cursor.NextMatch(); ok; match, ok = cursor.NextMatch() {
    for _, capture := range match.Captures {
        fmt.Println(capture.Node.Text(src), capture.Node.StartPoint().Row+1)
    }
}
```

## Names

| To | Official binding | smacker | gotreesitter |
| --- | --- | --- | --- |
| parse | `parser.Parse(src, nil)` | `parser.ParseCtx(ctx, nil, src)` | `parser.Parse(src)` |
| parse again after an edit | `parser.Parse(src, tree)` | `parser.ParseCtx(ctx, tree, src)` | `parser.ParseIncremental(src, tree)` |
| read the type of a node | `node.Kind()` | `node.Type()` | `node.Type(lang)` |
| read its number | `node.KindId()` | `node.Symbol()` | `node.Symbol()` |
| read its text | `node.Utf8Text(src)` | `node.Content(src)` | `node.Text(src)` |
| read its place | `node.StartPosition()`, `node.EndPosition()` | `node.StartPoint()`, `node.EndPoint()` | `node.StartPoint()`, `node.EndPoint()` |
| find a child by its field | `node.ChildByFieldName("name")` | `node.ChildByFieldName("name")` | `node.ChildByFieldName("name", lang)` |
| list all children | `node.Children(cursor)` | `node.Child(i)` | `node.Children()` |
| compare two nodes | `a.Equals(b)` | `a.Equal(b)` | `a == b` |
| print the tree | `node.ToSexp()` | `node.String()` | `node.SExpr(lang)` |
| walk with a cursor | `node.Walk()`, `cursor.Node()` | `NewTreeCursor(node)`, `cursor.CurrentNode()` | `NewTreeCursor(node, tree)`, `cursor.CurrentNode()` |
| walk with a function | | `NewIterator(node, mode)` | `Walk(node, fn)` |
| compile a query | `NewQuery(lang, text)` | `NewQuery([]byte(text), lang)` | `NewQuery(text, lang)` |
| run a query | `cursor.Matches(query, node, src)` | `cursor.Exec(query, node)` | `query.Exec(node, lang, src)` |
| read the next match | `matches.Next()` | `cursor.NextMatch()` | `cursor.NextMatch()` |
| read the name of a capture | `query.CaptureNames()[capture.Index]` | `query.CaptureNameForId(capture.Index)` | `capture.Name` |
| compare two trees | `oldTree.ChangedRanges(newTree)` | | `DiffChangedRanges(oldTree, newTree)` |
| copy a tree | `tree.Clone()` | `tree.Copy()` | `tree.Copy()` |

`InputEdit` has the fields `StartByte`, `OldEndByte`, `NewEndByte`, `StartPoint`, `OldEndPoint`
and `NewEndPoint`. Offsets are `uint32`; counts and indexes of children are `int`.

## What works in another way

- **The language is an argument.** A node does not know its language, so `Type`, `SExpr` and the
  functions with field names take it. `gotreesitter.Bind(tree)` returns a value that remembers
  the language and the text: `bound.NodeType(node)`, `bound.NodeText(node)`,
  `bound.ChildByField(node, "name")`.
- **You don't have to close anything.** The garbage collector frees parsers, trees, queries and
  cursors. `tree.Release()` hands the memory of a tree to the next parse sooner. Do not use
  the nodes of the tree after it: they have no text and no children any more.
- **A stopped parse returns a tree.** After a timeout or another limit the root is an empty
  `ERROR` node, and `tree.ParseStoppedEarly()` is true. `ParseStrict` returns an error instead.
- **A context stops a parse through a callback,** which the parser calls all the time:

  ```go
  parser.SetProgressCallback(func(gotreesitter.ParseState) bool { return ctx.Err() != nil })
  ```

- **Queries check their text predicates themselves,** such as `#eq?` and `#match?`. With smacker's
  binding you had to call `FilterPredicates`; delete that call.
- **Goroutines can read one tree together.** No copy for each of them is needed. A parser still
  belongs to one goroutine; `ParserPool` shares parsers.
- **There is no `SetMatchLimit`.** The limit protects C from queries that keep too many matches
  open. `cursor.SetMatchWorkBudget` bounds the work here, and has a default.

## Grammars

gotreesitter ships 206 grammars. Import `grammars/<name>` for one, or `grammars` to find the
language of a file by its name. [`grammars/languages.lock`](../grammars/languages.lock) lists the
commit of each. If your program names node types and used another version of a grammar, run its
tests: grammars rename nodes from time to time.

To use another grammar, see [authoring-languages.md](authoring-languages.md).
