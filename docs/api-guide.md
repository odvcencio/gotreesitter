# API guide

This page collects the deep usage material that used to live in the README:
strict parsing, tree lookup, code-understanding helpers, the Taproot DSL
harness, queries, typed query codegen, injection parsing, source rewriting,
incremental reparsing, layered views (`overlay`), UTF-16 input, the tree
cursor, highlighting, tagging, and file outlines. See [README.md](../README.md) for the ten-line quick
start, [docs/v1-migration.md](v1-migration.md) for upgrading from `v0.59.0`,
[docs/versioning.md](versioning.md) for `v1.x` API stability guarantees, and
[docs/repository-map.md](repository-map.md) for where each subsystem lives in
the source tree.

## Strict parsing and partial trees

If a timeout, cancellation flag, progress callback, memory budget or work
limit stops the parse early, the error stays nil and the returned tree
records the stop reason (`ParseStopReason`, `ParseStoppedEarly`). Its root
is an empty `ERROR` node that covers zero bytes: there is no partial
syntax to read. A token-source EOF (`ParseStopTokenSourceEOF`) or an accepted
prefix (`ParseStopAcceptedPrefix`) also counts as an early stop, and those
trees keep the syntax parsed before the stop.

Use strict methods when partial output should fail a request:

```go
parser.SetTimeoutMicros(50_000)

tree, err := parser.ParseStrict(src)
if errors.Is(err, gotreesitter.ErrParseStoppedEarly) {
    fmt.Println(tree.ParseStopReason())
}
```

Use work limits to select parser thresholds without a wall-clock deadline:

```go
limits := gotreesitter.ParseWorkLimits{
    IterationLimit: 200_000,
    NodeLimit:      1_000_000,
}
parser.SetParseWorkLimits(limits)

pool := gotreesitter.NewParserPool(lang,
    gotreesitter.WithParserPoolParseWorkLimits(limits))
```

Positive fields set deterministic operation (`IterationLimit`) and record-allocation (`NodeLimit`) caps directly on `internal/ccore`, returning an empty stopped `ERROR` tree with the stop reason when a limit fires. Zero or negative fields disable their respective work-limit cap (clear all fields to disable work limits; timeouts, cancellation, and memory budgets still bound the parse).
The parser checks iteration and node thresholds between steps. A step can exceed either threshold before the next check.

The per-parse memory budget grows with the input. It is the larger of 512 MiB
and 512 bytes for each input byte, so valid input does not need a manual
setting. Set a fixed budget to cap parser memory, for example in a service
with a memory limit:

```go
parser.SetMemoryBudgetBytes(256 << 20) // 256 MiB for each parse

pool := gotreesitter.NewParserPool(lang,
    gotreesitter.WithParserPoolMemoryBudgetBytes(256<<20))
```

A budget stop returns an empty stopped `ERROR` tree with `ParseStopMemoryBudget`. A negative
budget turns the per-parse budget off. The process-heap ceiling still stops a
runaway parse. It is the larger of 2 GiB and twice the budget.

The environment variables `GOT_PARSE_MEMORY_BUDGET_MB` and
`GOT_PARSE_MEMORY_HARD_CEILING_MB` set a fixed budget and a fixed ceiling in MiB;
see [build-tags.md](build-tags.md#parse-memory-limits).

When a tree is released or garbage collected, the library keeps its memory for the next
parse: at most 128 MiB for the whole process. Memory that no parse has used for 30 seconds
goes back to the garbage collector.

A work-limit stop returns an empty stopped `ERROR` tree with one of these reasons:

- `ParseStopIterationLimit`
- `ParseStopNodeLimit`

`ParseWithTokenSourceStrict` and `ParseWithTokenSourceFactoryStrict` do the same
for text that your own lexer reads. For an incremental parse, call
`ParseWithStrict` and pass the edited tree:

```go
result, err := parser.ParseWithStrict(newSrc, gotreesitter.WithOldTree(tree))
if result.Tree != nil {
    defer result.Tree.Release()
}
```

`ParseWith` and `ParseWithStrict` take any of these options:

| Option | Effect |
| --- | --- |
| `WithOldTree(tree)` | Reparse after `tree.Edit`, as `ParseIncremental` does. |
| `WithTokenSource(source)` | Read the tokens from your own lexer. |
| `WithProfiling()` | With an old tree, fill `result.Profile` and set `result.ProfileAvailable`. |

A `ParserPool` has these methods too.

`grammars.ParseFilePooledStrict` returns a pooled `*BoundTree` only after a
complete parse. The caller must call `Release` on a returned tree. It returns
`nil` and an error for parser setup failures, parse failures, and early stops.

`Tagger.TagStrict` returns tags only after a complete parse. It releases its
internal tree before it returns. It returns `nil` and an error for parser
failures and early stops.

High-level analysis can use `WithHighlighterTimeoutMicros` or
`WithTaggerTimeoutMicros` to bound parser work. The
`HighlightIncrementalStrict` and `TagIncrementalStrict` methods return the
stopped tree together with `ErrParseStoppedEarly` and skip running queries
after an early stop.

## Registry helpers and token sources

`gotreesitter.NewParser(lang).Parse(src)` lexes with the grammar's own tables on `internal/ccore`, and so do `grammars.ParseFile` and the helpers of a registry entry:

```go
entry := grammars.DetectLanguageByName("json")
tree, err := entry.ParseContext(ctx, src)
hl, err := entry.NewHighlighter()
```

For Go, the entry's parse methods also accept a complete file whose last declaration has no newline after it.

To lex with code of your own, pass a `TokenSource` to `ParseWithTokenSource` or `ParseIncrementalWithTokenSource`, or register an entry with a `TokenSourceFactory`, which its helpers then use. `internal/ccore` reads such a stream directly and parses fresh after an edit. No built-in entry has a factory. `entry.NewParser()` returns a plain parser, which does not know the factory.

`entry.Parse(src)` remains available when no context is needed. Pass a non-nil context to `entry.ParseContext` or `entry.ParseStrict`. Use
`context.Background()` when cancellation is not needed, and
`context.WithTimeout` or `context.WithDeadline` to bound a request. Both methods
return a context error when cancellation stops parsing. `ParseStrict` also
preserves `ErrParseStoppedEarly` for stopped trees and reports non-context early
stops. Syntax errors still live in the returned tree. Release every non-nil tree,
even when an error accompanies it. A parse that completed before cancellation
keeps its result. Cancellation is cooperative and cannot interrupt a blocking
loader, scanner or token source.

## Loading a built-in grammar's blob yourself

Importing the `grammars` package, or a grammar's standalone `grammars/<name>`
package, registers that grammar's runtime support from init. A program that
loads a built-in grammar's blob with `grammarruntime.LoadLanguage` instead, and
imports neither, must call the grammar's `Register<Name>Support` first:
`LoadLanguage` attaches only the support registered by then. Grammars that need
only their blob, such as `go` and `jq`, define no `Register<Name>Support`.

```go
grammarruntime.RegisterPythonSupport() // may run after other grammars were parsed
lang, err := grammarruntime.LoadLanguage("python", blob)
```

## Tree lookup helpers

Use `NodeAtByte` or `NamedNodeAtByte` to turn an editor byte offset into a
syntax node:

```go
node := tree.NamedNodeAtByte(offset)
```

The helpers return the smallest matching descendant and handle exact end-byte
boundaries, so callers do not need to hand-roll a tree walk. Their cost depends
on the depth of the tree and not on the number of siblings.

These methods of `Node` go from one node to another near it:

| To find | Use |
| --- | --- |
| the next or the previous sibling that is named | `NextNamedSibling`, `PrevNamedSibling` |
| the first child that ends after a byte | `FirstChildForByte`, `FirstNamedChildForByte` |
| the child that a deeper node lies in | `ChildWithDescendant` |
| the child with a field, by the number of the field | `ChildByFieldID` |
| the field name of a named child | `FieldNameForNamedChild` |
| the number of nodes from a node down | `DescendantCount` |

They do what the header of tree-sitter's C library says. C's own functions leave
out a sibling without text that comes right after the node, and sometimes find no
first child for a byte.

`DescendantForByteRange`, `DescendantForPointRange` and their named variants
return the node that C's functions of the same name return. For an empty range
that can be a larger node than `NodeAtByte` gives.

### Node types as numbers

`node.Type(lang)` returns the type of a node as text. You can also look up the number of a
type once and compare numbers:

```go
lambda, ok := lang.SymbolForName("lambda", true)
// ...
if node.Symbol() == lambda {
```

The second argument says whether you mean a named node type or a token: in Python, `lambda`
is an expression and also the keyword at its start. All nodes of such a type have the same
number. `SymbolForName` returns false for a name that no node can have. Several rules of a
grammar can make nodes of one type; `node.GrammarSymbol()` is the number of the rule.

### What can follow a token

A `LookaheadIterator` lists the symbols that the parser can go on with in a state, for example to
suggest the next word. `node.NextParseState()` is the state after a node, and
`lang.NextState(state, symbol)` goes on from there with a symbol that is not in the text:

```go
open := tree.NodeAtByte(0) // the first bracket in the JSON text [1, 2]
it, err := gotreesitter.NewLookaheadIterator(lang, open.NextParseState())
// ...
for it.Next() {
    fmt.Println(it.CurrentSymbolName()) // number, true, [, ] and so on, but no comma
}
```

These are the states of the parse tables, as in C. Where a rule ends they say less:

- After the 1, the list is longer than what can follow, because one state stands for all places
  where a number can end.
- For the comma behind the 1, `NextParseState` is 0, and for that state the list holds every
  symbol.

## Code-understanding helpers (moved to canopy)

The compiled syntax-fact and code-understanding extractors (`FactProgram`,
`DeclarationRule`, `SignatureRule`, `CallArgumentRule`, `ExtractDefinitionSpans`,
`ExtractCalls`, `ExtractHeritage`, `EnclosingDefinition`, `ExtractImports*`,
and `grammars.{DeclarationRules,SignatureRules,CallArgumentRules}`) moved out of
`gotreesitter` to [`m31labs.dev/canopy/pkg/facts`](https://github.com/odvcencio/canopy/tree/main/pkg/facts)
([canopy#40](https://github.com/odvcencio/canopy/pull/40)). `gotreesitter` now
focuses strictly on parsing, queries, highlighting, tagging, outlines, and
grammars; direct fact-extraction feature requests and PRs belong in
`odvcencio/canopy`. `grammars.HeaderRange` was not moved (see Declaration
headers below).

### Declaration headers

`grammars.HeaderRange` remains a live `gotreesitter` helper in the `grammars`
package.

Given a declaration node, use `grammars.HeaderRange(node, tree.Language())`
to obtain its half-open byte range and points. Slice `tree.Source()` with the
returned byte offsets to preserve the original formatting. An exported function
includes its export prefix, and a decorated Python definition includes its
decorators and header colon. An initialized binding ends before the assignment
operator. A Go struct or interface header ends before its opening brace.

The helper uses the grammar's direct body field for other languages. It returns
`ok == false` when it cannot identify a header boundary.

## Taproot DSL harness

The `taproot` package is a small front-end harness for grammargen-backed
DSLs. It caches generated or blob-loaded languages, parses source, and
returns a `Walker` with common CST helpers. Syntax errors return the partial
root alongside the error for diagnostics, whereas stopped-early parses
return a `nil` root / `nil` `*Walker` and `ErrParseStoppedEarly`:

```go
root, walker, err := taproot.ParseFromBlob("dsl", blob, buildGrammar, src)
if errors.Is(err, gotreesitter.ErrParseStoppedEarly) {
    return err // root and walker are nil on a stopped-early parse
}
if root == nil || walker == nil {
    return err
}
if err != nil {
    fmt.Println(err) // syntax error on a completed parse; root and walker are usable
}
fmt.Println(walker.Type(root))
```

Use `taproot.LanguageFromBlob` when a DSL embeds a generated grammar blob but
still wants a source-grammar fallback during development.

## Queries

```go
q, _ := gotreesitter.NewQuery(`(function_declaration name: (identifier) @fn)`, lang)
cursor := q.Exec(tree.RootNode(), lang, src)

for {
    match, ok := cursor.NextMatch()
    if !ok {
        break
    }
    for _, cap := range match.Captures {
        fmt.Println(cap.Node.Text(src))
    }
}
```

The query engine supports the full S-expression pattern language: structural quantifiers (`?`, `*`, `+`), alternation (`[...]`), field constraints, negated fields (`!field`), the anchor operator (`.`), and all standard predicates. See the [query API table](languages.md#query-api).

A query means what it means in tree-sitter. Two rules are easy to miss:

- A predicate stands inside the parentheses of its pattern:
  `((identifier) @name (#eq? @name "main"))`.
- A predicate in one branch of an alternation applies to the whole pattern, so use a
  capture name there that no other branch uses.

`NewQuery` returns an error if a query breaks one of them. It does not look for
patterns that can never match, such as a node inside a parent that never has one.
`NewQueryWithOptions` with `WithStrictPatternValidation()` reports those too, as
tree-sitter does; the check takes up to 0.5 seconds for a bundled query.

`CaptureQuantifierForID` says how many nodes a match of a pattern has for a capture: exactly
one, one at most, at least one, any number or none. A program can then decide once between a
value and a list.

### Search a part of a file

`SetByteRange` and `SetPointRange` find the matches that touch a range. Such a match can be
much longer than the range, for example a class around the lines on the screen. To leave
those out, set a wider range that must contain the whole match:

```go
cursor.SetPointRange(gotreesitter.Point{Row: 5000}, gotreesitter.Point{Row: 5050})
cursor.SetContainingPointRange(gotreesitter.Point{Row: 4500}, gotreesitter.Point{Row: 5550})
```

`SetContainingByteRange` does the same with bytes. All four return false, and change nothing,
when the end of the range lies before its start.

### `NextMatch` vs `NextCapture`

Use `cursor.NextCapture()` when you want captures streamed in document order
across all matches (by start byte, then pattern index — matching C's
`ts_query_cursor_next_capture`). It checks predicates on the captures a match
holds when each capture is emitted, skips captures outside the cursor's byte or
point range, and allocates nothing per capture for patterns without directives.
Under `SetMaxMatches`, `NextCapture` counts each match on its first passing
capture and stops at the first capture of the match past the limit, so
`NextCapture` and `NextMatch` can return different sets. If you need captures
grouped by match (the pre-`#2098` order), call `NextMatch()` and iterate
`match.Captures`.

For file-extension lookup, `grammars.DetectLanguage` checks exact filenames
first, then up to four dot-suffixes longest-first (so `.d.ts` and `.blade.php`
beat `.ts` and `.php`), preferring registered extensions over the built-in
Linguist table.

## Typed query codegen

Generate type-safe Go wrappers from `.scm` query files. From your own module,
run `go run github.com/odvcencio/gotreesitter/cmd/tsquery@<version>` with the
flags below (inside a gotreesitter checkout, `go run ./cmd/tsquery` also works):

```sh
# Validate against a built-in grammar from the registry:
go run github.com/odvcencio/gotreesitter/cmd/tsquery@<version> -input queries/go_functions.scm -lang go -output go_functions_query.go -package queries

# Validate against a custom compiled .bin grammar blob:
go run github.com/odvcencio/gotreesitter/cmd/tsquery@<version> -input queries/config.scm -blob config.bin -output config_query.go -package queries

# Skip grammar validation when no .bin blob is on disk:
go run github.com/odvcencio/gotreesitter/cmd/tsquery@<version> -input queries/config.scm -no-validate -output config_query.go -package queries
```

Pass exactly one of `-lang`, `-blob`, or `-no-validate`. With `-lang` or `-blob`, `tsquery` compiles the query before emitting code so unknown node types, fields, or invalid patterns fail at generation time.

Given a query like `(function_declaration name: (identifier) @name body: (block) @body)`, `tsquery` generates:

```go
type FunctionDeclarationMatch struct {
    Name *gotreesitter.Node
    Body *gotreesitter.Node
}

q, _ := queries.NewGoFunctionsQuery(lang)
cursor := q.Exec(tree.RootNode(), lang, src)
for {
    match, ok := cursor.Next()
    if !ok { break }
    fmt.Println(match.Name.Text(src))
}
```

A capture that one match can hold several times, such as one behind `+` or `*`, becomes a field of the type `[]*gotreesitter.Node`. Multi-pattern queries generate one struct per pattern with `MatchPatternN` conversion helpers.

## Multi-language documents (injection parsing)

Parse documents with embedded languages (HTML+JS+CSS, Markdown+code fences, Vue/Svelte templates):

```go
ip := gotreesitter.NewInjectionParser()
ip.RegisterLanguage("html", htmlLang)
ip.RegisterLanguage("javascript", jsLang)
ip.RegisterLanguage("css", cssLang)
ip.RegisterInjectionQuery("html", injectionQuery)

result, _ := ip.Parse(source, "html")

for _, inj := range result.Injections {
    fmt.Printf("%s: %d ranges\n", inj.Language, len(inj.Ranges))
    // inj.Tree is the child language's parse tree
}
```

A pattern captures the embedded text as `@injection.content`. The capture `@injection.language` names its language, such as the word after a Markdown fence. A pattern without that capture sets the name:

- `(#set! injection.language "javascript")`;
- `(#set! injection.self)`: the language of the document that the pattern searches;
- `(#set! injection.parent)`: the language around that document.

If a pattern has several of these, the first that gives a name counts.

Embedded text can have injections too. `ParseIncremental` keeps the tree of an embedded text if neither the text nor its place has changed. If you type a character, it parses each embedded text behind that character again.

The text of the content node's named children is left out, because it belongs to the outer document. In this Markdown file, the list and the quote own the indentation and the `> `, and the YAML code is `a: 1`, `b:`, `  c: 2`:

````markdown
1. In a list:

   ```yaml
   a: 1
   b:
     c: 2
   ```

> ```yaml
> a: 1
> b:
>   c: 2
> ```
````

`inj.Ranges` then has one range for each piece of the code. If the children belong to the embedded code, say so in the pattern:

```scheme
((shell_command) @injection.content
 (#set! injection.language "bash")
 (#set! injection.include-children))
```

Neovim reads these queries in the same way. tree-sitter's own highlighter leaves out the anonymous children too.

In a template, the pieces of HTML between the code belong together: an element can start in one piece and end in another. With `injection.combined`, all matches of a pattern that name the same language are one document:

```scheme
((content) @injection.content
 (#set! injection.language "html")
 (#set! injection.combined))
```

`inj.Ranges` then has the pieces in the order of the text, and `inj.Tree` is one tree for all of them.

## Source rewriting

Collect source-level edits and apply them atomically, producing `InputEdit` records for incremental reparse:

```go
rw := gotreesitter.NewRewriter(src)
rw.Replace(funcNameNode, []byte("newName"))
rw.InsertBefore(bodyNode, []byte("// added\n"))
rw.Delete(unusedNode)

newSrc, err := rw.ApplyToTree(tree)
if err != nil {
    return err // edits overlap, or a node was nil
}
newTree, err := parser.ParseIncremental(newSrc, tree)
```

The edit methods accept the result of a lookup such as `ChildByFieldName` as it is. If the lookup found nothing, `Apply` and `ApplyToTree` return an error and change nothing.

`Apply()` returns both the new source bytes and the `[]InputEdit` records. `ApplyToTree()` is a convenience method that calls `tree.Edit()` for each edit and returns source ready for `ParseIncremental`.

## Incremental reparsing

```go
tree, _ := parser.Parse(src)

// User types "x" at byte offset 42
src = append(src[:42], append([]byte("x"), src[42:]...)...)

tree.Edit(gotreesitter.InputEdit{
    StartByte:   42,
    OldEndByte:  42,
    NewEndByte:  43,
    StartPoint:  gotreesitter.Point{Row: 3, Column: 10},
    OldEndPoint: gotreesitter.Point{Row: 3, Column: 10},
    NewEndPoint: gotreesitter.Point{Row: 3, Column: 11},
})

tree2, _ := parser.ParseIncremental(src, tree)
tree.Release()
defer tree2.Release()
```

Release the old tree and the new tree once each, and the old one before the next
`Edit`. The two trees share the subtrees that did not change. `Edit` writes into
the tree when no other tree shares what it changes, as C does, and otherwise
copies the path to the change first, so the other tree stays as it was. Do not
edit or release the old tree while `ParseIncremental` is reading it.

All 206 built-in grammars are certified for clean incremental subtree reuse and
included-range parsing on `internal/ccore` (`206/206` `Incr` and `Ranges`), all
118 built-in external scanners are certified for incremental reuse (`118/118`
`Scanner`), and all 206 also carry `ErrReuse`, so an old tree that contains
syntax errors is still reused. When incremental reuse is unproven — for example
on an uncertified custom or modified grammar, an unregistered external scanner,
a caller `TokenSource` stream, or explicit `ParseWorkLimits` —
`ParseIncremental` fails closed to a fresh parse on `internal/ccore` and sets
`IncrementalParseProfile.ReuseUnsupported`. `ReuseUnsupportedReason` is
`configured_work_limits` for explicit work limits and the generic `ccore_fresh`
for the other cases listed here. See
[external-scanners.md#incremental-reuse](external-scanners.md#incremental-reuse)
and the [grammar status dashboard](grammar-dashboard.md).

In a file without a syntax error, `ParseIncremental` usually reads only the text
around the change. It starts next to the change and stops as soon as the rest of
the old tree fits again. If the old or the new text has a syntax error anywhere,
or if the change reaches far, such as an opened comment, it goes through the whole
file and reuses the old subtrees on the way, as C always does. That takes longer
in a longer file.

Even so, the work does not depend on the edit alone. `Tree.Edit` goes down the
path to the change and along the child lists on that path, so it takes longer in
a very long list. It does not visit the rest of the tree: a `*Node` that you hold
is brought up to date when you next read it. There is no call like C's
`ts_node_edit`, because a node that you hold needs none.

When no edit has occurred, `ParseIncremental` detects the nil-edit on a pointer check and returns without allocating (`TestIncrementalNoEditAllocations` in `roottest/parse` checks this). It returns the old tree itself and adds a handle to it, so releasing the old tree does not invalidate the result.

## Many views of the same files (package overlay)

```go
package main

import (
	"fmt"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/overlay"
)

func main() {
	lang := grammars.GoLanguage()
	baseSrc := []byte("package main\n\nfunc greet() string {\n\treturn \"hi\"\n}\n")
	workerSrcs := [][]byte{
		[]byte("// worker one\npackage main\n\nfunc greet() string {\n\treturn \"hi\"\n}\n"),
		[]byte("package main\n\nfunc greetLonger() string {\n\treturn \"hi\" // worker two\n}\n"),
	}

	base := overlay.New()
	_ = base.Put("main.go", overlay.Document{Language: lang, Source: baseSrc})

	for _, src := range workerSrcs {
		view, err := base.Fork() // seals base; one layer per worker
		if err != nil {
			panic(err)
		}
		_ = view.Put("main.go", overlay.Document{Language: lang, Source: src})
		tree, err := view.Tree("main.go")
		if err != nil {
			panic(err)
		}
		ranges, err := view.ChangedRanges("main.go")
		if err != nil {
			panic(err)
		}
		fmt.Println(tree.RootNode().ChildCount(), ranges)
		view.Close()
	}
	base.Close()
}
```

The rules are:

- Trees returned by `Tree` are shared and read-only. Do not `Edit` or
  `Release` them; call `Tree.Copy` to keep a tree of your own or to
  change one.
- `Fork` seals the parent. After forking, the parent's `Put` and
  `Delete` return `ErrSealed`, and sibling layers are independent of
  one another.
- Close each layer when its work is done, and only when no later call
  will name it as the receiver. A layer keeps its parent alive: a
  parent's trees are released only when the parent is closed and all
  of its children are closed, so a child keeps working after its
  parent is closed. A closed layer keeps its documents and trees
  while it has open descendants, so a child can still name it as an
  ancestor.
- Parsing is lazy. `Put` only stores the source; the first `Tree` call
  for a document parses it, or derives it from the nearest ancestor
  version.
- Deriving a tree collects no leaves for `ChangedRanges`. The
  per-hunk leaf comparison behind `ChangedRanges` is computed
  lazily on its first call for a derived view and cached on the
  entry, so later calls return the cached result. That computation
  takes a copy of each tree under the entry locks, releases the
  locks, and walks the copies; if the base entry
  is no longer usable at that moment, `ChangedRanges` returns one
  range covering the whole document instead. While a view is open
  its base tree normally stays usable, because a parent's trees are
  released only when the parent and all of its children are closed.
- One parser pool per language is shared by the whole stack: the root
  layer, every layer forked from it, and a layer returned by `Flatten`
  from it use the same pooled parsers and share the same `Stats`
  counters.

The first read of a file parses it once in the layer that set it, and
every view of an unchanged file shares that tree and parses nothing.
By default, a changed file is re-parsed incrementally from the base
tree, reusing the parts the edit did not touch. On the first read of a
changed file whose base version was never parsed, the base version is
parsed in full first and the changed version is then parsed
incrementally from it. A derived tree is what tree-sitter's
incremental parse produces from the base tree and the edit: for rare
inputs it differs from a fresh parse of the same bytes while both are
valid parses, exactly as in the pinned C runtime (differential test
`TestCcoreIncrementalFreshWitnessMatchesC` in
`cgo_harness/ccore_incremental_fresh_witness_c_test.go` specifies this
behaviour for the Make and JavaScript witnesses). Set
`Options.FreshParse` when a tree must depend on the file's bytes and
language alone; a fork inherits the option. Reading a changed file
through `Tree` then costs one full parse of that file.
`ChangedRanges` and `ChangedRangesSince` also need the other tree,
so they parse it if nothing has read it yet:

```go
base := overlay.NewWithOptions(overlay.Options{FreshParse: true})
_ = base.Put("main.go", overlay.Document{Language: lang, Source: baseSrc})
view, err := base.Fork() // inherits FreshParse; seals base
if err != nil {
	panic(err)
}
_ = view.Put("main.go", overlay.Document{Language: lang, Source: editedSrc})
tree, err := view.Tree("main.go") // a fresh parse of editedSrc
```

Two fallbacks apply in the default mode: a changed file is not
derived from a base tree whose root has a syntax error, and if an
incremental derivation produces a tree with syntax errors, the file
is parsed in full instead, so a view of a file with syntax errors
costs a full parse. Hunk detection caps its line window at 2000
lines and its line edit distance at 256, beyond which the window
falls back to a single hunk; two edits more than 2000 lines apart in
one file are derived as one region.

### Promoting a worker's changes

A coordinator keeps one base layer, forks it for each worker, and
promotes a finished worker's edits onto a fork of the newest base.
`Document(name)` returns the document visible under name (its
bytes, language and token source) without parsing, and false when
the name is not visible or the layer is closed; promotion uses it so
each file keeps its own language. `ChangedSince` compares
documents, not trees: a name is reported when visibility, bytes or
language differ, or when either document has a token source and the
two are not the same stored entry, and it parses nothing.
`ChangedSince` and `ChangedRangesSince` return
`overlay.ErrNotAncestor` when the ancestor is neither the receiver
nor on its parent chain (see `Parent`), and `overlay.ErrClosed`
when the receiver is closed. A closed ancestor is accepted as long
as the receiver is open: a closed layer keeps its documents and
trees while it has open descendants, so a closed base can still be
named as the ancestor by its open descendants. Close a layer only
when no later call will name it as the receiver:

```go
lang := grammars.GoLanguage()
baseSrc := []byte("package main\n")
workerOneSrc := []byte("package main\n\n// worker one\n")
workerTwoSrc := []byte("package main\n\n// worker two\n")

base := overlay.New()
_ = base.Put("main.go", overlay.Document{Language: lang, Source: baseSrc})

workerOne, err := base.Fork() // seals base
if err != nil {
	panic(err)
}
_ = workerOne.Put("main.go", overlay.Document{Language: lang, Source: workerOneSrc})

workerTwo, err := base.Fork()
if err != nil {
	panic(err)
}
_ = workerTwo.Put("other.go", overlay.Document{Language: lang, Source: workerTwoSrc})

changedOne, err := workerOne.ChangedSince(base)
if err != nil {
	panic(err)
}
changedTwo, err := workerTwo.ChangedSince(base)
if err != nil {
	panic(err)
}

// Conflict check: no name may appear in both workers' change sets.
twoChanged := make(map[string]bool, len(changedTwo))
for _, name := range changedTwo {
	twoChanged[name] = true
}
for _, name := range changedOne {
	if twoChanged[name] {
		panic("both workers changed " + name)
	}
}

// Apply worker one's documents to a fork of the newest base.
merged, err := base.Fork()
if err != nil {
	panic(err)
}
for _, name := range changedOne {
	doc, ok := workerOne.Document(name)
	if !ok {
		_ = merged.Delete(name) // not visible in worker one: it deleted it
		continue
	}
	err = merged.Put(name, doc)
	if err != nil {
		panic(err)
	}
}

// Report what changed, relative to the base.
for _, name := range changedOne {
	if _, ok := merged.Document(name); !ok {
		continue // a promoted deletion has no document to range over
	}
	ranges, err := merged.ChangedRangesSince(base, name)
	if err != nil {
		panic(err)
	}
	fmt.Println(name, ranges)
}

// Promote the newest view to a root layer, then close the old chain
// (no later call below names any of them as the receiver).
promoted, err := merged.Flatten()
if err != nil {
	panic(err)
}
workerOne.Close()
workerTwo.Close()
merged.Close()
base.Close()
fmt.Println(promoted.Names()) // promoted is independent of the closed chain
// The caller must Close promoted when its work is done.
```

`Flatten` walks every name visible through the chain, copies trees
already built and parses nothing (an unbuilt tree stays lazy), and
returns a new root layer sharing the parser pools and the `Stats`
counters of the layers it came from, so `promoted.Parent()` returns
nil. It leaves `merged` unchanged and does not seal it.

| Method | Cost |
| --- | --- |
| `Parent` | Constant. |
| `ChangedSince(ancestor)` | Compares the bytes of every name put or deleted in the layers between the two; it compares documents, not trees, and parses nothing. |
| `ChangedRangesSince(ancestor, name)` | Builds both trees if needed. When the receiver's tree was derived incrementally from the ancestor's entry, it takes the incremental route; this can also happen across a chain of two or more layers (when the ancestor is the receiver's parent, it also equals `ChangedRanges(name)`). Otherwise (`Options.FreshParse`, a view parsed in full, or a tree not derived incrementally from that ancestor entry) the node-by-node comparison runs on copies of the two trees, holds no lock while it walks, keeps no memory after it returns, and takes time linear in the size of the two trees, slower than the incremental route (measured about 15 ms per call on a 54 KB Go file). An inserted or removed sibling is reported as that sibling only, not as everything after it. Changed ranges are widened to whole tokens around each changed byte span: a one-value edit in 1.2 MB of minified JSON or JavaScript gives one small range (8 bytes in the measured case). A wide result comes from an edit that changes how the text after it is parsed, such as a deleted quote or comment opener. |
| `Flatten` | Walks every name visible through the chain, copies trees that are already built, and parses nothing. The result shares the parser pools and `Stats` counters with the layers it came from. |

Equal bytes are not the whole story without `Options.FreshParse`:
an incremental parse and a fresh parse can differ for rare inputs,
exactly as in the pinned C runtime
(`TestCcoreIncrementalFreshWitnessMatchesC`), so two documents with
equal bytes can still have different trees. Then `ChangedSince`
does not report the name (it compares documents, not trees), but
`ChangedRangesSince` still returns ranges. With `FreshParse`, a tree
depends only on the bytes and the language, so equal bytes give nil
when the language also matches and neither document has a token
source.

## UTF-16 input and editor coordinates

UTF-16 callers can parse Go-native code units or endian-specific byte buffers
without converting offsets by hand. The parser core keeps its canonical UTF-8
view internally, while the returned tree retains the original UTF-16 source
and maps nodes, edits, included ranges, query filters, highlights, tags, and
injections back to UTF-16 code-unit coordinates.

```go
lang := grammars.JsonLanguage()
src := utf16.Encode([]rune(`["é", 2]`))

parser := gotreesitter.NewParser(lang)
tree, err := parser.ParseUTF16(src)
if err != nil {
    return err
}
defer tree.Release()

rng, _ := tree.UTF16RangeForNode(tree.RootNode())
fmt.Println(rng.StartCodeUnit, rng.EndCodeUnit)

node := tree.DescendantForUTF16Range(6, 7) // the number 2
_ = node

// Incremental edits can be described in UTF-16 code units.
next := utf16.Encode([]rune(`["é", 3]`))
tree.EditUTF16(gotreesitter.UTF16Edit{
    StartCodeUnit:  6,
    OldEndCodeUnit: 7,
    NewEndCodeUnit: 7,
}, next)
tree2, err := parser.ParseIncrementalUTF16(next, tree)
if err != nil {
    return err
}
defer tree2.Release()
```

The tree keeps the slice you parse. Pass a new slice for each version of the text and
record every change with `EditUTF16`: then `ParseIncrementalUTF16` converts only the
changed part to UTF-8. You can also change one buffer in place. The trees are the same,
but each parse converts the whole text.

If the UTF-16 text comes as bytes, say in which byte order and decode it first:

```go
units, err := gotreesitter.DecodeUTF16Bytes(buf, gotreesitter.UTF16LittleEndian)
if err != nil {
    return err
}
tree, err := parser.ParseUTF16(units)
```

Editor-facing APIs have UTF-16 variants:

```go
q, err := gotreesitter.NewQuery(`(number) @number`, lang)
if err != nil {
    return err
}
cursor := q.Exec(tree2.RootNode(), lang, tree2.Source())
cursor.SetUTF16Range(tree2, 6, 7)

hl, err := gotreesitter.NewHighlighter(lang, `(number) @number`)
if err != nil {
    return err
}
highlightRanges := hl.HighlightUTF16(next)

tagger, err := gotreesitter.NewTagger(lang, `(number) @name @definition.number`)
if err != nil {
    return err
}
tags := tagger.TagUTF16(next)
```

Node byte APIs such as `DescendantForByteRange` still use the tree's
canonical UTF-8 byte offsets. Use `DescendantForUTF16Range`, or convert with
`UTF8ByteForUTF16Offset` when starting from editor UTF-16 offsets.

## Tree cursor

`TreeCursor` maintains an explicit `(node, childIndex)` frame stack. Parent, child, and sibling movement run in amortized O(1). The cursor builds a parent's child list once, when it goes over many of the children, and allocates no public `*Node` until `CurrentNode` is called. Reuse one cursor with `Reset` or `ResetTree` to keep a traversal free of allocations.

```go
c := gotreesitter.NewTreeCursorFromTree(tree)

c.GotoFirstChild()
c.GotoChildByFieldName("body")

for ok := c.GotoFirstNamedChild(); ok; ok = c.GotoNextNamedSibling() {
    fmt.Printf("%s at %d\n", c.CurrentNodeType(), c.CurrentNode().StartByte())
}

idx := c.GotoFirstChildForByte(128)
```

Movement methods: `GotoFirstChild`, `GotoLastChild`, `GotoNextSibling`, `GotoPrevSibling`, `GotoParent`, named-only variants (for example, `GotoFirstNamedChild`), field-based (`GotoChildByFieldName`, `GotoChildByFieldID`), and position-based (`GotoFirstChildForByte`, `GotoFirstChildForPoint`).

`CurrentDescendantIndex` gives the place of the cursor as a number: 0 for the node that the cursor started at, and one more for each node after it in document order. `GotoDescendant` goes to the node with a number.

Cursors hold direct pointers into tree nodes. Recreate the cursor after `Tree.Release()`, `Tree.Edit(...)`, or an incremental reparse.

## Highlighting

```go
hl, _ := gotreesitter.NewHighlighter(lang, highlightQuery)
ranges := hl.Highlight(src)

for _, r := range ranges {
    fmt.Printf("%s: %q\n", r.Capture, src[r.StartByte:r.EndByte])
}
```

Standalone grammar packages (`grammars/<name>`) export `Language()`, `HighlightQuery()`, and `TagsQuery()`, so callers can highlight, tag, or outline a language without importing the aggregate `grammars` package:

```go
import golang "github.com/odvcencio/gotreesitter/grammars/go"

hl, _ := gotreesitter.NewHighlighter(golang.Language(), golang.HighlightQuery())
tg, _ := gotreesitter.NewTagger(golang.Language(), golang.TagsQuery())
```

An editor shows a small part of a file at a time. Keep the tree, and ask for the highlights of that part:

```go
parser := gotreesitter.NewParser(lang)
tree, err := parser.Parse(src)
if err != nil {
    return err
}
visible := hl.HighlightTreeRange(tree, firstByte, endByte)
```

`HighlightTreeRange` returns what `Highlight` returns for the whole source, cut at both ends of the range. The query goes only through the nodes that touch the range, and only the injected documents that touch it are parsed, so the time depends on the size of the range and not on the size of the file. Some templates put the parts of one language together into one document: the HTML of a template, the Ruby code of an ERB file. The first call for a part of such a document parses all of it. The highlighter keeps the tree for the next call, until the text changes. After an edit, update the tree as [Incremental reparsing](#incremental-reparsing) shows and ask again. `HighlightTreeRangeUTF16` takes and returns offsets in UTF-16 code units.

Code inside a document gets the colors of its own language if the program imports the aggregate `grammars` package:

| Document | Colored inside |
| --- | --- |
| Markdown | Code fences that name a language, inline formatting, tables, inline HTML, and YAML/TOML frontmatter |
| HTML, Angular, Blade | `<script>` and `<style>` |
| Astro, Svelte, Vue | `<script>`, `<style>`, and the TypeScript expressions of the template; in Astro also the code between the `---` lines |
| Dockerfile | `RUN` and `CMD` shell lines, and `RUN` heredocs |
| Earthfile | `RUN` shell commands |
| justfile | Recipe bodies (using `#!` interpreter or Bash) |
| YAML | `run`, `script`, `before_script`, and `after_script` shell values |
| ERB | The HTML, and the Ruby code between `<%` and `%>` |
| PHP | The HTML around the code, and heredocs and nowdocs whose end mark names a language, such as `SQL` |
| Twig | The HTML |
| Liquid | The HTML, the contents of `style`, `stylesheet`, `javascript` and `schema`, and YAML frontmatter |
| EEx, HEEx | The Elixir code |
| templ | `<script>`, `<style>`, and the bodies of script templates |

This goes on inside the embedded code, down to ten levels: a `<script>` in the HTML of an ERB file has colors, and so has one in the HTML of a Markdown fence.

The language comes from the fence, or from the `lang` or `type` attribute of the element. It can be a language name (`kotlin`), an alias (`c++`), or a file extension (`kt`). Code in a language without a grammar stays plain. Builds with the `grammar_subset` tag and the standalone grammar packages do not do this by themselves. To add it there, or to change what a language does, call `RegisterHighlighterInjection`.

`Highlight` returns a range only for a capture that names a color. It never returns query bookkeeping, but the names it does return come from each query, so keep a fallback style for names your theme does not know (for example `embedded`). It leaves out these captures, and predicates and directives still read them:

- private captures, whose names start with `_`;
- `@spell`, `@nospell` and `@conceal`;
- the directives of a locals query: `@local.scope`, `@local.reference`, `@local.definition`, `@local.definition-value` and `@local.definition.*`.

When captures overlap, the narrower (inner) capture wins. A pattern can change that with `(#set! priority N)`. The default priority is 100, and a higher priority wins over a lower one even when the lower capture is the inner one. In this query, every identifier inside a `commented_node` takes the comment color:

```scheme
(identifier) @variable
((commented_node) @comment (#set! priority 105))
```

At equal priority, the later pattern wins on a span that two captures share. When a query injects another language, as the Markdown fence query does, the injected language's capture wins over the host's on a span that both capture at equal priority. A higher priority on the host's pattern still wins.

`@none` resets the colors of its own priority beneath it. Bytes under a `@none` capture get no range from a larger capture of the same priority, such as a string, and `none` never appears in the result. A capture of a lower priority still shows through, so an injected language keeps its own colors: the Markdown query resets a fence with `@none` at the default priority, and zig, which gives its strings priority 95, stays colored inside it. This is the convention that nvim-treesitter documents for `@none` ("completely disable the highlight"), and the shipped starlark, bitbake and djot queries rely on it. tree-sitter-highlight and Neovim's own highlighter differ: there, an inner `@none` node keeps the color of the node around it.

## Tagging

```go
entry := grammars.DetectLanguage("main.go")
lang := entry.Language()

tagger, err := gotreesitter.NewTagger(lang, grammars.ResolveTagsQuery(*entry))
if err != nil {
    return err
}
tags := tagger.Tag(src)

for _, tag := range tags {
    fmt.Printf("%s %s at %d:%d\n", tag.Kind, tag.Name,
        tag.NameRange.StartPoint.Row, tag.NameRange.StartPoint.Column)
}
```

## File outlines

`Outliner` projects a symbol outline from a parsed tree: kind, name, spans, and lexical nesting, from the same tags-query captures `Tagger` uses.

```go
entry := grammars.DetectLanguageByName("go")
lang := entry.Language()
outliner, _ := gotreesitter.NewOutliner(lang, grammars.ResolveTagsQuery(*entry))
symbols, report := outliner.OutlineTree(tree)
for _, sym := range symbols {
    fmt.Println(sym.Kind, sym.Name)
}
```

An ambiguous or unnamed definition is omitted and counted in `report`, never guessed. See [docs/outline.md](outline.md) for the full API, per-language coverage, and the C-oracle differential that guards it.
