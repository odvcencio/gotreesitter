# API guide

This page collects the deep usage material that used to live in the README:
strict parsing, tree lookup, code-understanding helpers, the Taproot DSL
harness, queries, typed query codegen, injection parsing, source rewriting,
incremental reparsing, UTF-16 input, the tree cursor, highlighting, tagging,
and file outlines. See [README.md](../README.md) for the ten-line quick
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

A work-limit stop returns an empty stopped `ERROR` tree with one of these reasons:

- `ParseStopIterationLimit`
- `ParseStopNodeLimit`

Strict variants are available for full parse, incremental parse, token-source
parse, factory parse, `ParseWith`, and `ParserPool`.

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

## Registered token sources

`gotreesitter.NewParser(lang).Parse(src)` lexes with the grammar's built-in DFA lexer on `internal/ccore`. Four languages (`authzed`, `c`, `cpp`, `java`) also register a token-source factory in the `grammars` package; `grammars.ParseFile` and the `LangEntry` helpers route them through `internal/ccore`'s certified `table-v1` provider by default so they produce the same trees as `Parser.Parse`:

```go
entry := grammars.DetectLanguageByName("json")
tree, err := entry.ParseContext(ctx, src) // certified core (table-v1 for authzed/c/cpp/java)
hl, err := entry.NewHighlighter()         // same choice for highlighting
```

`entry.NewParser()` returns a plain parser without a custom token source. Callers can also pass any custom `TokenSource` implementation directly to `ParseWithTokenSource` or `ParseIncrementalWithTokenSource`; `internal/ccore` serves custom token streams directly (using a fresh parse for incremental edits).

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

For `sql`, the scanner also reads `sql` through the embedded blob registry during
scanning, so a caller that imports neither `grammars` nor `grammars/sql` must
also register the blob with
`grammarruntime.RegisterBlob("sql", func() []byte { return blob })` before
parsing. The provider must return the same bytes on every call.

## Tree lookup helpers

Use `NodeAtByte` or `NamedNodeAtByte` to turn an editor byte offset into a
syntax node:

```go
node := tree.NamedNodeAtByte(offset)
```

The helpers return the smallest matching descendant and handle exact end-byte
boundaries, so callers do not need to hand-roll a tree walk.

## Code-understanding helpers

For hot indexing paths that need common symbols but not arbitrary tags-query
semantics, compile one `FactProgram` and reuse it across trees:

```go
program, err := gotreesitter.NewFactProgram(lang, gotreesitter.FactAll)
if err != nil {
	return err
}
facts := program.Extract(tree)

enclosing, ok := tree.EnclosingDefinition(offset)
```

Declaration, signature and call-argument facts for Go, Python, JavaScript,
TypeScript and TSX are opt-in. Attach the grammar's rows with parallel options;
`FactAll` still selects only the original four kinds:

```go
entry := grammars.DetectLanguage("main.go")
lang := entry.Language()
program, err := gotreesitter.NewFactProgramWithOptions(lang,
    gotreesitter.FactDeclarations | gotreesitter.FactSignatures | gotreesitter.FactCallArguments,
    gotreesitter.WithDeclarationRules(grammars.DeclarationRules(*entry)),
    gotreesitter.WithSignatureRules(grammars.SignatureRules(*entry)),
    gotreesitter.WithCallArgumentRules(grammars.CallArgumentRules(*entry)))
if err != nil {
    return err
}
facts := program.Extract(tree)
```

For Go, `Declarations` includes package variables and constants, type shapes and aliases,
struct fields, interface methods, and embedded interface types (kind `embed`).
Embedded struct fields set `Embedded` and use the base type identifier as their
name: `io.Reader`, `*Base` and `pkg.Box[int]` name `Reader`, `Base` and `Box`.
Interface unions, approximations and predeclared constraint terms such as
`comparable` are omitted. These are syntax facts; they do not resolve a name's
binding or decide whether a user-defined type implements an interface.

Anonymous struct members use dotted containers. In
`type Config struct { Server struct { Host string } }`, `Host` has container
`Config.Server`; its container range covers the `Server` field declaration.
Package-level `var cfg struct { Debug bool }` gives `Debug` container `cfg` and a
container range covering the variable spec. Grouped names produce sibling
containers. By default, local variables and fields without a named syntax
owner are omitted.

To include fields in anonymous types such as `[]struct { X int }{}`, set
`AllowAnonymousContainer` on the Go field rules before compiling the program.

```go
rules := grammars.DeclarationRules(*entry)
for i := range rules {
    if rules[i].Kind == "field" {
        rules[i].AllowAnonymousContainer = true
    }
}
```

Pass these rules to `gotreesitter.WithDeclarationRules`. When no named owner
matches, `Container` stays empty and `ContainerStartByte` and `ContainerEndByte`
cover the enclosing `struct` type. Use the file and this range to distinguish
fields in different anonymous types. Named owners keep their original ranges.

For Go, `Signatures` has one entry per function declaration, receiver method and interface
method. It preserves declaration/name ranges and receiver, type parameter,
parameter and result slices. A method's container is its receiver's base type;
`func (l *List[T]) Push` has container `List`. An interface method uses its
interface's container. Function literals and function types have no signatures.

Each `ParameterFact` preserves the exact source type text and byte range. Grouped
names (`a, b int`) share the declaration and type ranges; unnamed parameters and
results have empty names and zero name ranges. A single result type uses its type
range as the declaration range. `Variadic` records `...T`; `Type` and its range
cover `T`, while the declaration range includes the ellipsis. `Pointer` is set
only for pointer receivers. Type constraints are preserved as written.

`CallArguments` reports direct arguments in source order, with a zero-based
`Index`, a normalized `Kind`, the real `NodeType`, and the argument's range.
`CallStartByte` and `CallEndByte` equal the corresponding `CallRef` range even
when `FactCalls` is off. Ordinary call arguments join exactly one call. JavaScript,
TypeScript and TSX constructor arguments use the `new_expression` range as
their call range. They join a `CallRef` only when `FactConstructorCalls` is
selected. A zero-argument call or
constructor has no argument entries. Nested calls have their own ranges and
argument lists.
For `args...`, `Spread` is true, the range includes the ellipsis and `NodeType`
is `variadic_argument`; `Kind` classifies the wrapped expression.

Grammar rows own the normalized kinds: `identifier`, `selector`, `call`,
`composite_literal`, `func_literal`, `literal`, `unary`, `binary`, `index`, `slice`,
`type_assertion`, `parenthesized`, `type`, `keyword`, and `other`. Python uses
`keyword` for `name=value`, without classifying the value separately. Type
operands in Go `make`
and `new` use `type`; numeric, string, raw string, rune, boolean and nil nodes
use `literal`. Unsupported grammar symbols or fields drop the affected rule.
No types, bindings or cross-file relationships are inferred.

Each option replaces earlier rows for the same kind. Without the corresponding
bit, no rules are retained, instructions compiled, or extraction pass added.
`ExtractInto` clears and reuses the outer result slices. Signature parameter
slices are freshly allocated on each extraction; clearing old signatures releases
their nested slices. Results share the destination's outer storage, so copy them
before extracting again if they need to survive. Go, Python, JavaScript,
TypeScript and TSX supply rows. Unsupported languages return no rows.
`Shape` is set only on type declarations; member modifiers are not recorded.


### Python

`grammars.DetectLanguage("main.py")` supplies all three row sets.

- `Declarations` covers module and class-body assignments, annotations, tuple/list
  unpacking, starred targets and assignment chains of up to three targets.
  Module names are `variable`; class-body names are `field`; classes are `type`
  with shape `class`; class-body functions are `method`. Nested class containers
  use dotted names. Python has no constant facts. `_`, attribute/subscript
  targets, augmented assignments, locals, conditional bindings and classes
  nested in functions have no declaration facts.
- `Signatures` covers every `def`, including async and decorated declarations.
  Methods in supported module/class scopes name their class container; other
  functions have no container. `self` and `cls` remain parameters. `*args` and
  `**kw` set `Variadic` and keep their stars in `Name`; annotations fill `Type`.
  Defaults and decorators are omitted. `/` and bare `*` separators are skipped;
  a return annotation is the single result.
- `CallArguments` includes `keyword` for `name=value`. `*x` and `**x` set
  `Spread`, retain the wrapper node/range and classify the operand. A bare
  generator expression without an argument-list node has no argument entries.

### JavaScript

`grammars.DetectLanguage("main.js")` supplies all three row sets.

- `Declarations` covers program-level and exported `const`, `let` and `var`
  names, named classes, and public/private class fields and methods.
  Object and array patterns emit one fact per bound name. For example,
  `const { x: [first = fallback], ...rest } = input` declares `first` and `rest`.
  Both facts span the declarator and each has its own name range.
  `const` uses `constant`; `let` and `var` use `variable`; classes use `type`
  with shape `class`. Members name their class container. Static methods,
  getters and setters remain `method` with empty `Shape`.
- `Signatures` covers program-level function/generator declarations, named class
  methods and program-level `const` bindings of arrow/function/generator values.
  Single arrow parameters, defaults and rest are supported. Destructured
  parameters use the pattern text as `Name`; all types remain empty.
- `CallArguments` covers ordinary and optional calls and standalone constructor
  arguments. Select `FactConstructorCalls` to join constructor arguments to
  entries in `Calls` by their full site range. Spread keeps its full wrapper range. Unmapped expressions use
  `other`, including a constructor used as an argument.

Local and conditional bindings, class expressions,
computed members, object-literal methods, unbound function expressions and
nested function declarations have no matching declaration/signature rows.
Static/getter/setter modifiers, defaults and decorators are not recorded.

### TypeScript and TSX

`grammars.DetectLanguage("main.ts")` and `"main.tsx"` supply rows for all three
kinds, with the same shapes in both grammars.

`Declarations` covers program-level bindings (including `export` and `declare`).
Object and array binding patterns follow the JavaScript rules above.
`const` bindings have kind `constant`; `let` and `var` bindings have kind
`variable`. Classes and abstract classes have kind `type` and shape `class`,
interfaces `interface`, `type X = ...` aliases `alias`, and enums `enum`.
Members carry the owner as `Container`: class fields (`field`), methods, getters,
setters, overload signatures and abstract methods (`method`), interface
properties (`field`) and methods (`method`), and enum members (`constant`).
`interface A extends B, ns.C<T>` emits kind `embed` facts named `B` and `C`
with container `A`; they share the `extends` clause range. Locals, namespaces,
class expressions, computed member names and constructor
parameter properties (`constructor(public x: T)`) have no declaration facts,
though the constructor signature still includes the parameter.

For a binding, class field or interface property with an explicit annotation,
`DeclarationFact.Type` preserves the written type and `[TypeStartByte, TypeEndByte)`
selects it in the source. For example, `items?: Item[]` yields `Item[]`.
An unannotated declaration keeps an empty type and zero offsets, even when
its initializer contains a type assertion or a function signature.
An annotation on a destructuring pattern describes the whole pattern.
Each bound name keeps an empty type and zero offsets.

`Signatures` covers function and generator declarations, overload and `declare`
function signatures, class methods and interface methods, and arrow or function
expressions bound by a program-level `const` (the fact spans the declarator).
`Type` is the annotation without the colon; an unannotated parameter has an
empty `Type` and zero type ranges. `Optional` is set only for TypeScript `?`.
A parameter written `x?: T` sets `Optional`;
a default value (`x = 1`) does not. `...rest: T[]` sets `Variadic`. A
destructured or `this` parameter is kept with an empty `Name`. Type parameters
use their `extends` constraint as `Type`. Call and construct signatures, function
types and object-literal methods have no signatures. Named nested functions and
local class methods do have signatures; class-expression methods carry no
container. TSX uses the same rows but excludes angle-bracket assertions, which
conflict with JSX. JSX arguments keep their real node types and use `other`.

For TypeScript and TSX class methods, `SignatureFact.Modifiers` lists the explicit
`public`, `protected`, `private`, `static`, `abstract`, `override` and `async`
modifiers in source order. Each entry holds the keyword text, the grammar node
type (`accessibility_modifier` for the three access keywords) and a half-open byte
range. For example, `override run() {}` has one modifier, while `override() {}`
has none. `get`, `set`, the generator `*` and `readonly` are not recorded.
Interface methods, object-literal methods and functions have no modifiers.
Modifiers are syntax only: `override` does not identify the base method.

`CallArguments` covers `call_expression` arguments. Type arguments (`f<T>(x)`)
and tagged templates are not value arguments. Select `FactConstructorCalls`
to emit `new` expressions as `CallRef`s with kind `constructor`. A static
dotted target supplies the final name and receiver. A computed target supplies
only the site. Constructor arguments use that same range with either selection.
`spread_element` sets `Spread`.
Besides the Go kinds, `object` and `array` literals use `composite_literal`,
`as`, `satisfies` and `<T>x` use `type_assertion`, and `new X()` uses `call`.


### Declaration headers

Given a declaration node, use `grammars.HeaderRange(node, tree.Language())`
to obtain its half-open byte range and points. Slice `tree.Source()` with the
returned byte offsets to preserve the original formatting. An exported function
includes its export prefix, and a decorated Python definition includes its
decorators and header colon. An initialized binding ends before the assignment
operator. A Go struct or interface header ends before its opening brace.

The helper uses the grammar's direct body field for other languages. It returns
`ok == false` when it cannot identify a header boundary.

Call `ExtractInto` to reuse fact storage across trees:

```go
var reusable gotreesitter.FactSet
program.ExtractInto(tree, &reusable)
```

Consume or clone the results before the next extraction replaces them.
Use a separate destination for each concurrent extraction.
Assign `gotreesitter.FactSet{}` to release retained storage.

The compiled program extracts definitions, calls, heritage edges, and imports
during one tree traversal. The individual `ExtractDefinitionSpans`,
`ExtractCalls`, `ExtractHeritage`, and `ExtractImports` APIs remain available.

Definitions and calls cover Go, Java, Python, Starlark, JavaScript,
TypeScript and TSX. Heritage covers Java, Python, JavaScript, TypeScript and
TSX. `ExtractImports` covers Go, Java, Python and Starlark only. Unsupported
languages return no facts.

## Taproot DSL harness

The `taproot` package is a small front-end harness for grammargen-backed
DSLs. It caches generated or blob-loaded languages, parses source, returns a
`Walker` with common CST helpers, and reports syntax errors while still
returning the partial root for diagnostics:

```go
root, walker, err := taproot.ParseFromBlob("dsl", blob, buildGrammar, src)
if err != nil {
    fmt.Println(err)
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

Multi-pattern queries generate one struct per pattern with `MatchPatternN` conversion helpers.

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

It supports static (`#set! injection.language "javascript"`) and dynamic (`@injection.language` capture) language detection, recursive nested injections, and incremental reparse with child tree reuse.

## Source rewriting

Collect source-level edits and apply them atomically, producing `InputEdit` records for incremental reparse:

```go
rw := gotreesitter.NewRewriter(src)
rw.Replace(funcNameNode, []byte("newName"))
rw.InsertBefore(bodyNode, []byte("// added\n"))
rw.Delete(unusedNode)

newSrc, _ := rw.ApplyToTree(tree)
newTree, _ := parser.ParseIncremental(newSrc, tree)
```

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

Release the old tree and the new tree once each. On `internal/ccore`, the new
tree owns independent `*Node` views while sharing immutable underlying subtrees
safely by reference. Do not mutate or release the old tree concurrently while
`ParseIncremental` is reading it.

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

Parse reuse does not guarantee absolute `O(edit)` work. Length or point changes
also require `Tree.Edit` to update coordinates in affected trailing subtrees.
Same-length edits with unchanged points avoid that shift.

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

UTF-16 byte input states its byte order explicitly:

```go
tree, _ := parser.ParseUTF16Bytes(buf, gotreesitter.UTF16LittleEndian)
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

`TreeCursor` maintains an explicit `(node, childIndex)` frame stack. Parent, child, and sibling movement run in amortized O(1). The cursor builds each parent's child list once and allocates no public `*Node` until `CurrentNode` is called. Reuse one cursor with `Reset` or `ResetTree` to keep a traversal free of allocations.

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
