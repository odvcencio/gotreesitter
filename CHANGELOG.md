# Changelog

All notable changes to this project are documented in this file.

This project follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html)
for tags and release notes. See [docs/versioning.md](docs/versioning.md) for the
`v1.x` compatibility policy, grammar update policy, and independent grammar-blob
versioning.

## [Unreleased]

### Upgrade notes

- **75 functions `Register<Name>Support` are gone from `grammars/runtime`**, such as `RegisterJsonSupport` and `RegisterZigSupport`. These grammars need only their table, so the functions registered nothing that a parse used. Delete the call; `LoadLanguage` works without it. Grammars with a scanner, such as Python, keep theirs.
- **115 scanner types are no longer exported from `grammars/runtime`**, such as `BashExternalScanner` and `HtmlExternalScanner`. To get a scanner, call `LookupExternalScanner("bash")`, or load the grammar with `LoadLanguage`, which attaches its scanner. `PythonExternalScanner`, `MarkdownExternalScanner`, `CppExternalScanner` and `GoExternalScanner` stay.
- **`RegisterExternalLexStates`, `LookupExternalLexStates`, `RegisterReservedWords`, `LookupReservedWords` and `ReservedWordTable` are gone from `grammars` and `grammars/runtime`**, and so are the flags `-lexstates-only` and `-reservedwords-only` of `cmd/ts2go`. A grammar file holds its external-scanner states and its reserved words itself, since `v0.7.0` and `v0.6.0`, and the loader always preferred those, so the checked-in copies had no effect. If you have a grammar file that is older than that, write it again with `ts2go`.
- **An injection leaves out the text of the content node's named children,** as in Neovim. This changes the result of your own injection query only if its `@injection.content` node has named children. If their text belongs to the embedded code, add `(#set! injection.include-children)` to the pattern. The bundled queries have it where they need it.
- **A language name that an injection query captures comes before the one that its pattern sets,** as in Neovim and in tree-sitter's own highlighter. Until now `(#set! injection.language "name")` won over the capture `@injection.language`. This changes only patterns that have both.
- **`Node.Symbol` returns one symbol for each node type, as in C.** A grammar can have several symbols for one node type, as 143 of the 206 grammars do, and a node had any of them. A comparison with `Language.SymbolByName` then missed nodes: in tree-sitter's own `parser.c` it found none of the 606 nodes of the type `call_expression`. The new `Node.GrammarSymbol` returns the symbol of the rule that made the node. `Language.SymbolForName(name, named)` is new too and finds a node type or a token, as in C; `Language.SymbolByName` prefers a named node type to a token of the same name, and both to a hidden rule. `Language.QuerySymbolByName`, `PublicSymbol` and `PublicSymbolForNamedness` are gone. See the [migration guide](docs/v1-migration.md#symbols-parse-states-and-the-match-limit-after-v100-rc4).
- **`Node.ParseState` returns the state before the node, as in C,** and the new `Node.NextParseState` the one after it. `ParseState` used to return the state after the node, and `PreGotoState`, which is gone, the one before it. Where the tree holds no state for a node, both return 65535, as in C, and no longer 0.
- **`QueryCursor.SetMatchLimit` is now `SetMaxMatches`.** It limits the matches that the cursor returns. C's function with the old name limits the matches in progress: with a limit of 3, the query `(number) @n` finds all ten numbers of a JSON list in C, and it found three here.
- The environment variables `GOTREESITTER_GRAMMAR_COMPACT` and `GOTREESITTER_GRAMMAR_STRING_INTERN_LIMIT` have no effect any more. They controlled a step that shared equal strings and merged lexer transitions after a grammar was decoded. The grammar files are compact already, so the step changed nothing in any of the 206 grammars. Without it a grammar loads in about 5% less time (median of 14).
- **13 optional scanner methods are gone from the scanner types in `grammars/runtime`**, such as `SupportsPackedGSSVersionOrder` and `SupportsIncrementalReuseFromErrorTree`. Only the parser engine that `v1.0.0-rc.1` replaced read them, so a scanner of your own can drop them too. [external-scanners.md](docs/external-scanners.md#optional-capability-methods) lists the five that `cmd/scannercert` still reads.
- `grammars.OutlineTier`, `OutlineCensusRow` and `OutlineCensusResult` are gone. They belonged to a test of this repository.
- **25 methods that combined several options, or took UTF-16 text as bytes, are gone**, such as `Parser.ParseIncrementalStrict`, `Parser.ParseIncrementalWithTokenSourceProfiled` and `ParserPool.ParseUTF16Bytes`. Call `ParseWith` or `ParseWithStrict` with the options `WithOldTree`, `WithTokenSource` and `WithProfiling`. If your UTF-16 text comes as bytes, call `DecodeUTF16Bytes` first. [v1-migration.md](docs/v1-migration.md#replacing-the-combined-parse-methods-after-v100-rc4) shows the calls before and after. The 159 public projects that we checked use none of these methods.
- Some leftovers of the old parser engine are gone from the public API: `Language.LexAsciiTable`, `KeywordLexAsciiTable` and `LexModeStarts`, `RunExternalScanner` (call `lang.ExternalScanner.Scan`), `ExternalSymbolResolver` (read `lang.ExternalSymbols` and `lang.SymbolNames`), `ExternalScannerState`, and the fields `IncrementalParseProfile.ReuseCursorNanos` and `Token.ExternalScannerStartByte`, which were always 0.
- **Seven hand-written lexers are gone**: `New<Name>TokenSource` and `New<Name>TokenSourceOrEOF` for `Authzed`, `C`, `Generic`, `HTML`, `Java`, `Lua` and `Toml`, with their types such as `JavaTokenSource`, and `RegisterAuthzedSupport`, `RegisterCSupport`, `RegisterJavaSupport` and `TokenSourceFactory` in `grammars/runtime`. Call `Parser.Parse` instead of `ParseWithTokenSource` with such a lexer. `LangEntry.Parse` already used the grammar's tables for these languages, so its trees do not change. `NewGoTokenSource` stays, and so does the field `LangEntry.TokenSourceFactory` for entries that you register; it is nil for every built-in language. See [v1-migration.md](docs/v1-migration.md#9-hand-written-lexers-after-v100-rc4).
- **`NewQuery` compiles a query as tree-sitter does in C.** Some forms that only this module accepted are errors now: a predicate behind the parentheses of its pattern, as in `(identifier) @id (#eq? @id "x")`, a node type without parentheses, an operator of `#count?` without quotes, a token that the grammar does not have, and the same capture tested in two branches of an alternation. [Adapting queries](docs/v1-migration.md#adapting-queries-after-v100-rc4) shows what to write instead. The bundled queries find the same matches as before. `Pattern`, `QueryStep`, `Query.StepIsDefinite`, `ValidateQueryPatterns`, `PatternIssue`, `PatternIssueKind` and `PatternIssueImpossibleChild` are gone, and `Query.IsPatternGuaranteedAtStep` takes a byte offset in the query.
- **The tags of 17 languages changed**: Apex, Arduino, C, C#, C++, CUDA, GLSL, HLSL, Java, JavaScript, Mojo, Objective-C, Python, Rust, Starlark, TSX and TypeScript. A member function of a C++ class is `definition.method`; it was `definition.function`. Namespaces and modules are `definition.module`, function-like macros `definition.macro`, a C# struct is `definition.struct`, and the class after `new` is `reference.class`. File outlines take their symbols from these tags.
- **The released programs need macOS 12 or Linux 3.2, or a newer version of these.** They needed macOS 10.15 or Linux 2.6.32 before. The archives and the packages for npm and Python are now built with Go 1.26, because Go 1.22 no longer gets security fixes. On an older system, build the program with an older Go version: Go 1.22 still works.
- The checked-in build-time profile for Go's profile-guided optimization, `cmd/parity_report/parity_report.pgo`, and the tool that made it, `cmd/pgo_repdriver`, are gone. The profile is of July 2026 and of the old parser. Of the 1,316 functions of this module that it names, 26 still exist, and they had 1% of its time, so a build with it gained nothing. If you pass this file to `-pgo`, drop the flag or use a CPU profile of your own program.
- **`QueryCapture.TextOverride` is gone.** Call `capture.Text(source)`: it returns the text that a `#strip!` or `#offset!` directive left, and the text of the node if there is no directive, as before.
- **`Node.Edit` is gone. Delete the call:** `Tree.Edit` also moves the nodes that you hold, so C's `ts_node_edit` has no counterpart here. A `Node.Edit` after `Tree.Edit`, as programs ported from C make it, moved all nodes of the tree a second time, and the next `ParseIncremental` reused nothing. See the [upgrade guide](docs/v1-migration.md#11-nodeedit-and-newtree-after-v100-rc4).
- **`NewTree` is gone.** It made a tree from a node of another one; the constructors of nodes went in `v1.0.0-rc.1`. Parse the text to get a tree.
- **`Language.SymbolNames` and `SymbolMetadata[i].Name` hold the names that C reports.** They used to spell a question mark as `\?`, so a node of the type `?` had the name `\?` in them. If your code removes that backslash, it no longer has to. If you fill in a `Language` yourself, write the plain name. Grammar files keep the old spelling, so you do not have to write them again.
- **YAML has new symbol numbers.** Its tables now equal those of the pinned `parser.c`: they come from the upstream grammar and from the table builder that all other generated grammars use. Trees, node names and fields stay the same, so nothing changes for code that looks symbols up by name. `grammargen.YAMLCoreGrammar` is gone; call `YAMLGrammar`.
- **`grammargen` has one table builder, the port of the tree-sitter generator.** The tables of your own grammar now equal those that `tree-sitter generate` v0.27.1 writes, and the build takes less time: 5.4 s instead of 97.8 s for 26 upstream grammars. 29 option fields of `Grammar` that tuned the old builder are gone, such as `EnableLRSplitting`, `BinaryRepeatMode` and `TableBuilder`: delete the lines that set them. A conflict that the grammar neither resolves nor declares is now an error, as in tree-sitter; the old builder picked one reading without a word. `Normalize`, `ConflictDiag`, `GenerateReport.Conflicts` and `YAMLCoreGrammar` are gone too, and so are `-lr-split`, `-table-builder` and `doctor -conflicts` of `cmd/grammargen`. Grammar files of earlier versions still load. [The migration guide](docs/v1-migration.md#10-one-table-builder-in-grammargen-after-v100-rc4) has the steps and the full list.
- **The parse and lexer tables of `Language` are private, as in C.** Of its 43 fields 15 stay: the names, the counts, the metadata and the scanner. Gone are fields such as `ParseTable`, `LexStates` and `ReservedWords`, nine types such as `LexState`, `ParseAction` and `Lexer`, and the functions that take a grammar file apart, such as `UnwrapLanguageBlobVersionHeader` and `RepairNoLookaheadLexModes`. **If your code reads or writes a `Language` with `encoding/gob` or `encoding/json`, call `LoadLanguage` and `EncodeLanguageBlob` instead.** Such code still compiles, but the tables are missing, and `Parse` or `LoadLanguage` returns an error. The [upgrade guide](docs/v1-migration.md#12-the-tables-of-language-after-v100-rc4) has a replacement for each name.
- **`Tree.RetryStopReason`, the field of `ParseRuntime` with the same name, and four stop reasons are gone:** `ParseStopNoStacksAlive`, `ParseStopStackDepthLimit`, `ParseStopReuseBudget` and `ParseStopInvariantViolation`. Only the parser that `v1.0.0-rc.1` replaced could report them. Delete the checks. `Tree.ParseStopReason` tells when a timeout or a cancellation ended a parse, also in a `ParserPool`, whose documentation said otherwise.
- **`QueryCursor.SetByteRange` and `SetPointRange` return false, as in C, when the range ends before it starts.** They used to keep the old range without a word. Your calls stay as they are; an interface that lists one of these methods needs the result `bool`.
- `grammargen` has one name for each grammar: `JavaScriptGrammar`, `TypeScriptGrammar` and `TSXGrammar`. `JSGrammar`, `JSXGrammar`, `JavascriptGrammar`, `TSGrammar`, `TypescriptGrammar` and `TsxGrammar` returned the same three. The names of the command (`js`, `jsx`, `ts`) stay.
- `SymbolMetadata.GeneratedRepeatAux` is gone. It marked the helper symbols of repetitions, and nothing read it.
- `overlay.Options` and `overlay.NewWithOptions` are gone; call `overlay.New()`. Every tree of a view is the tree of a fresh parse now, so the only option, `FreshParse`, changed nothing any more.

### Performance

- **An edit in a file without a syntax error no longer goes through the whole file.** `ParseIncremental` starts next to the change and stops as soon as the rest of the old tree fits again. In a file of 137 KiB, an edit that leaves the code valid takes 0.03 ms instead of 1.2 ms (median of 49 languages; plain C takes 1.5 ms). In Python it takes 0.07 ms instead of 27 ms, in Bash 0.03 ms instead of 26 ms. While a file has a syntax error, edits go through the whole file as before, and the edit that repairs it starts again from the last valid tree. For this, the parser notes where it may start again: a full parse takes about 3% longer, and a tree needs about 0.02 bytes more for each byte of text. The counters `TokensConsumed`, `ReusedSubtrees` and `ReusedBytes` of such an edit describe this shorter way, so they differ from C's.
- Programs that import `grammars` start with less. They allocate 508 KiB in 1,960 allocations at start instead of 1,155 KiB in 4,125, keep 377 KiB instead of 879 KiB, and are 512 KB smaller. The WASM runtime is 629 KB smaller. Each grammar registered a record of its C lexer that no parse ever read; the records are gone.
- The highlight query of each grammar is in the module once, as a `.scm` file in `grammars/internal/highlightqueries`. It was there three times, in two lists of all languages and in the package of the grammar. The module is 1.0 MB smaller, and the first lookup of a language allocates 0.28 MB instead of 0.41 MB. The queries did not change.
- `LangEntry.Parse` takes less time for a short C, C++, Java or Authzed file: 2.8 µs instead of 4.0 µs for one line of C, and 3.1 µs instead of 6.6 µs for one of Authzed. It made a hand-written lexer for each parse, which the parse did not read. Without these lexers, a stripped program that imports `grammars` is 238 KB smaller, and the WASM runtime is 439 KB smaller.
- External scanners skip a blank or a comment character, and mark the end of a token, in about half the time. This shows in files with many of them: a COBOL copybook of 2.4 KB parses in 25 µs instead of 35 µs, and a Python file of 2.8 KB with many comments in 205 µs instead of 303 µs.
- The text inside `<script>` and `<style>`, comments, and the text and CDATA sections of XML are read in one go instead of character by character. Vue files parse in 15% less time, XML files in 9% less, and Astro, HTML and Svelte files in 4 to 5% less. Angular and Blade files, which hold little text of this kind, take as long as before.
- A highlight query after an edit takes 20 to 39% less time (median 27%) and 13 to 41% less memory on the ten files measured. Highlighting a parsed tree with a `Highlighter` takes 18 to 36% less time on the same files (median 23%). A pattern that looks at one node only, such as `(identifier) @variable`, no longer keeps a match state, and the query looks up the position of such a node without a copy. A `Node` takes 64 bytes instead of 80.
- `Highlighter` parses a code block in a Markdown file again only if its text is new since the last call. A keystroke, which is a reparse and a highlight, takes 0.72 of the time in 24 files with code blocks (median; best 0.45). It keeps the highlights of the last call for this, and a copy of the text of the blocks.
- reStructuredText, HTML, Svelte and Vue files parse in less time: about 55%, 30%, 25% and 20% less in one file of each. Their scanners went through a list for every character or every tag name; now they look it up.
- Many languages with an external scanner parse in less time: 11% less in Angular, 8% in Blade, 7% in HTML and Org, 6% in XML, 5% in Python and Vue, 4% in Astro and Svelte, 3% in Bash, JavaScript and Starlark, and 2% in YAML. C++, which seldom calls its scanner, takes as long as before. A call of the scanner costs less, and the parser no longer restores the state of the scanner after a failed scan that has left it as it was. A scanner says that it does so with the method `PreservesStateOnScanFailure`. 41 of the 118 shipped scanners have it, and the parser now relies on it in scanners of your own too: see "Optional capability methods" in `docs/external-scanners.md`.
- The highlight query of HTML takes a fifth to two fifths of the time it took: 1.8 ms instead of 10.2 ms after an edit in a 38 KB page. In Angular, Astro, Blade, Svelte and Vue it takes 0.21 to 0.32 of the time. These queries have 13 patterns for the text of an element that differ only in capture names and predicates. Such patterns now share their match states instead of having one set each.
- `InjectionParser.ParseIncremental` needs memory in proportion to the depth of nested injections, and no longer to its square. At a depth of 200 it allocates 0.96 MB instead of 5.1 MB.
- An edit that changes most of the tree takes less time. After such a reparse the parser went through all new nodes several times to find out who uses them; it now does so once, and the new tree lies in memory in the order in which it was built. In a Haskell file of 137 KiB, where every edit rebuilds the tree, an edit takes 43 ms instead of 66 ms.
- An edit no longer checks the tables of the grammar again when it finds no pooled parser. Go drops pooled parsers after two garbage collections, so this could hit any keystroke. Such an edit now takes 0.06 ms instead of 0.93 ms in C++, 0.09 instead of 1.22 ms in SQL, 0.08 instead of 0.81 ms in Swift and 0.04 instead of 0.29 ms in TypeScript.
- Loaded grammars need less memory, most of all those with many letters in their identifiers. After a first parse Swift holds 12 MB instead of 51 MB, Kotlin 9 MB instead of 15 MB, and C++ 12 MB instead of 18 MB. Swift loads in 15 ms instead of 29 ms, and its first parse takes 9 ms instead of 20 ms. The lexer states of a grammar now share their character sets, and the parser no longer keeps a second copy of them.
- A tree of a short file takes less memory. For 801 real files under 2 KB the mean goes from 123 KB to 58 KB (plain C: 42 KB), and for 936 files of 2 to 8 KB from 186 KB to 135 KB (124 KB). All 2,227 files that were measured take 1.04 times the memory of plain C together, where they took 1.28 times. A page now holds 256 nodes instead of 1,024. Parse time stays the same.
- An open quote no longer makes the parse time grow with the square of the text behind it. The parser reads that text both as a string and as code, and it compared each step with thousands of versions of the parse that had already ended. An Elixir file of 140 KB with an open quote parses in 59 ms instead of 283 ms, and one of 561 KB in 0.25 s instead of 3.8 s. Plain C takes 112 ms and 1.3 s.
- A query makes a `Node` for what it captures and for nothing else. It used to make the parents of each captured node and their other children too. On the same ten files this takes another 8 to 41% off the highlight query after an edit (median 23%), 4 to 37% off the edit (median 12%) and 14 to 79% off the memory that both allocate.
- A highlight query takes another 9% less time (median of 38 files in 23 languages, 2 to 17%). It no longer stops at each hidden node, such as the parts of a long list, and it takes the lock of the tree a few times in all instead of once for each match that needs a new `Node`.
- Loops over the children of a node are faster. The first pass through a tree with `Child` or `NamedChild` takes about 40% less time and one with `NextSibling` 55% less (median of six files). When the nodes exist already, `NamedChild` takes a tenth of the time, `Children` 30% and `NextSibling` 40%. In a long list without hidden nodes, such as the children of an `ERROR` node, each call used to start at the first child: a loop over 20,000 children took 3 s and takes 1.3 ms now.
- `Tree.Edit` takes less than half the time (38 to 69% less on 16 files, median 56%). It writes the change into the tree when no other tree shares the nodes on the path to it, as C does. It used to copy that path on every edit and left the old nodes for the next parse to free. The edit, the reparse and the release of the old tree together take 9% less time (median). To get this, release the old tree before the next `Edit`. While another tree shares the nodes, the first `Edit` copies them, as before, and later edits write into the copy. In 56 grammars, such as JSON, the first edit after a parse also copies them if it replaces text within a line and keeps its length, because the next parse may return the tree from before the edit.
- Queries on different trees no longer slow each other down through a shared counter. With eight goroutines that each run a highlight query on a tree of their own, a query takes 12 to 25% less time (two runs, under different load).
- `Node.Type` takes 0.57 times as long as before (median of 14 files, 0.50 to 0.77). It returns the name from the table of the grammar and no longer looks for a `\?` in it on each call.
- A parse reads the memory-budget variable and the process-heap ceiling of the environment once each. It made 6 to 11 such reads, each behind a lock that all parses of the process share. With eight goroutines, an edit of a small JSON file takes about 10% less time; a single goroutine gains nothing measurable on files of 10 KB and more.
- The WASM runtime returns the results of `open`, `update`, `query`, `queryDocument` and `highlight` much faster. They cross to JavaScript as one JSON string; before, Go set each property with a call of their own. An `update` takes 0.20 to 0.30 times as long as before on seven files of 20 to 145 KB (median 0.23, in Node 26): 51 ms instead of 226 ms for a Go file of 140 KB with 11,119 highlights. The results are the same.
- **The WASM runtime can highlight only the visible text.** The new call `highlightDocument(documentID, start16, end16)` returns the highlights of a part of an open document, and `open` and `update` leave their lists empty with `{highlights: false, tags: false}` as the last argument. A keystroke in a Go file of 140 KB then takes 2 ms instead of 33 ms. In seven files it takes 0.05 to 0.21 of the time (median 0.15).
- `ParseIncrementalUTF16` and its variants reuse the old tree. Before, they parsed the whole text again. The WASM runtime does this at every keystroke. They convert only the changed part of the text to UTF-8, if you record the edit and pass a new slice. One edit with its reparse takes 0.01 to 0.15 times as long as before on the ten files measured (11 to 145 KB, median 0.04): 21 µs instead of 1.0 ms in a TypeScript file of 20 KB.
- A UTF-16 tree needs less memory, because its table of offsets lists only the characters that are not ASCII. For a TypeScript file of 20 KB it holds 202 KB less, and a reparse after an edit allocates 25 KB instead of 233 KB.
- Grammar files that `grammargen`, `ts2go` and `EncodeLanguageBlob` write are smaller and load faster. They now have the format of the built-in grammars. The files of 16 grammars together take 1.2 MB instead of 2.3 MB and load in 75 ms instead of 288 ms. Files from earlier versions still load, but versions before `v1.0.0-rc.3` cannot read the new ones.

### Added

- **Thirteen lookups that tree-sitter's C library has and this module did not.** `Node` has `NextNamedSibling`, `PrevNamedSibling`, `FirstChildForByte`, `FirstNamedChildForByte`, `ChildByFieldID`, `FieldNameForNamedChild`, `ChildWithDescendant` and `DescendantCount`. `TreeCursor` has `GotoDescendant` and `CurrentDescendantIndex`. `Tree.IncludedRanges` returns the parts of the text that a tree was parsed from. `QueryCursor` has `SetContainingByteRange` and `SetContainingPointRange`: they leave out a match that does not lie in the range as a whole, for example a class around the lines on the screen.
- `Language.NextState` returns the parse state after a symbol, and `Query.CaptureQuantifierForID` how many nodes a match has for a capture.
- `gotreesitter version` prints the release, the commit, the Go version and the platform of the program. The flags `-version` and `--version` do the same.
- Crystal, jq, Prolog, Verilog, WebAssembly text and Wolfram have a full highlight query. The query of their grammar repository colored one or two kinds of text, such as numbers, and left comments and strings plain.
- **`Highlighter` colors the code in web pages.** `<script>` and `<style>` in HTML, Angular, Astro, Blade, Svelte and Vue get the colors of JavaScript, TypeScript, JSON, CSS, SCSS or Less, by their `lang` or `type` attribute. So do the expressions in Astro, Svelte and Vue templates and the code at the top of an Astro file. Before, all of this was plain text. The first page with a script loads the JavaScript grammar. Call `RegisterHighlighterInjection` to change what a language does.
- **`Highlighter` colors templates.** ERB, PHP, Twig and Liquid files get the colors of their HTML; ERB, EEx and HEEx files those of the Ruby or Elixir code in them; templ and Liquid files those of their scripts and styles; and PHP heredocs those of the language that their end mark names, such as `SQL`. PHP code in a Markdown fence gets its colors without a `<?php` too. In 60 ERB files the share of the text with a color rises from 4 to 68%, and in 32 Liquid files from 31 to 72%. The HTML of a template is one document, and so is the Ruby code of an ERB file. An edit parses that document again as a whole: a keystroke in an ERB file of 57 KB takes about 8 ms.
- **`Highlighter` colors code inside of embedded code,** down to ten levels: a script in the HTML of an ERB file or of a Markdown fence, or the shell commands of a Dockerfile in a Markdown fence. Before, it stopped at the first level.
- Injection queries can use `(#set! injection.combined)`, which makes one document of all matches of a pattern, `(#set! injection.self)` and `(#set! injection.parent)`. This holds for `InjectionParser` and `RegisterHighlighterInjection`.
- More queries written for Neovim compile. New are `#not-lua-match?`, `#contains?` and `#not-contains?`, which look for a plain text, and `(#set! @capture key value)`. Such a `#set!` belongs to one capture, so `SetValues` and highlight priorities ignore it. Of nvim-treesitter's 189 highlight queries for languages of this module, 176 compile instead of 163.
- A Markdown code fence can name its language by a file extension, such as `kt`, `cs`, `jsx`, `hs` or `tf`. Such code used to stay plain.
- **Tags find calls in 25 more languages**, among them Bash, Dart, Kotlin, Lua, OCaml, PHP, PowerShell, Ruby, Scala, SQL and Swift. They had definitions only. They also find more definitions: Kotlin classes without a body, `class A::B`, operators and setters in Ruby, `init` in Swift, `const` and `factory` constructors in Dart, functions and records in Teal. Elixir's `def`, `defp` and `defmodule` no longer count as calls.
- `grammargen` names every conflict that a grammar neither resolves nor declares in one error. The generator of tree-sitter stops at the first, so a grammar with 20 of them took 20 builds.

### Fixed

- `ParseRuntime.NodesAllocated` and `ArenaBytesAllocated`, and the same numbers in `IncrementalParseProfile`, are real again. Since `v1.0.0-rc.1` every finished parse reported 1 node and 336 bytes. One typed character in a 1 MB Go file makes 19 nodes; parsing the file makes 535,415. A parse that is cancelled before its first step reports no work; it used to repeat the numbers of an earlier parse. If the parser gives an incremental parse up and parses the whole text again, the counts now tell of both.
- **If the tree that `ParseIncremental` returns has no error, it is the tree of a fresh parse, whatever the edits before.** The parser used to take parts of the old tree as C does, and that is not always exact. An edit that repairs a syntax error could give another tree (1 of 620 random repairs in files of all 206 languages): in Rust, a `/` that was typed in front of the last `}` of a function and deleted again could take the `expression_statement` from the `if` above it. So could an edit of valid text in eleven languages, most often in the inline text of Markdown (1 of 56 random edits) and in reStructuredText (1 of 190), and a line break that was typed or deleted behind a token, most often in F# (112 of 1,248) and in Meson (70 of 4,631). While the text has a syntax error, the tree is the one of C's incremental parse, as before.
- Several edits before one reparse, one of them in text that another has just written, no longer cost a parse of the whole text.
- The scanners of templ and Agda hid a part of their state from the parser, so there too an edit of valid text could give another tree than a fresh parse: 1 of 240 random edits in templ, and 1 of 1,700 in Agda. They remember something that they do not save with a token, so the parser now reads such a file again as a whole. A keystroke takes 0.017 ms instead of 0.010 ms in a typical templ file, and 0.046 ms instead of 0.019 ms in a typical Agda file.
- `HighlightRange.PatternIndex`, the same field of `UTF16HighlightRange` and `patternIndex` in the browser runtime name the pattern that gave the range its capture. They were always 0. Two ranges that touch and have the same capture now stay apart when they come from different patterns.
- After `Tree.Release`, `Node.Parent` returns nil, as the other methods of a node do. It used to return the old parent.
- A file no longer comes back without a tree because its scanner has more state than it can save. In a Terraform file with 16 blocks, one extra `}` at the start was enough. Other examples are Python code with more than 511 indentation levels, and F# or Starlark code with a line that is indented by 256 columns. The parse ended with the error `core parse stopped: external scanner checkpoint incomplete`. It now goes on with the part of the state that the scanner saves, so the tree is the one that C gives.
- Broken YAML code such as `l`, a line break and `e: ,` gets the C parser's tree. One parse can finish more than one tree there. As in C, the tree with fewer errors now wins; before, the longer one won.
- The text of a Markdown file has colors: bold, italic and struck-out text, code, links, images, HTML and character references, also in headings, lists, quotes and tables, and the YAML or TOML at the top. Before, only headings, list marks and code blocks had them. The first `Highlight` of a file takes longer (4.2 times in the median of 24 files; 12 ms for one of 29 KB); a keystroke does not, because `Highlighter` keeps the parts whose text did not change.
- Code in a Markdown list or quote is parsed without the indentation and the `>` of its container. In 26,653 Markdown files, 6,132 code blocks are in a list or quote; 1,550 of them had a syntax error, now 1,188 do, about as many as when the code is parsed alone (1,186). For YAML it is 7 of 106 instead of 51. The highlighter colors such code as it does outside of a container.
- `Language.SymbolByName` and `TokenSymbolsByName` find names that contain a question mark. In 90 grammars they found no symbol for tokens such as `?`, `??` or `?.`, and for `?.` in TypeScript and TSX and `?` in Dart they returned a symbol that no node has. JavaScript no longer has a symbol `?.`: C has none, and no node had it.
- **jq code with a pipe after an assignment or a comma has the right tree again.** Since `v0.59.0`, `.a |= . + 1 | .b` was read as `.a |= (. + 1 | .b)`, and `a, b | c` as `a, (b | c)`. Now the pipe is the outer operator, as in jq, in the C parser and up to `v0.58.0`. Of the 766 programs in jq's own test files, 30 had a wrong tree; now none has.
- In VHDL, `CopyRightNotice` is an identifier, and an unfinished raw string of Nushell, such as `""r'`, gives the C parser's tree. Two scanners found words or strings that the C scanners never find.
- The SQL scanner uses the token numbers of the language that it was loaded for. It used to look up the built-in SQL grammar for every token. A program that loaded only `sql.bin`, with `grammarruntime.LoadLanguage`, got an error instead of a tree unless it also called `RegisterBlob`. On Windows each lookup allocated memory: a parse of 8 KB made about 2,000 allocations, and now makes fewer than 40.
- `gotreesitter.LoadLanguage` gives the same tables as `grammars.LoadLanguage`. In 39 shipped grammars, among them C#, Dart, Lua, OCaml, PHP, Ruby, Rust and Scala, it did not know which parser states read no token: those at the end of a comment or another extra that is a rule of its own. So the token after a comment could become a syntax error, as in 91 of 120 Rust files and 104 of 120 Lua files, and an edit went through the whole text again. The same held for other files that `ts2go` converts, for `taproot`, and for the command-line tool with `-blob`. Languages from the `grammars` package did not have this problem.
- A reparse without an edit never allocates. For a language with an external scanner it could, at a random call: the Go runtime built the cache of a type assertion, up to three times for each type of scanner in the program.
- The bundled highlight queries of Arduino and SCSS include those of C++ and CSS, which they only add to. In the sample files the share of the text that gets a color rises from 3% to 97% for Arduino and from 53% to 92% for SCSS.
- Clojure, Devicetree, DOT, GLSL, go.mod, Pkl, PromQL and WGSL files have more colors. Their bundled queries left names, keywords, strings or operators plain; the new ones come from nvim-treesitter. In the sample files the share of the text with a color of its own rises, for example from 37 to 100% in go.mod files and from 52 to 82% in Clojure.
- `QueryCursor.NextCapture` no longer returns a node that no pattern matches. In a Caddyfile, `(directive (keyword) @k) @d` also returned a block such as `@m { … }` that has no keyword.
- `Rewriter.Replace`, `InsertBefore`, `InsertAfter` and `Delete` no longer write at the start of the file when they get a nil node, such as the result of a lookup that found nothing, or a node of a released tree. `Apply` and `ApplyToTree` now return an error for such a call and change nothing.
- The tables of the hand-written lexers no longer leak when a grammar is purged and loaded again: about 3.7 MiB per cycle for C, 18.5 MiB for C++ and 2.2 MiB for Java. Go's lexer now keeps its tables on the `*Language`, so `PurgeEmbeddedLanguageCache()`, `UnloadEmbeddedLanguage()`, size-limit eviction and idle-TTL eviction release them, and the others are gone.
- Shell code has colors in the files that run it: `RUN` and `CMD` lines and `RUN` heredocs of a Dockerfile, the commands of an Earthfile, the recipes of a justfile (or the language of its `#!` line), and `run`, `script`, `before_script` and `after_script` in YAML, the keys of GitHub Actions and GitLab CI.
- A deadline or a cancelled context ends a build with the tree-sitter table builder of `grammargen`. `GenerateLanguageWithContext` and `GenerateLanguageAndBlobWithContext` looked at their context only before and after such a build. For a grammar of 93 KB made to be hard to build, that was 13 seconds; now the build ends within 20 ms.
- `grammargen` now always emits the separate error-recovery lex mode (`LexModes[0]`) with non-initial fixed terminals, mirroring `C/parser.c`, so missing-token recovery after multi-child reductions recognizes closing punctuation like `)` without widening normal parse states ([#2132](https://github.com/odvcencio/gotreesitter/issues/2132)).
- Tags name what is called and what is defined. In Apex, Java, Mojo, Python and Starlark, `obj.run()` also counted as a call of `obj`, and in Rust `m::run()` as a call of `m`. In C and the six languages related to it, each use of `struct S` counted as a definition of `S`. C# had no calls, and a method that returns `Uri` got a second definition named `Uri`. Now tagged as well: in C and C++, functions that return a pointer; in C++, methods defined outside their class, destructors, operators and calls with template arguments; in JavaScript and TypeScript, arrow functions and generators; and type aliases, records, modules and macros in the languages that have them.
- TypeScript and TSX now accept contextual `as` and `satisfies` variable bindings immediately after `let` (e.g. `let as = 1;`, `let satisfies = 1;`, `for (let as of xs) {}`), while preserving `as`/`satisfies` expressions and static `{lexical_declaration, primary_expression}` precedence ([#2120](https://github.com/odvcencio/gotreesitter/issues/2120)).
- `HasChanges` after `Tree.Edit` marks the nodes that C marks in two more cases: after an edit that reaches past the end of the text, and in the tree of embedded code after an edit in front of it. An edit that ends before it starts, or that makes the text longer than 4 GiB, no longer moves nodes.
- `ParseIncremental` of a whole text no longer uses the tree that `InjectionParser` made of a piece at its start. The result lost the rest of the text.
- A parser with only empty included ranges reads nothing, as in C. It used to read the whole text: while the script of a page was empty, a JavaScript parser returned a tree of the page. An empty range behind the others now also counts for the end of the tree. `Parser.IncludedRanges` returns the ranges as they were set; it used to leave out empty ones and to join two that touch.
- A query for a node finds that node, also when a hidden rule of the grammar has the same name. In Prolog, `(end)` matched every node of a file. In Swift and MATLAB, `(_expression)` found nothing.
- A grammar whose tokens all come from its external scanner recovers from syntax errors as in C, also when `grammargen` builds its tables with the tree-sitter builder or `ts2go` converts them. The lexer of such a grammar starts in a state that accepts the end anywhere in the text, and both lost that. Of the 206 grammars only YAML is of this kind, and its tables were right.
- The public fields and interface methods have documentation, in `go doc` and on pkg.go.dev. The generator of the public files used to drop all of it. The description of `Outliner.DefinitionKinds` is up to date again: a Go outline has types too.

## [1.0.0-rc.4] - 2026-12-22

### Highlights

- **2.8×–8.7× faster cold first-use highlighting & viewport range highlighting ([#2131](https://github.com/odvcencio/gotreesitter/issues/2131), [#2139](https://github.com/odvcencio/gotreesitter/pull/2139), [#2141](https://github.com/odvcencio/gotreesitter/pull/2141))**: From process start to highlights (`GOMAXPROCS=1`), Swift drops 456 ms → 54 ms (peak RSS 124 MB → 66 MB), C# 219 ms → 25 ms, TypeScript 56 ms → 10.5 ms, Rust 52 ms → 9.7 ms, Bash 45 ms → 13.2 ms, and Go 13.9 ms → 4.9 ms; new `Highlighter.HighlightTreeRange` and `HighlightTreeRangeUTF16` highlight an 8 KB viewport of a 177 KB Go file in 0.4 ms instead of 9 ms.
- **3.0×–4.6× faster post-edit highlighting, 3× smaller small trees, & faster external scanners ([#2133](https://github.com/odvcencio/gotreesitter/pull/2133), [#2136](https://github.com/odvcencio/gotreesitter/pull/2136), [#2138](https://github.com/odvcencio/gotreesitter/pull/2138), [#2141](https://github.com/odvcencio/gotreesitter/pull/2141))**: Single-walk query cursor and on-demand node refresh cut a 140 KB Go keystroke from 20 ms / 37,481 allocs to 4.5 ms / 546 allocs; 1 KB Go trees drop 328 KB → 110 KB; 100k-item position lookups drop 28 ms → 2 µs (0 allocs); and external scanners drop 8 KB HTML/Bash allocations from 12,215/5,479 to 14/11 while caching the current character (-27% Bash parse time).
- **Full `gotreesitter_no_copyleft` exclusion, plain-C benchmarks, & expanded C parity ([#2134](https://github.com/odvcencio/gotreesitter/pull/2134), [#2135](https://github.com/odvcencio/gotreesitter/pull/2135), [#2140](https://github.com/odvcencio/gotreesitter/pull/2140), [#2141](https://github.com/odvcencio/gotreesitter/pull/2141))**: Copyleft-free builds omit all tables, queries, and sources for caddy, disassembly, jq, and nim; the benchmark harness adds a plain-C baseline across 38 files; and CI now verifies 52-step C edit sessions (`TestParityEditSession`) and C descendant-lookup parity (`TestParityDescendantLookups`).

### Upgrade notes

- **`Node` must not be copied by value.** A `Node` now holds an atomic pointer to its children, so `go vet` reports code such as `n := *node`. Keep the `*Node` that the API returns.
- `GOTREESITTER_GRAMMAR_TRANSITION_INTERN_LIMIT` has no effect any more. The grammar loader no longer keeps a pool of lexer transition lists, so there is nothing to limit.
- **For an empty range, `DescendantForByteRange`, `DescendantForPointRange` and their named and UTF-16 variants now return the node that C returns.** It can be a larger node than before, because C goes into a hidden node that ends or begins at that place. In the `just` sample, for example, bytes 11 to 11 give the `recipe_body` and no longer its `text`. To get the smallest node at an offset, call `NodeAtByte` or `NamedNodeAtByte`; their results have not changed.
- **Multi-stack iteration counter fields changed from `uint64` to `int`.** Callers that assign those public parse-profile counter fields to `uint64` variables or depend on their `uint64` type must adapt to `int` ([#2128](https://github.com/odvcencio/gotreesitter/pull/2128)).

### Performance

- The first highlight in a process is 2.8 to 8.7 times faster across the 10 programming languages measured ([#2131](https://github.com/odvcencio/gotreesitter/issues/2131)). From nothing loaded to the highlights of a short file (`GOMAXPROCS=1`), Swift takes 54 ms instead of 456 ms (peak RSS 66 MB instead of 124 MB), C# 25 ms instead of 219 ms, TypeScript 10.5 ms instead of 56 ms, Rust 9.7 ms instead of 52 ms, Bash 13.2 ms instead of 45 ms, and Go 4.9 ms instead of 13.9 ms. Query analysis now runs one pattern at a time on demand (skipping cache builds entirely when no rootless start or parent-child pattern needs one), and grammar loading, validation, table preparation, config hashing, and highlight-registry startup avoid redundant scans, copies, and allocations.
- A highlight query after an edit runs 3.0 to 4.6 times faster on the four files measured. On a 140 KB Go file, one keystroke (the edit, the reparse and the highlight query) takes 4.5 ms instead of 20 ms and makes 546 allocations instead of 37,481; on a 32 KB Elixir file it takes 6 ms instead of 18 ms. The query cursor now goes through the tree in one walk and works out a node's field, siblings and position only when a pattern asks for them. Results, their order and the work counters are unchanged.
- Finding a node by its position no longer reads every child of a long list. In a JSON array of 100,000 items, `NodeAtByte`, `DescendantForByteRange` and `DescendantForPointRange` take 2 µs instead of 28 ms and allocate nothing. A `TreeCursor` that jumps into that array with `GotoFirstChildForByte` and then steps to a sibling takes 0.04 ms instead of 17 ms.
- A tree of a short file takes a third of the memory it took. The tree of a 1 KB Go file holds 110 KB instead of 328 KB, and that of a 4.5 KB file 211 KB instead of 341 KB. In a language whose scanner saves state, such as Python, HTML or YAML, a few lines hold 115 KB instead of 390 KB. Nodes are now kept in pages of 1,024 instead of 4,096, so a small tree leaves less of its last page empty. Large trees and parse times change little.
- External scanners look at a character without decoding it each time: the lexer keeps the current character, as C does. Over the 118 languages with a scanner, a file of about 8 KB parses in 5% less time on average, a Bash file in 27% less, and HTML, JavaScript, Ruby and TypeScript files in 8% less. An edit in a 20 KB Python file takes 19 µs instead of 26 µs.
- The first highlight query on the tree of a small file takes 4 to 25% less time and allocates 28 to 58% less (measured on Bash, CSS, JSON and Swift samples of 2.0 to 2.5 KB). A query that ran to its end now leaves its buffers to the next one.
- `Tree.Edit` no longer visits the nodes that a caller has read. A node is brought up to date when it is next read. On the Elixir file, an edit after a highlight query takes 0.01 ms instead of 0.55 ms.
- Incremental parsing no longer scans the grammar's tables on every edit. The scan came in with [#2021](https://github.com/odvcencio/gotreesitter/pull/2021), so `v1.0.0-rc.3` has it. It answers a question about the grammar alone, so it now runs once. The scan added a fixed time to each edit, about 0.13 ms for SQL and 0.03 ms for Rust, whatever the size of the file.
- External scanners no longer allocate memory each time the parser calls them. A parse of 8 KB made 12,215 allocations in HTML and 5,479 in Bash, and now makes 14 and 11. It takes about 27% less time in HTML, 26% less in Bash and 36% less in Astro and Angular. Agda, Blade, Crystal, Haskell, Nim, PureScript, Scala, Svelte, TLA+, Typst, Vue, XML and YAML no longer allocate on each call either.

### Added

- `Highlighter.HighlightTreeRange` and `HighlightTreeRangeUTF16` highlight a part of a parsed tree, such as the lines that an editor shows. The result is that of the whole document, cut at both ends of the range. For 8 KB in the middle of a 177 KB Go file they take 0.4 ms, where the whole file takes 9 ms.
- A comparison with plain C on 38 files. The nightly cliff report compared gotreesitter only with C called through its Go binding (CGo), which takes about twice as long as a C program for the same parse. It now times a parse and a keystroke in gotreesitter, the CGo binding, and a plain C program. A keystroke is a one-byte edit of a tree that a highlight query has read, the reparse, and the highlight query on the new tree. `BenchmarkRuntimes` in `cgo_harness` does the same for one file. See [docs/benchmarks.md](docs/benchmarks.md#two-c-baselines).
- `TestParityEditSession` in `cgo_harness`, comparing 52-step incremental edit sessions and changed ranges against pinned C in smoke and exhaustive CI shards ([#2140](https://github.com/odvcencio/gotreesitter/pull/2140)), and `TestParityDescendantLookups`, verifying byte- and point-range descendant lookups against pinned C ([#2141](https://github.com/odvcencio/gotreesitter/pull/2141)).
- Multi-stack iteration counters exposed on public parse profiles to distinguish multi-stack parser work ([#2128](https://github.com/odvcencio/gotreesitter/pull/2128)).

### Changed

- **`gotreesitter_no_copyleft` builds hold nothing of the four copyleft grammars**: the tag used to drop caddy, disassembly, jq, and nim from the registry and to leave out their scanners, but their compiled tables and highlight queries stayed in the binary, and so did the jq grammar source in `grammargen`. All of it is now left out, also with `grammar_set_core` and `grammar_subset`. Release binaries use this tag. Under the tag, `grammars.CaddyLanguage()`, `DisassemblyLanguage()`, `JqLanguage()`, and `NimLanguage()` now panic unless the program imports the standalone `grammars/<name>` package.
- Restored the D13 tuned top-50 speed gate in `docs/roadmap.md` and `docs/v1-design.md` ([#2137](https://github.com/odvcencio/gotreesitter/pull/2137)), retired 199 unused files and A0 census manifests ([#2140](https://github.com/odvcencio/gotreesitter/pull/2140)), and clarified retired issue #454 evidence and Rust CLI version requirements ([#2130](https://github.com/odvcencio/gotreesitter/pull/2130)).

### Fixed

- A standalone `grammars/<name>` package now loads beside the aggregate `grammars` package in a build whose catalog leaves that grammar out. With `-tags grammar_set_core`, for example, `grammars/jq` used to panic.
- Hardened parser, lexer, and query validation: validated keyword lexer tables, bounded integer conversions, isolated injected highlight queries by language, propagated work and memory limits to child parsers, handled empty included ranges, rejected symbol-table sentinel overflow, and used unsigned bounds checks on 32-bit platforms ([#2128](https://github.com/odvcencio/gotreesitter/pull/2128)).
- Rejected malformed or oversized regex and grammar inputs in `grammargen`, preserved reserved-word declarations during JavaScript grammar import, and flagged incomplete scanner checkpoints when serialization truncates or exceeds limits ([#2129](https://github.com/odvcencio/gotreesitter/pull/2129)).

### Evidence

- Pull requests included since `v1.0.0-rc.3`: [#2128](https://github.com/odvcencio/gotreesitter/pull/2128), [#2129](https://github.com/odvcencio/gotreesitter/pull/2129), [#2130](https://github.com/odvcencio/gotreesitter/pull/2130), [#2133](https://github.com/odvcencio/gotreesitter/pull/2133), [#2134](https://github.com/odvcencio/gotreesitter/pull/2134), [#2135](https://github.com/odvcencio/gotreesitter/pull/2135), [#2136](https://github.com/odvcencio/gotreesitter/pull/2136), [#2137](https://github.com/odvcencio/gotreesitter/pull/2137), [#2138](https://github.com/odvcencio/gotreesitter/pull/2138), [#2139](https://github.com/odvcencio/gotreesitter/pull/2139), [#2140](https://github.com/odvcencio/gotreesitter/pull/2140), [#2141](https://github.com/odvcencio/gotreesitter/pull/2141).
- Release gate & receipt verification: `cmd/releasegate` (`policy-facts.json`, Arbiter `.github/policy/release.arb`), Ed25519 receipt `hypha-receipt:2026-12-22:v1-0-0-rc-4`, and manual `ci [tier: heavy]` workflow run on the `v1.0.0-rc.4` candidate commit on `main`.

## [1.0.0-rc.3] - 2026-12-20

### Highlights

- **GTSV3 structured grammar blobs (`-51.5%`) & `0/206` stale blobs**: All 206 shipped grammar blobs plus `grammars/lean/lean.bin` pack to **7.57 MiB** total (`178` fresh `ts2go`, `28` `grammargen`-owned), with `python` moved to `internal/tablebuild` and `206/206` (`100%`) `ErrReuse` certification ([#1968](https://github.com/odvcencio/gotreesitter/pull/1968), [#1969](https://github.com/odvcencio/gotreesitter/pull/1969), [#1976](https://github.com/odvcencio/gotreesitter/pull/1976), [#2116](https://github.com/odvcencio/gotreesitter/pull/2116), [#2119](https://github.com/odvcencio/gotreesitter/pull/2119)).
- **Persistent `gotreesitter serve` worker, `overlay`, & multi-platform packaging**: NDJSON stdio worker (`serve` protocol v1), layered `overlay` views, standalone `TagsQuery()` across all 206 grammar packages, 6-platform npm, 8-target PyPI wheels, Rust `gotreesitter-cli`, and browser WASM packages (`@m31labs/gotreesitter-wasm`) wired into `release.yml` ([#1953](https://github.com/odvcencio/gotreesitter/pull/1953), [#1955](https://github.com/odvcencio/gotreesitter/pull/1955), [#1956](https://github.com/odvcencio/gotreesitter/pull/1956), [#1958](https://github.com/odvcencio/gotreesitter/pull/1958), [#2075](https://github.com/odvcencio/gotreesitter/pull/2075), [#2122](https://github.com/odvcencio/gotreesitter/pull/2122)).
- **Release governance, scanner safety & C-parity verification**: Live Ed25519 Hyphae release-receipt verification (`cmd/releasegate`), `CheckpointIncomplete()` fail-closed handling across `pythonruntime` and 16 stateful scanners, D8 error-split C-oracle replay (`internal/d8replay`), and cross-tool hardening ([#2121](https://github.com/odvcencio/gotreesitter/pull/2121), [#2122](https://github.com/odvcencio/gotreesitter/pull/2122), [#2123](https://github.com/odvcencio/gotreesitter/pull/2123), [#2124](https://github.com/odvcencio/gotreesitter/pull/2124), [#2125](https://github.com/odvcencio/gotreesitter/pull/2125), [#2126](https://github.com/odvcencio/gotreesitter/pull/2126)).

### Upgrade notes

- **Syntax-fact extraction moved to Canopy (`#2109`)**: `FactProgram`, `FactSet`, `FactKind`, `DeclarationRule`/`DeclarationFact`, `SignatureRule`/`SignatureFact`, `CallArgumentRule`/`CallArgumentFact`, `ExtractDefinitionSpans`, `ExtractCalls`, `ExtractHeritage`, `EnclosingDefinition`, `Tree.EnclosingDefinition`, `ExtractImports*`, and `grammars.{DeclarationRules,SignatureRules,CallArgumentRules}` moved to [`m31labs.dev/canopy/pkg/facts`](https://github.com/odvcencio/canopy/tree/main/pkg/facts). Import `m31labs.dev/canopy/pkg/facts` instead.
- **`taproot` stopped-early parses return `ErrParseStoppedEarly` (`#2035`)**: `taproot.Parse`, `taproot.ParseFromBlob`, `taproot/walk.ParseWithLanguage`, and `taproot/walk.ParseFromBlob` now return a nil root/Walker and an error matching `gotreesitter.ErrParseStoppedEarly` when a parse stops early; check with `errors.Is` before using the root.
- **`QueryCursor.NextCapture` emits captures in document order (`#2098`)**: Captures are now yielded in document order across matches (matching C's `ts_query_cursor_next_capture`). To preserve match-grouped order, iterate `NextMatch` and loop over each match's captures.
- **Read-only `LangEntry` returned by `grammars` lookups (`#2091`)**: `DetectLanguage`, `DetectLanguageByName`, and `DetectLanguageByShebang` return shared read-only entries. To modify a registration, copy the entry, replace `Extensions`/`Shebangs`, and call `Register`.

### Added

- `cmd/releasegate`: live offline Ed25519 Hyphae release-receipt verifier against pinned `productionAuthorizedSignerKeys` and local `-sign-receipt` CLI, plus `package-artifacts.yml` wired into `release.yml` with browser WASM packaging (`wasm/npm/pack.mjs --with-grammars`) and dynamic copyleft blob exclusion ([#2122](https://github.com/odvcencio/gotreesitter/pull/2122)).
- `internal/d8replay`: D8 error-split replay harness and live pinned-C admission fuzz verification across `roottest/admission`, `cgo_harness`, and `scripts/run_v1_invariant_sessions.sh` ([#2121](https://github.com/odvcencio/gotreesitter/pull/2121)).
- Canopy (`m31labs.dev/canopy/pkg/facts`): TypeScript and TSX declaration
  facts expose the written type and its byte range for annotated bindings,
  class fields and interface properties ([#2106](https://github.com/odvcencio/gotreesitter/pull/2106)).
  These declaration facts were removed from `gotreesitter` (see Removed below)
  and are no longer part of `gotreesitter`.

- `overlay` package: layered views of a set of parsed documents. `Fork` gives each worker its own view without copying trees; a changed file is re-parsed incrementally from the base tree; `ChangedRanges` reports where tokens or structure differ. `Parent`, `ChangedSince`, `ChangedRangesSince`, and `Flatten` expose a layer's lineage so a coordinator can compare a worker's view with an ancestor, merge its changes, and promote the result to a new root layer. See the API guide. `Options.FreshParse` (via `NewWithOptions`) parses changed files in full so a tree depends only on its bytes and language, and `Document(name)` returns the visible document (bytes, language and token source) without parsing for promotion ([#2075](https://github.com/odvcencio/gotreesitter/pull/2075)).
- **GTSV3 structured grammar blob format (`-51.5%` blob size)**: Added
  adaptive, deterministic structured encoding (`GTSV3\x00\x00\x01`,
  `internal/engine/language_blob_v3.go`) and `cmd/repack_blobs` (verifying
  table-for-table equality and `bind.ConfigHash` invariance), repacking all 206
  shipped blobs plus `grammars/lean/lean.bin` to **7.57 MiB** total.
  `LoadLanguage` decodes GTSV3 first and falls back to legacy `GTSBLOB\x00`/gob
  ([#2119](https://github.com/odvcencio/gotreesitter/pull/2119)).
- `grammars`: `python` is now owned via `internal/tablebuild`
  (`GrammarMaintenanceOwn`: 27 → 28; `ts2go`: 179 → 178) with PEP 696 type
  parameter defaults ([#2116](https://github.com/odvcencio/gotreesitter/pull/2116)).
- `grammars`: `DetectLanguage` supports multi-dot Linguist extensions (up to
  four dot-suffixes, longest-first, registered extensions before Linguist)
  ([#2113](https://github.com/odvcencio/gotreesitter/pull/2113)).
- Canopy (`m31labs.dev/canopy/pkg/facts`): TypeScript and TSX class method
  signatures expose their explicit modifiers: `SignatureFact.Modifiers`
  lists `ModifierFact` entries (keyword text, node type and byte range) in
  source order, selected by the new `SignatureRule.ModifierNodeTypes` in
  Canopy ([#2084](https://github.com/odvcencio/gotreesitter/pull/2084)).
  `SignatureRule`/`SignatureFact` were removed from `gotreesitter` (see
  Removed below) and are not part of `gotreesitter`.
- `gotreesitter serve`: persistent NDJSON stdio worker implementing
  [serve protocol v1](cmd/gotreesitter/serve-protocol.md) (`ping`, `languages`,
  `open`, `edit`, `close`, `parse`, `query`, `grep`, `highlight`, `tags`,
  `outline`, `shutdown`) with cached incremental trees per document ID and
  `-blob <path>` support ([#1953](https://github.com/odvcencio/gotreesitter/pull/1953)).
- `gotreesitter parse`, `query`, and `grep` accept `-blob <path>` for custom
  compiled `.bin` grammar blobs; `gotreesitter grep` supports recursive
  directory traversal (skipping `.git`, `node_modules`, `vendor`, and binary
  files) and `-json` NDJSON match output
  ([#1953](https://github.com/odvcencio/gotreesitter/pull/1953)).
- `gotreesitter query -batch` reuses a parser and query across documents.
  It reads JSON strings from stdin and writes one JSON result per document
  in input order. The Node and Python batch clients use
  [batch query protocol v1](npm/batch-protocol.md)
  ([#1949](https://github.com/odvcencio/gotreesitter/pull/1949)).
- `cmd/tsquery` now supports custom grammars outside the built-in registry via
  `-blob <path>` (validating queries against a compiled `.bin` grammar blob
  loaded with `gotreesitter.LoadLanguage`) and `-no-validate` (explicitly
  skipping grammar validation when no blob is on disk). Pass exactly one of
  `-lang`, `-blob`, or `-no-validate`
  ([#1951](https://github.com/odvcencio/gotreesitter/issues/1951),
  [#1952](https://github.com/odvcencio/gotreesitter/pull/1952)).
- Standalone `TagsQuery() string` exported from all 206 `grammars/<name>`
  packages via `cmd/gen_grammar_packages`, matching
  `grammars.ResolveTagsQuery` 206/206 without importing the full `grammars`
  catalog ([#1956](https://github.com/odvcencio/gotreesitter/pull/1956)).
- Prebuilt browser WebAssembly npm packaging (`@m31labs/gotreesitter-wasm`,
  plus optional `@m31labs/gotreesitter-grammars`) under `wasm/npm/` with typed
  ESM/TypeScript helpers (`init`, `loadLanguage`, `parse`, `query`, `highlight`,
  `tags`) ([#1955](https://github.com/odvcencio/gotreesitter/pull/1955)).
- Multi-platform packaging and distribution infrastructure:
  - 6-platform npm package (`@m31labs/gotreesitter` with persistent `Client`,
    ESM/CJS entrypoints, and TypeScript declarations) under `npm/`,
  - 8-target PyPI platform wheel builder (`python/pack_wheels.py`) and updated
    `gotreesitter` Python client (`Client` persistent worker + one-shot helpers)
    under `python/`,
  - Rust `gotreesitter-cli` crate under `rust/` with persistent `Client::serve()`
    / `Session`, `Client::from_env()`, and full `serve` v1 method coverage,
  - Release asset packager (`scripts/pack_release_assets.mjs`) emitting 6 native
    CLI bundles, `wasip1/wasm`, `SHA256SUMS`, Homebrew formula (`gotreesitter.rb`),
    and Scoop manifest (`gotreesitter.json`), wired into
    `.github/workflows/package-artifacts.yml`,
  - Shell installer (`scripts/install.sh`), PowerShell installer
    (`scripts/install.ps1`), offline `FROM scratch` `Dockerfile`, offline
    `flake.nix`, reusable `.github/actions/setup-gotreesitter/action.yml`, and
    [docs/distribution.md](docs/distribution.md)
    ([#1958](https://github.com/odvcencio/gotreesitter/pull/1958),
    [#1959](https://github.com/odvcencio/gotreesitter/pull/1959),
    [#1960](https://github.com/odvcencio/gotreesitter/pull/1960)).

### Removed

- Moved syntax-fact and code-understanding extraction (`FactProgram`,
  `FactSet`, `FactKind`, `DeclarationRule`/`DeclarationFact`,
  `SignatureRule`/`SignatureFact`, `CallArgumentRule`/`CallArgumentFact`,
  `ExtractDefinitionSpans`, `ExtractCalls`, `ExtractHeritage`,
  `EnclosingDefinition`, `Tree.EnclosingDefinition`, `ExtractImports*`,
  `internal/declarationfacts`, `internal/syntaxfacts`, and
  `grammars.{DeclarationRules,SignatureRules,CallArgumentRules}`) out of
  `gotreesitter` to
  [`m31labs.dev/canopy/pkg/facts`](https://github.com/odvcencio/canopy/tree/main/pkg/facts)
  ([canopy#40](https://github.com/odvcencio/canopy/pull/40),
  [#2109](https://github.com/odvcencio/gotreesitter/pull/2109)).

### Changed

- Documentation: retired pages for removed code, fixed stale paths, and added
  doc comments for undocumented API ([#1991](https://github.com/odvcencio/gotreesitter/pull/1991)).
- **Behaviour change:** `QueryCursor.NextCapture` now returns captures in
  document order across matches, by start byte and then pattern index, as
  C's `ts_query_cursor_next_capture` returns them. It checks predicates on
  the captures a match holds when a capture is returned; a match that
  fails is dropped, captures already returned from it stay returned, and
  `NextCapture` can therefore return nothing for a match that `NextMatch`
  returns (text predicates follow the C bindings here). It skips captures
  outside the cursor's byte or point range, while `NextMatch` is
  unchanged. One node can be returned more than once: each match that
  captures it returns it, including matches that never finish. Matches
  that split from one match after the node was returned share that
  return, so a node can also come back fewer times than `NextMatch`
  matches hold it. `NextMatch` after
  `NextCapture` skips the matches `NextCapture` started, which differs
  from C. With `SetMatchLimit`, each match counts once on its first
  capture that passes the predicates, even when that capture is disabled
  or removed by a directive, and the stream ends at the first capture of
  the match after the limit, so later captures of matches already counted
  are not returned and `NextCapture` and `NextMatch` can return different
  sets. `NextCapture` no longer buffers a match's captures and, for a
  pattern without directives, allocates nothing per capture. To keep the
  old order, call `NextMatch` and loop over each match's captures; see
  `docs/v1-migration.md`
  ([#2098](https://github.com/odvcencio/gotreesitter/pull/2098)).
- `grammars`: `DetectLanguage`, `DetectLanguageByName` and
  `DetectLanguageByShebang` return a shared read-only entry; an entry
  held across a later `Register` of the same name keeps the old
  registration. To change a registration, copy the entry, replace (do
  not write into) its `Extensions` or `Shebangs` slice, and call
  `Register` ([#2091](https://github.com/odvcencio/gotreesitter/pull/2091)).
- Documentation: correct ErrReuse and ownership counts, replace dead code
  references, and record the recent fixes
  ([#1995](https://github.com/odvcencio/gotreesitter/pull/1995)).
- **Breaking (taproot):** `taproot.Parse`, `taproot.ParseFromBlob`,
  `taproot/walk.ParseWithLanguage`, and `taproot/walk.ParseFromBlob` no
  longer return a root/Walker for a stopped-early parse. Such a parse
  returns a nil root, a nil Walker, and an error matching
  `gotreesitter.ErrParseStoppedEarly`; check it with `errors.Is` before
  using the root. Completed parses are unchanged, including returning
  root and Walker with a syntax error for error/missing nodes. See
  `docs/v1-migration.md` ([#2035](https://github.com/odvcencio/gotreesitter/pull/2035)).
- `grep`: In an S-expression pattern's replace template only, `@name`
  is substituted when the whole capture-name run after `@` is a capture name.
  Otherwise, the longest prefix that ends just before a `.` or `-` and is a capture name
  is substituted, and the rest stays literal.
  `$name` is no longer substituted in those templates
  ([#2070](https://github.com/odvcencio/gotreesitter/pull/2070)).
- `tsquery` generator: It returns an error for an empty capture name.
  It returns an error for whitespace other than space, tab, CR and LF,
  and for a top-level field name that does not start with an ASCII letter or underscore.
  It also reports an unexpected character and a duplicate generated field name as errors.
  It now collects a capture that follows a top-level `*`, `+` or `?`
  ([#2070](https://github.com/odvcencio/gotreesitter/pull/2070)).
- Lua patterns in `#lua-match?`: inside a character class `%b`, `%f` and `%0`-`%9`
  are literal characters, and ranges and literal `-` follow Lua 5.1's rule;
  `%0` outside a class is rejected
  ([#2070](https://github.com/odvcencio/gotreesitter/pull/2070)).
- Lua patterns in `#lua-match?`: a class range that ends in a non-ASCII character and is followed by `-` and another class character (for example `[a-ã-à]`) returns an error instead of matching a different set. Ranges such as `[a-ã]` and `[a-zà-ÿ]` are unchanged
  ([#2074](https://github.com/odvcencio/gotreesitter/pull/2074)).
- `grammargen.ImportGrammarJSON` and `ImportGrammarJS` select C-compatible
  parse actions for a grammar named `go`, so an imported copy of the pinned
  tree-sitter-go grammar gives `type_identifier` for the type argument of
  `new(T)` and `make(T, n)`, as the C parser does. Shipped blobs do not
  change ([#2066](https://github.com/odvcencio/gotreesitter/pull/2066)).
- Reduce first-query setup work by batching grammar hashing and reusing
  storage for equivalent parser states
  ([#1949](https://github.com/odvcencio/gotreesitter/pull/1949)).
- Certified `ErrReuse` (mode bit `64`) across all 43 remaining grammars
  (`163/206 -> 206/206`, `100.0%`), including all top-50 (`50/50`) and top-100
  (`100/100`) grammars, verified against pinned C tree-sitter 0.27.1
  ([#1968](https://github.com/odvcencio/gotreesitter/pull/1968),
  [#1972](https://github.com/odvcencio/gotreesitter/pull/1972),
  [#1974](https://github.com/odvcencio/gotreesitter/pull/1974),
  [#1976](https://github.com/odvcencio/gotreesitter/pull/1976)).
- Refreshed all 75 stale `ts2go`-owned grammar blobs from their pinned
  `grammars/languages.lock` commits (`75 -> 0` stale blobs; `179` fresh
  `ts2go` + `27` `grammargen`-owned = `206/206` fresh), regenerating their
  `.lexx` exact-lexer records and recertifying every refreshed grammar against
  pinned C ([#1969](https://github.com/odvcencio/gotreesitter/pull/1969),
  [#1971](https://github.com/odvcencio/gotreesitter/pull/1971)).

### Fixed

- `grammars` & `grammargen`: `pythonruntime` and 16 stateful 1024-byte-capped scanners (`agda`, `bash`, `caddy`, `elm`, `firrtl`, `fsharp`, `hack`, `hcl`, `ocaml`, `org`, `php`, `pug`, `r`, `ruby`, `sql`, `xml`) now report `CheckpointIncomplete()` on truncation/overflow, fixing `TestParityPythonDerivedScannerIncremental/{mojo,starlark}`; `grammargen/export_grammarjson.go` preserves authored rule order and validates `RuleOrder`/`Rules` consistency; `grammars/registry.go` replaces normalized aliases on extension registration and resolves mixed-case registered names; and 148 obsolete `graduation_known_differences.txt` entries are retired ([#2123](https://github.com/odvcencio/gotreesitter/pull/2123)).
- `internal/ccore/certgen`: reject non-array JSON and records missing `BlobSHA256`, and tighten `fuzz_issues.py` and `require_test_passes.py` guards ([#2121](https://github.com/odvcencio/gotreesitter/pull/2121)).
- CLI, `grep`, `taproot`, `wasm`, `overlay`, `corpuscheck`, `cmd/benchgate`, `cmd/parity_report`, `cmd/scannercert`, and scripts: UTF-8 rune-boundary `computeByteEdit` and `serveDoc.lang` pinning in `gotreesitter serve`, `grep` placeholder/`$NAME`/nil-resolver/trailing-garbage checks, `taproot` corrupt-blob cache-poison fix, WASM `1.0.0-rc.3` version & `errorOffset` reporting, `overlay` `pendingReleases`/`parentNotified` race fix and 32-bit bounds, `corpuscheck` per-case errors and panic recovery, `cmd/benchgate` presence and positive→zero handling, `cmd/parity_report` strict stop-early checks, Bash 3.2 portability, and expanded `staticcheck` coverage ([#2122](https://github.com/odvcencio/gotreesitter/pull/2122), [#2124](https://github.com/odvcencio/gotreesitter/pull/2124), [#2125](https://github.com/odvcencio/gotreesitter/pull/2125)).
- Language clients: hardened Node (`timeoutMs`, late-timeout & worker output preservation), Python (broken-pipe reset & fd-leak fix), and Rust (`Session::request` reports child `Exit` status and stderr on `BrokenPipe` instead of `Io`, serialized Unix test-stub startup with `ETXTBSY` retry, and I/O teardown fix) ([#2122](https://github.com/odvcencio/gotreesitter/pull/2122), [#2126](https://github.com/odvcencio/gotreesitter/pull/2126)).
- `grammargen`: grammargen's own table builder now settles two tokens that
  match the same text the way tree-sitter does: by explicit precedence, then
  by implicit precedence (an immediate string, a string, an immediate
  pattern, any other pattern), then by the token's position in the grammar.
  grammargen ranked an inline `token.immediate` pattern above every string,
  and ordered the rest by where it emitted each token. With tree-sitter-c,
  the newline that ends a preprocessor call line lexed as the immediate
  `/\r?\n/` pattern where tree-sitter gives the `"\n"` string. Shipped
  parsers do not change
  ([#2108](https://github.com/odvcencio/gotreesitter/pull/2108)).
- `grammargen`: grammargen's own table builder now keeps a declared
  reduce/reduce conflict when one side comes from an inline rule that the
  builder kept as a hidden rule: a choice with more than 16 alternatives, or
  a rule still referenced at the inline expansion depth limit. Tree-sitter
  inlines such a rule, so it matches the conflict against the rules that use
  it. grammargen matched the kept rule itself, found no declared conflict,
  and settled the conflict while it built the tables. With tree-sitter-c,
  whose `_expression_not_binary` has 24 alternatives, `_abc;` parsed as a
  declaration with a bare type where tree-sitter gives an expression
  statement. Shipped parsers do not change
  ([#2104](https://github.com/odvcencio/gotreesitter/pull/2104)).
- `grammargen`: a grammar with a bare `"\x00"` terminal now parses when
  grammargen's own table builder builds it; a NUL pattern that forms its
  own token, such as `/\u0000/` in the imported `cooklang` grammar, counts
  as one. tree-sitter-go, for example, ends a statement
  with `choice('\n', ';', '\0')`. The builder made that terminal a token
  that matches no characters and gave the lexer no end-of-input arms, so
  the parser could read the empty token in place of the end of input or
  between two tokens. Depending on the grammar, every parse stopped on a
  work limit (the imported `gitattributes` and `cooklang` grammars), a NUL
  byte in the input gave an error, or two statements without a terminator
  between them parsed without an error. Such a grammar now gets explicit
  end-of-input lexer arms, as with `ExplicitLexerEOF`, and the NUL terminal
  matches a NUL byte. Shipped blobs do not change
  ([#2101](https://github.com/odvcencio/gotreesitter/pull/2101)).
- `grammargen`: a `prec.dynamic` inside one arm of a `choice` applies only
  to the productions of that arm. grammargen's own table builder used to give
  it to the rule's other arms that had no precedence of their own, so the two
  readings of an ambiguous input could tie. An imported Go grammar that
  carries the `new` rule of tree-sitter/tree-sitter-go#202 now gives
  `type_identifier` for `new(T)`, and `GoGrammar()` carries that rule too.
  Blobs built by the tree-sitter table builder port never had the defect,
  and no shipped blob changes
  ([#2099](https://github.com/odvcencio/gotreesitter/pull/2099)).
- Go call references now resolve through explicit type arguments
  ([#1988](https://github.com/odvcencio/gotreesitter/pull/1988)).
- `grammars`: a data race between language lookups and `Register`, the
  lazy token-source fill and highlight-inheritance resolution
  ([#2091](https://github.com/odvcencio/gotreesitter/pull/2091)).
- Lua patterns in `#lua-match?` (`internal/luapattern`): a character
  class with a leading `-` followed by a non-ASCII range compiles
  instead of being rejected
  ([#2091](https://github.com/odvcencio/gotreesitter/pull/2091)).
- Test and harness gates that compared nothing now fail. CI and sweep scripts
  fail when grep, build, or xargs report no result, and parity phases must
  compare at least one language ([#1989](https://github.com/odvcencio/gotreesitter/pull/1989)).
- Incremental parsing: an edit whose bytes are a no-op but whose points
  differ no longer marks the root as changed when the root has no
  lookahead, matching C's `ts_subtree_edit`
  ([#2092](https://github.com/odvcencio/gotreesitter/pull/2092)).
- Node predicates: `#not-has-parent?` and `#not-has-ancestor?` now fail
  for a capture whose node cannot be resolved, as the public evaluator
  does ([#2092](https://github.com/odvcencio/gotreesitter/pull/2092)).
- `v1guard` follows language names into same-package method calls, and fails
  when the base has no registry instead of skipping the growth check
  ([#1990](https://github.com/odvcencio/gotreesitter/pull/1990)).
- Lua pattern translation handles classes, literals, anchors, and errors
  correctly. `WalkAndParse` no longer hangs or leaks abandoned results on
  cancellation. A concurrent reset of the extension index no longer races the
  registry. The `grammargen` regex parser rejects reversed character class
  ranges. A zero-width token stream bailout reports an early stop instead of an
  accepted parse ([#1992](https://github.com/odvcencio/gotreesitter/pull/1992)).
- Test gates that passed without checking, and harness tool defects, are
  fixed ([#1993](https://github.com/odvcencio/gotreesitter/pull/1993)).
- `grep` and `corpuscheck` parse quoted text correctly and stop rewriting
  unchanged files ([#1994](https://github.com/odvcencio/gotreesitter/pull/1994)).
- Java heritage spans and compact import forms (Canopy fact extraction,
  `m31labs.dev/canopy/pkg/facts`; `FactHeritage`/`ExtractHeritage` and the
  import extractors were removed from `gotreesitter` — see Removed above),
  and registry glue defects in `gotreesitter`, are fixed
  ([#1996](https://github.com/odvcencio/gotreesitter/pull/1996)).
- Canopy (`m31labs.dev/canopy/pkg/facts`): Java heritage facts
  (`FactHeritage`, `ExtractHeritage`) now come from the parse tree's
  `superclass`, `super_interfaces` and `extends_interfaces`
  nodes instead of a scan of the declaration text. A comment in or beside a
  heritage list no longer becomes a parent or hides one, an annotation
  argument that holds `{` or `:` no longer drops a class's parents, and
  `pkg . Base` keeps its whole name. On a tree whose source is shorter than
  the tree, Java returns the parents that lie inside the source; it returned
  none before. On a tree with syntax errors, the rows follow the recovered
  parse tree, as they do for Python and TypeScript. Java enums now report
  their `implements` list in Canopy. `FactHeritage`/`ExtractHeritage` were
  removed from `gotreesitter` (see Removed above)
  ([#2102](https://github.com/odvcencio/gotreesitter/issues/2102),
  [#2103](https://github.com/odvcencio/gotreesitter/issues/2103),
  [#2105](https://github.com/odvcencio/gotreesitter/pull/2105)).
- `grammargen` and Java: range checks, a rune-safe prefix test, DSL arity,
  accurate conflict messages, and Java number literals
  ([#1997](https://github.com/odvcencio/gotreesitter/pull/1997)).
- Query text predicates now return what tree-sitter CLI 0.27.1 returns on
  every route: an `#any-*` string predicate (`#any-eq?`, `#any-not-eq?`,
  `#any-match?`, `#any-not-match?`) never rejects a match, and a text
  predicate on a capture with zero nodes passes
  ([#2009](https://github.com/odvcencio/gotreesitter/pull/2009)).
- The faithful table builder always writes C's end-of-input lexer step
  (`ADVANCE_MAP(0, ...)`); the `go` and `http` blobs are regenerated, so a
  Go file truncated mid-selector (for example `var _ = fmt.P` at end of
  input) now parses as C does instead of as an ERROR
  ([#2008](https://github.com/odvcencio/gotreesitter/pull/2008)).
- Queries now match the pinned C runtime above 65,535 steps (C's 16-bit
  wrap included), keep at most 3 captures and 8 negated fields per step as
  C does (extra ones are dropped), and a text predicate on a dropped
  capture passes as in the CLI
  ([#2010](https://github.com/odvcencio/gotreesitter/pull/2010)).
- The faithful builder's size limits now admit every grammar the generator
  builds (ada, nim); the census tool compares all 206 grammars (205 equal
  to tree-sitter generate 0.27.1, wat rejected by both)
  ([#2007](https://github.com/odvcencio/gotreesitter/pull/2007)).
- Case-insensitive pattern flags are kept through grammar.json import and
  export; Java number literals split at underscores as the pinned grammar
  does ([#2004](https://github.com/odvcencio/gotreesitter/pull/2004)).
- Hardened parser pool scrub, facade layout checks, scanner, and core boundary
  guards ([#2111](https://github.com/odvcencio/gotreesitter/pull/2111)); caches,
  bounds, and O(1) symbol lookup across `query`, `taproot`, `grep`, `lexexact`,
  `highlightquery`, and `overlay`
  ([#2112](https://github.com/odvcencio/gotreesitter/pull/2112)); CLI, gate
  tools (`cmd/gen_linguist -check`, `cmd/ccorecert`, `cmd/v1layout`), and
  benchmark drivers ([#2114](https://github.com/odvcencio/gotreesitter/pull/2114));
  Node/Python/Rust subprocess clients (`timeoutMs`, 64 KiB stderr cap, bounded
  shutdown), WASM boundary validation, packaging, and CI
  ([#2115](https://github.com/odvcencio/gotreesitter/pull/2115)); scripts and
  gateway edge cases
  ([#2117](https://github.com/odvcencio/gotreesitter/pull/2117)); pinned the JS
  admission split witness and repeat no-edit allocation check
  ([#2118](https://github.com/odvcencio/gotreesitter/pull/2118)); and synced
  docs while dropping retired testdata fixtures
  ([#2110](https://github.com/odvcencio/gotreesitter/pull/2110)).
- Go grammar accepts the Go 1.26 form `new(expression)`, such as
  `new(42)` and `new(a.b.C)`, which used to produce an `ERROR` node. An
  argument that can be read as a type or as an expression, such as
  `new(T)`, `new(pkg.T)` and `new(*T)`, is still a type. The change
  mirrors tree-sitter/tree-sitter-go#202, which upstream has not merged
  yet ([#2097](https://github.com/odvcencio/gotreesitter/pull/2097)).
- The Go grammar accepts an empty initializer in `if` and `switch` headers,
  such as `if ; x {}` and `switch ; v.(type) {}`, which Go allows and the
  pinned grammar rejected; the change mirrors the open upstream pull request
  tree-sitter/tree-sitter-go#205. The Go blob and its certificate are
  regenerated
  ([#2066](https://github.com/odvcencio/gotreesitter/pull/2066)).
- The Racket scanner compares here-string terminators without allocating
  storage for whole lines, keeping the nightly witness within its parser
  allocation budget ([#1949](https://github.com/odvcencio/gotreesitter/pull/1949)).
- CLI commands report early parse stops as failures. The query, highlight,
  tags, outline, and grep commands reject partial results. Grep rewrites
  validate the rewritten input before writing it, and corpus checks report
  early parse stops as failures ([#1949](https://github.com/odvcencio/gotreesitter/pull/1949)).
- `grammargen` now uses balanced binary repeat helpers when a repeat body
  directly contains `RuleAlias` or `RuleField`, propagates `Inherited: true`
  field-map entries across repeat helpers and enclosing parents, and sorts
  every production's `FieldMapEntries` by `(FieldID, ChildIndex, Inherited)` so
  `internal/ccore` field lookup accepts generated tables without `ts_subtree_compress`
  CST corruption; regenerated `grammars/lean/lean.bin` to match
  ([#1963](https://github.com/odvcencio/gotreesitter/pull/1963)).
- `grammargen.EmitC` now handles `TableBuilderTreeSitter` outputs cleanly
  (`ALIAS_COUNT`, sparse `ParseActions` slots, per-supertype map slice bounds,
  `PrimaryStateIDs` preservation in `GenerateLanguageForC`, explicit-EOF and
  `NoLexState` filtering, safe C string escaping for `?`/octal, and re-sorting
  C `ts_field_map_entries` after `cFieldIDs` remapping); `ExtendGrammar` copies
  `TableBuilderExactEOF`; and `internal/tablebuild` returns errors instead of
  silently wrapping on `uint16` table overflows
  ([#1964](https://github.com/odvcencio/gotreesitter/pull/1964)).
- Hardened `grammargen` frontend, regex, CLI, and assembler edge cases:
  `ImportGrammarJSON` returns `io.EOF` and deduplicates repeated keys,
  `EmitGrammarGo` quotes `\r` patterns safely and preserves
  `TableBuilderExactEOF`, `RunTests` checks tree error/missing/truncation state
  instead of substring-matching `"ERROR"` in S-expressions,
  `generateWithTableBuilder` propagates `Validate(g)` warnings and context
  cancellation, `cmd/grammargen` parses `-table-builder <value>` as a value
  flag, `regex.go` rejects negative or inverted `{min,max}` bounds and
  complements `\P{...}` inside `[...]`, and `assemble.go` clears solo
  `SHIFT_REPEAT` flags when no `REDUCE` action is present
  ([#1965](https://github.com/odvcencio/gotreesitter/pull/1965)).
- Split `internal/lexbuild` and `internal/tablebuild` into dedicated CI race
  lanes so nightly `race_packages (support)` stays well inside its 15-minute
  budget ([#1967](https://github.com/odvcencio/gotreesitter/pull/1967)).
- Updated the graduation gate's `gradReuseStepRule` to allow zero reused
  subtrees on error steps when pinned C also reuses zero subtrees, while
  preserving strict positive reuse on clean steps
  ([#1973](https://github.com/odvcencio/gotreesitter/pull/1973)).
- Treated completed `ParseStopAcceptedPrefix` reparses as incremental
  (`ccoreServedIncr`) and eligible for zero-allocation unchanged-tree reuse
  while preserving early-abort guards for timeout, cancellation, memory budget,
  and work limits ([#1975](https://github.com/odvcencio/gotreesitter/pull/1975)).
- Populated error-recovery state `0` (`SHIFT_EXTRA` on terminal extras and
  `ParseActionRecover` on builtin EOF and remaining external tokens, matching
  tree-sitter's `populate_error_state`) in `grammargen/assemble.go` when
  `AllExternalTokensInRecovery` is enabled, regenerating `yaml.bin` and
  matching pinned C's incremental error-tree reuse (`1995 == 1995` subtrees)
  ([#1976](https://github.com/odvcencio/gotreesitter/pull/1976)).

### Evidence

- Release gate & receipt verification: `cmd/releasegate` (`policy-facts.json`, Arbiter `.github/policy/release.arb`), Ed25519 receipt `hypha-receipt:2026-12-20:v1-0-0-rc-3`, and manual `ci [tier: heavy]` workflow run on the `v1.0.0-rc.3` candidate commit on `main`.
- Certification state at cut: `206/206` `Fresh`/`Recover`/`Incr`/`Ranges`/`ErrReuse`, `118/118` `Scanner`, `11/206` `Forest`, `178` fresh `ts2go` / `28` `grammargen`-owned / `0` stale blobs (`7.57 MiB` GTSV3).
- Key pull requests: [#2121](https://github.com/odvcencio/gotreesitter/pull/2121), [#2122](https://github.com/odvcencio/gotreesitter/pull/2122), [#2123](https://github.com/odvcencio/gotreesitter/pull/2123), [#2124](https://github.com/odvcencio/gotreesitter/pull/2124), [#2125](https://github.com/odvcencio/gotreesitter/pull/2125), [#2126](https://github.com/odvcencio/gotreesitter/pull/2126).

## [1.0.0-rc.2] - 2026-12-03

### Highlights

- **Standalone `HighlightQuery()` across all 206 grammar packages**: Every
  standalone `grammars/<name>` package now exports `HighlightQuery() string`
  returning its resolved built-in highlight query (including `.scm` overrides
  and query inheritance) without importing the aggregate `grammars` catalog,
  with **+0 bytes** of binary-size overhead when uncalled ([#1947](https://github.com/odvcencio/gotreesitter/pull/1947)).

### Added

- Exported `HighlightQuery() string` from all 206 generated standalone
  `grammars/<name>` packages, returning the resolved built-in highlight query
  (including `.scm` overrides and inheritance) without importing the aggregate
  `grammars` catalog or adding binary size when unused ([#1947](https://github.com/odvcencio/gotreesitter/pull/1947)).

## [1.0.0-rc.1] - 2026-12-03

### Highlights

- **Universal `internal/ccore` engine and legacy engine removal**: Deleted the
  legacy parser engine (-268k LOC, [#1929](https://github.com/odvcencio/gotreesitter/pull/1929)), unified `Node`, `Tree`,
  `TreeCursor`, and `Query` exclusively on `internal/ccore` and `internal/query`
  ([#1933](https://github.com/odvcencio/gotreesitter/pull/1933), [#1934](https://github.com/odvcencio/gotreesitter/pull/1934)), certified **206/206** built-in grammars for
  included-range parsing (`Ranges`, [#1920](https://github.com/odvcencio/gotreesitter/pull/1920), [#1921](https://github.com/odvcencio/gotreesitter/pull/1921), [#1926](https://github.com/odvcencio/gotreesitter/pull/1926)), and routed
  custom `LoadLanguage` / `grammargen` grammars and caller `TokenSource` streams
  through `internal/ccore` by default ([#1924](https://github.com/odvcencio/gotreesitter/pull/1924), [#1927](https://github.com/odvcencio/gotreesitter/pull/1927)).
- **Zero-`*Node`-header consumer fast paths & package layout cleanup**: Added
  `ccore.NodeReader` fast paths for `facts`, `understanding`, `imports`,
  `tagger`, and `outliner`, cutting geomean latency by **45%** and
  `FactProgramGo` by **78%** ([#1936](https://github.com/odvcencio/gotreesitter/pull/1936)); extracted pure-stdlib
  `internal/scanner` ([#1935](https://github.com/odvcencio/gotreesitter/pull/1935)) and `internal/engine` with a deterministic
  `cmd/facadegen` root facade, shrinking the root package from **449** to **16**
  Go files ([#1937](https://github.com/odvcencio/gotreesitter/pull/1937)).
- **TinyGo WASM, JS/TS/TSX grammar ownership, and zero W5 exemptions**: Fixed
  TinyGo `-scheduler=none` compatibility (819 KiB WASM build, [#1919](https://github.com/odvcencio/gotreesitter/pull/1919)), moved
  `javascript`, `typescript`, and `tsx` to canonical `grammargen` ownership with
  ES2018 tagged template literal support (fixing [#1669](https://github.com/odvcencio/gotreesitter/issues/1669), [#1923](https://github.com/odvcencio/gotreesitter/pull/1923)), and
  retired all 6 W5 `typescript/1MB` editor-latency work exemptions ([#1940](https://github.com/odvcencio/gotreesitter/pull/1940)).

### Upgrade notes

- **Breaking API removals for v1.0**: Removing the legacy engine, legacy query
  matchers, and pre-facade internals removed deprecated and internal root
  declarations/fields and 3 legacy build tags. See
  [docs/v1-migration.md](docs/v1-migration.md) for the complete `v0.59.0 -> v1.0.0-rc.1`
  inventory, before/after migration examples, and fail-closed incremental
  fallback behavior.
- **v1.x compatibility and grammar format contracts**: See
  [docs/versioning.md](docs/versioning.md) for the `v1.x` Go module SemVer and
  grammar-update policy, and [docs/grammar-format-v1.md](docs/grammar-format-v1.md)
  for the standalone Grammar Format v1 wire specification.

### Added

- Governed `release-candidate` and `planned-major` release routes in
  `cmd/releasegate`, `.github/policy/release.arb`, and
  `.github/workflows/release.yml`, with `--prerelease` verification and safe
  partial-publication recovery when an existing annotated tag peels to the exact
  candidate commit.
- Published [docs/v1-migration.md](docs/v1-migration.md),
  [docs/versioning.md](docs/versioning.md), and
  [docs/grammar-format-v1.md](docs/grammar-format-v1.md) ([#1940](https://github.com/odvcencio/gotreesitter/pull/1940)).
- Certified included-range parsing (`Ranges`) for the remaining 65 grammars to
  reach **206/206** ([#1920](https://github.com/odvcencio/gotreesitter/pull/1920), [#1921](https://github.com/odvcencio/gotreesitter/pull/1921), [#1926](https://github.com/odvcencio/gotreesitter/pull/1926)).
- Zero-`*Node`-header `ccore.NodeReader` fast paths across `facts`,
  `understanding`, `imports`, `tagger`, and `outliner` ([#1936](https://github.com/odvcencio/gotreesitter/pull/1936)).

### Changed

- Deleted the legacy parser engine and made `internal/ccore` the universal
  parser runtime for all built-in grammars, custom `LoadLanguage` / `grammargen`
  grammars, unregistered scanners, and caller `TokenSource` streams ([#1924](https://github.com/odvcencio/gotreesitter/pull/1924),
  [#1927](https://github.com/odvcencio/gotreesitter/pull/1927), [#1929](https://github.com/odvcencio/gotreesitter/pull/1929), [#1932](https://github.com/odvcencio/gotreesitter/pull/1932)).
- Unified `Node`, `Tree`, `TreeCursor`, and `Query` exclusively on
  `internal/ccore` and `internal/query`, removing the legacy slab converter and
  legacy query matchers ([#1933](https://github.com/odvcencio/gotreesitter/pull/1933), [#1934](https://github.com/odvcencio/gotreesitter/pull/1934)).
- Extracted pure-stdlib `internal/scanner` (removing scanner `go:linkname`
  directives, [#1935](https://github.com/odvcencio/gotreesitter/pull/1935)) and `internal/engine` behind a 16-file deterministic
  root facade generated by `cmd/facadegen` ([#1937](https://github.com/odvcencio/gotreesitter/pull/1937)).
- Collapsed 44 dual-mode external scanners to C-faithful implementations
  ([#1931](https://github.com/odvcencio/gotreesitter/pull/1931)), moved `AmbiguityProfile` to `internal/diag` ([#1928](https://github.com/odvcencio/gotreesitter/pull/1928)), and
  relocated remaining black-box tests and benchmarks to `roottest` ([#1930](https://github.com/odvcencio/gotreesitter/pull/1930)).
- Moved `javascript`, `typescript`, and `tsx` to in-repo `grammargen` ownership
  with ES2018 tagged template literal support ([#1923](https://github.com/odvcencio/gotreesitter/pull/1923)).
- Moved runtime support registration for all 196 built-in grammars with
  runtime support (out of 206 total; the remaining 10 such as `go` and `jq`
  need only their blob) — external scanners, scanner specs, scan modes,
  exact-lexer tables, external lex-state tables, reserved-word tables, and
  token-source factories — out of `grammars/runtime` `init` functions into
  `sync.Once`-guarded `grammarruntime.Register<Name>Support()` helpers called
  by standalone `grammars/<name>` packages and the aggregate `grammars`
  package. Standalone `grammars/go` binaries now drop from **8.71 MiB** to
  **4.46 MiB** (-48.8%) and link zero unrelated grammars' scanners, generated
  tables, or token-source factories without `-tags grammar_subset` (follow-up
  to [#1939](https://github.com/odvcencio/gotreesitter/pull/1939)).
- Retired all 6 W5 `typescript/1MB` work exemptions and expanded cross-platform
  native and `wasip1/wazero` smoke coverage ([#1940](https://github.com/odvcencio/gotreesitter/pull/1940)).

### Fixed

- A program no longer panics at startup with `scanmode: RegisterScanner(...)
  after binding started` when one of its packages parses during init before Go
  initializes another standalone grammar package, which registers its scan
  mode from init since [#1944](https://github.com/odvcencio/gotreesitter/pull/1944).
  `scanmode` now rejects a registration only for a scanner type that a parse
  has already used, so `grammarruntime.Register<Name>Support` also works after
  a program has parsed other grammars ([#1945](https://github.com/odvcencio/gotreesitter/pull/1945)).
- A program that imports only standalone grammar packages (`grammars/go`,
  `grammars/python`, and so on) no longer links the `caddy`, `disassembly`, or
  `nim` scanner, its spec and scan mode, or their generated lex tables, all
  derived from GPL-3.0 or MPL-2.0 grammars. They register in
  `grammarruntime.Register<Name>Support`, which the aggregate `grammars`
  package and each of those grammars' own packages call, instead of from
  `grammars/runtime` `init` functions; programs that import the aggregate
  package see no change. A program that loads one of these grammars' blobs
  itself with `grammarruntime.LoadLanguage` must call that grammar's
  `Register<Name>Support` first. Under `-tags gotreesitter_no_copyleft`, their
  generated lex tables now drop out of the binary too ([#1939](https://github.com/odvcencio/gotreesitter/pull/1939)).
- Fixed included-range balancing, zero-keyword capture handling, and UTF-8 reset
  in `internal/ccore` ([#1925](https://github.com/odvcencio/gotreesitter/pull/1925)).
- Avoided goroutines and timers under TinyGo `-scheduler=none` ([#1919](https://github.com/odvcencio/gotreesitter/pull/1919)).
- Fixed a Windows timer-granularity flake in
  `TestIssue454CParseIncrementalMatchesProfiledOnBudgetFullRetry` when sub-millisecond
  parses round to `0s`.

## [0.59.0] - 2026-12-01

### Highlights

- All **206 of 206** built-in grammars now parse by default through `ccore`, the
  C-faithful parser core (up from 34 in v0.58.0, covering 50/50 top-50, 100/100
  top-100, and 30/30 Tier 1 grammars), with **206/206** incremental reuse,
  **141/206** included-range parsing, **163/206** error-tree incremental reuse,
  and **11/206** native ambiguity forest parsing.
- Runtime, query, and Swift throughput improved across multiple passes: core
  optimizations cut Go full-parse latency by **16.13%** ([#1860](https://github.com/odvcencio/gotreesitter/pull/1860)), **13.79%**
  ([#1906](https://github.com/odvcencio/gotreesitter/pull/1906)), and **29.23%** ([#1907](https://github.com/odvcencio/gotreesitter/pull/1907)) and single-byte incremental edit latency by
  **27.27%** ([#1906](https://github.com/odvcencio/gotreesitter/pull/1906)) and **7.18%** ([#1907](https://github.com/odvcencio/gotreesitter/pull/1907)); routing public queries and highlighters
  through `internal/query` cut latency by **4.04×** geomean and `Highlight`
  allocations by **6,145×** (`92,172` → `15`, [#1863](https://github.com/odvcencio/gotreesitter/pull/1863)); Swift 0.7.4 on `ccore` cut a
  27 KB `SplitArgumentTests.swift` parse from **4.95 s** (`HasError=true`) on
  v0.58.0 to **3.7 ms** (`HasError=false`) and an ~824-file Swift repo from
  **6m 00s** to **1.09 s** ([#1859](https://github.com/odvcencio/gotreesitter/pull/1859), [#1877](https://github.com/odvcencio/gotreesitter/pull/1877), [#1915](https://github.com/odvcencio/gotreesitter/issues/1915)).
- Retired the frozen compact scheduler ([#1858](https://github.com/odvcencio/gotreesitter/pull/1858), deleting 165,918 lines across
  594 files including 172 root Go files) and moved 20 upstream-blocked grammars
  to canonical in-repo Go DSL ownership built by `grammargen`
  (`internal/tablebuild`, [#1911](https://github.com/odvcencio/gotreesitter/pull/1911)–[#1914](https://github.com/odvcencio/gotreesitter/pull/1914)), bringing owned grammars to **24**.

### Upgrade notes

- **Certified default trees across all 206 grammars**: Trees for the 172 newly
  certified grammars can change where v0.58.0's legacy engine differed from
  the C tree-sitter runtime, particularly on syntax errors and included
  ranges; they now match C. Registry helpers (`LangEntry.Parse`, `ParseContext`,
  `ParseStrict`, `grammars.ParseFile`, `ParseFilePooled`,
  `LangEntry.NewHighlighter`, and `ParseIncrementalWithTokenSource` with
  registered factories) also route through `ccore` by default, including C, C++,
  Java, and Authzed via the `table-v1` scan provider ([#1730](https://github.com/odvcencio/gotreesitter/pull/1730), [#1787](https://github.com/odvcencio/gotreesitter/pull/1787)). To keep
  the legacy engine for one parser, call `parser.SetAdmissionCandidateRoute(false)`
  (takes effect on the next parse; `ClearAdmissionCandidateRoute()` restores the
  default).
- **Go grammar and `GoExternalScanner`**: Go now ships tables built from
  upstream `tree-sitter-go` (`2346a3ab`: 1,442 states, 214 symbols) via
  `internal/tablebuild` and parses through `ccore` by default ([#1816](https://github.com/odvcencio/gotreesitter/pull/1816)).
  `GoExternalScanner` is no longer registered for the default Go blob and serves
  only the frozen artifact in `internal/frozengo`.
- **Swift 0.7.4 grammar and highlight query**: Swift is pinned to
  `alex-pinkus/tree-sitter-swift` 0.7.4 (`171fa3bc`: 11,522 states, 567 symbols,
  222 tokens) and parses through `ccore` by default ([#1859](https://github.com/odvcencio/gotreesitter/pull/1859)). The 0.7.4 grammar
  adds `unsafe` expressions, `copy`, and fixed-size array types (`[3 of Int]`),
  allows spaces or tabs before closing `/#` in multiline regex literals, drops
  the `"nil"` token (update custom queries to use `(nil_literal)`), reports
  parse errors on incomplete inputs like `let x = ` and `let x = 1 +` to match
  C, and serializes C's 4-byte scanner checkpoint instead of the old 9-byte
  format. The bundled highlight query is now upstream's `queries/highlights.scm`,
  which renames captures such as `@function` → `@function.call` /
  `@function.method`, `@property` → `@variable.member`, `@string.regex` →
  `@string.regexp`, and adds `@boolean`, `@keyword.conditional`,
  `@keyword.repeat`, `@keyword.return`, `@keyword.import`, and
  `@keyword.modifier`.
- **Nginx scanner checkpoint format**: Nginx scanner serialization changed from
  the old 2-byte format to match pinned C; callers that persisted Nginx scanner
  snapshots must reparse source to regenerate them ([#1837](https://github.com/odvcencio/gotreesitter/pull/1837)).
- **Query match order, captures, work budgets, and `SetValues`**: Public
  `Query`, `QueryCursor`, and `Highlighter` now execute through `internal/query`
  ([#1863](https://github.com/odvcencio/gotreesitter/pull/1863)): queries return each contiguous sibling
  run, emit matches in completion order, drop matches whose captures are covered
  by longer matches, and apply explicit work budgets to the whole cursor run on
  eligible trees. `QueryMatch.SetValues` now returns the last `#set!` directive
  for a key when set more than once instead of the first ([#1764](https://github.com/odvcencio/gotreesitter/pull/1764)).
- **Parse stops, work limits, and changed ranges**: On certified routes, early
  parse stops (deadline, cancellation, progress callback stop, memory budget,
  hard memory ceiling, conversion depth, or `SetParseWorkLimits` iteration/node
  limits) now return an empty stopped `ERROR` tree (`HasError() == true`,
  `ParseStoppedEarly() == true`, original `ParseStopReason()`) instead of
  falling back to the legacy engine ([#1877](https://github.com/odvcencio/gotreesitter/pull/1877)). `DiffChangedRanges` on legacy-engine
  trees now reports only the span between unchanged leading and trailing
  children instead of the full parent ([#1812](https://github.com/odvcencio/gotreesitter/pull/1812)); `ParseIncremental` and
  `Tree.ChangedRanges` documentation now notes that certified core trees share
  no `*Node` with their old tree and carry no recorded edits on the new tree.
- **Compact scheduler retirement**: `internal/parsercorephase0/`, the
  `"candidate"` ledger route, compact-scheduler build tags
  (`gts_parsercorephase0`), and 59 deprecated compact-scheduler diagnostic and
  table-analysis symbols are removed ([#1858](https://github.com/odvcencio/gotreesitter/pull/1858)). Non-deprecated admission switch
  APIs and counters remain as fail-closed stubs until v1.0.
- **Planned API removals for v1.0**: The following APIs remain available in
  v0.59.0 (served or bridged on `ccore`) and are scheduled for removal in v1.0
  (see [docs/roadmap.md](docs/roadmap.md#public-api-changes-for-v1)):
  `SetGLRTrace` (use `SetLogger` / `SetProgressCallback`), `SetAmbiguityProfile`
  (moving to `internal/diag`), `ParseForestExperimental` (forest parsing stays
  internal to `ccore`), `ParseWorkLimits.StackDepthLimit` (use memory,
  iteration, or node limits), and `GOT_PARSE_PROGRESS` (replaced by
  `Parser.SetProgressCallback`).

### Added

- Add `internal/query`, a pure-Go tree-sitter query compiler,
  parse-table pattern analyzer, and zero-alloc `ccore.NodeReader` cursor, wired
  behind public `Query`, `QueryCursor`, and `Highlighter` ([#1856](https://github.com/odvcencio/gotreesitter/pull/1856), [#1863](https://github.com/odvcencio/gotreesitter/pull/1863)).
- Add `Parser.SetProgressCallback` on both `ccore` and legacy routes, reporting
  byte offset and error state and returning the cancelled parse result when the
  callback stops the parse ([#1840](https://github.com/odvcencio/gotreesitter/pull/1840)).
- Serve parse stops, `SetParseWorkLimits` (iteration and node limits),
  `SetLogger`, and observers directly on `ccore` for certified grammars ([#1827](https://github.com/odvcencio/gotreesitter/pull/1827),
  [#1877](https://github.com/odvcencio/gotreesitter/pull/1877)).
- Add certified included-range parsing (`Ranges`, now 141/206 grammars),
  error-tree incremental reuse (`ErrReuse`, now 163/206 grammars), native
  ambiguity forest parsing (`Forest`, 11/206 grammars), `table-v1` scan
  providers for registry token-source routes (`authzed`, `c`, `cpp`, `java`),
  and the opt-in single-line length-changing leaf shortcut
  (`ShortcutTokenStableLength` / `Parser.SetLengthShortcut`, [#1730](https://github.com/odvcencio/gotreesitter/pull/1730), [#1739](https://github.com/odvcencio/gotreesitter/pull/1739),
  [#1747](https://github.com/odvcencio/gotreesitter/pull/1747), [#1758](https://github.com/odvcencio/gotreesitter/pull/1758), [#1820](https://github.com/odvcencio/gotreesitter/pull/1820), [#1823](https://github.com/odvcencio/gotreesitter/pull/1823), [#1910](https://github.com/odvcencio/gotreesitter/pull/1910)).
- Add `internal/tablebuild`, a pure-Go tree-sitter table
  generator (prepared grammar, LR(1) construction, state merging, and lexer
  tables), and move 20 upstream-blocked grammars to canonical Go DSL ownership
  alongside Go and Swift ([#1772](https://github.com/odvcencio/gotreesitter/pull/1772), [#1773](https://github.com/odvcencio/gotreesitter/pull/1773), [#1777](https://github.com/odvcencio/gotreesitter/pull/1777), [#1778](https://github.com/odvcencio/gotreesitter/pull/1778), [#1782](https://github.com/odvcencio/gotreesitter/pull/1782), [#1790](https://github.com/odvcencio/gotreesitter/pull/1790),
  [#1816](https://github.com/odvcencio/gotreesitter/pull/1816), [#1859](https://github.com/odvcencio/gotreesitter/pull/1859), [#1911](https://github.com/odvcencio/gotreesitter/pull/1911), [#1912](https://github.com/odvcencio/gotreesitter/pull/1912), [#1913](https://github.com/odvcencio/gotreesitter/pull/1913), [#1914](https://github.com/odvcencio/gotreesitter/pull/1914)).
- Add the CI-checked 206-grammar status dashboard (`cmd/grammardashboard`,
  `docs/grammar-dashboard.md`), the 79/79 C recovery parity ratchet
  (`TestParityRecoveryBoard`), route reachability goldens
  (`roottest/admission/testdata/route_reachability.golden`), `ts2go` blob
  freshness checks, and `perfcounterledger -stale` ([#1785](https://github.com/odvcencio/gotreesitter/pull/1785), [#1792](https://github.com/odvcencio/gotreesitter/pull/1792), [#1814](https://github.com/odvcencio/gotreesitter/pull/1814),
  [#1857](https://github.com/odvcencio/gotreesitter/pull/1857)).
- Add `grep.CompilePattern` per-grammar snippet contexts (e.g. Go wraps patterns
  in `package p; func f() { $$ }` so call patterns such as `fmt.Println($X)`
  match calls; grammars without a context parse the bare pattern as before,
  [#1816](https://github.com/odvcencio/gotreesitter/pull/1816)).
- Add opt-in ECMAScript constructor call facts, declaration header ranges,
  heritage expressions and ranges, source ranges for Python and ECMAScript
  import items, and local named export items for JavaScript and TypeScript
  ([#1712](https://github.com/odvcencio/gotreesitter/pull/1712), [#1713](https://github.com/odvcencio/gotreesitter/pull/1713), [#1741](https://github.com/odvcencio/gotreesitter/pull/1741), [#1742](https://github.com/odvcencio/gotreesitter/pull/1742), `865c658e`).

### Changed

- Serve the remaining **172 built-in grammars** through `ccore` by default,
  bringing certified coverage from 34 to **206 of 206** (50/50 top-50, 100/100
  top-100, 30/30 Tier 1; 206/206 `parser_parse` served by core; 118/118 external
  scanners registered and bound). Newly certified grammars by pull request:
  - TSX [#1689](https://github.com/odvcencio/gotreesitter/pull/1689);
  - Ada, Bass, Common Lisp, Emacs Lisp (`elisp`), Embedded Template, Faust, and HTML [#1714](https://github.com/odvcencio/gotreesitter/pull/1714);
  - EditorConfig, Haxe, Janet, Odin, Pkl, and QL [#1716](https://github.com/odvcencio/gotreesitter/pull/1716);
  - Chatito, CUE, DTD, Meson, and Puppet [#1720](https://github.com/odvcencio/gotreesitter/pull/1720);
  - Cylc, Kconfig, Org, and TableGen [#1723](https://github.com/odvcencio/gotreesitter/pull/1723);
  - Bash, HCL, Lua, and OCaml [#1727](https://github.com/odvcencio/gotreesitter/pull/1727);
  - Java [#1766](https://github.com/odvcencio/gotreesitter/pull/1766), JavaScript [#1770](https://github.com/odvcencio/gotreesitter/pull/1770), C++ and Less [#1774](https://github.com/odvcencio/gotreesitter/pull/1774), YAML [#1775](https://github.com/odvcencio/gotreesitter/pull/1775), C# [#1776](https://github.com/odvcencio/gotreesitter/pull/1776), PHP [#1779](https://github.com/odvcencio/gotreesitter/pull/1779), Fortran and Markdown [#1783](https://github.com/odvcencio/gotreesitter/pull/1783), Dart [#1786](https://github.com/odvcencio/gotreesitter/pull/1786), and Go [#1816](https://github.com/odvcencio/gotreesitter/pull/1816);
  - Julia, Nix, PowerShell, SCSS, SQL, and XML [#1828](https://github.com/odvcencio/gotreesitter/pull/1828);
  - Scala [#1835](https://github.com/odvcencio/gotreesitter/pull/1835), CMake, Haskell, Svelte, and Vue [#1836](https://github.com/odvcencio/gotreesitter/pull/1836), Nginx and Nim [#1837](https://github.com/odvcencio/gotreesitter/pull/1837), GLSL, Jinja2, LLVM IR, and Verilog [#1839](https://github.com/odvcencio/gotreesitter/pull/1839), Git Rebase, Prisma, Scheme, and Twig [#1850](https://github.com/odvcencio/gotreesitter/pull/1850), MATLAB [#1851](https://github.com/odvcencio/gotreesitter/pull/1851), Gleam and Racket [#1852](https://github.com/odvcencio/gotreesitter/pull/1852), Perl [#1854](https://github.com/odvcencio/gotreesitter/pull/1854), and Swift [#1859](https://github.com/odvcencio/gotreesitter/pull/1859);
  - D, GDScript, Gitignore, Luau, and Starlark [#1862](https://github.com/odvcencio/gotreesitter/pull/1862);
  - CUDA, HLSL, VHDL, and WGSL [#1869](https://github.com/odvcencio/gotreesitter/pull/1869);
  - Angular, Astro, Crystal, PureScript, and Regex [#1879](https://github.com/odvcencio/gotreesitter/pull/1879), Bicep and CSV [#1880](https://github.com/odvcencio/gotreesitter/pull/1880), AWK, Comment, Elm, JSDoc, and Markdown Inline [#1886](https://github.com/odvcencio/gotreesitter/pull/1886), Doxygen [#1894](https://github.com/odvcencio/gotreesitter/pull/1894), JSON5 [#1898](https://github.com/odvcencio/gotreesitter/pull/1898), and Facility [#1903](https://github.com/odvcencio/gotreesitter/pull/1903);
  - Apex, Assembly (`asm`), Authzed, BrightScript, Circom, Corn, CPON, EDS, and EEx [#1861](https://github.com/odvcencio/gotreesitter/pull/1861);
  - Elsa, Enforce, FIDL, Forth, Gitattributes, Hare, and Hyprlang [#1865](https://github.com/odvcencio/gotreesitter/pull/1865);
  - Ledger, Linker Script, Mermaid, Pascal, PEM, Prolog, PromQL, and Rego [#1872](https://github.com/odvcencio/gotreesitter/pull/1872);
  - Smithy, SPARQL, Thrift, Tmux, Turtle, V, Vimdoc, and WAT [#1867](https://github.com/odvcencio/gotreesitter/pull/1867);
  - Agda, Arduino, Djot, Just, KDL, Mojo, Norg, and RON [#1891](https://github.com/odvcencio/gotreesitter/pull/1891);
  - Beancount, BitBake, Blade, Caddy, Cairo, Cooklang, and Dhall [#1873](https://github.com/odvcencio/gotreesitter/pull/1873);
  - Fennel, FIRRTL, Foam, Godot Resource, and Hack [#1874](https://github.com/odvcencio/gotreesitter/pull/1874);
  - Move, Nushell, and ReScript [#1882](https://github.com/odvcencio/gotreesitter/pull/1882);
  - Tcl, Teal, Templ, TLA+, Typst, Wolfram, and Yuck [#1878](https://github.com/odvcencio/gotreesitter/pull/1878);
  - Ninja [#1908](https://github.com/odvcencio/gotreesitter/pull/1908) and Pug [#1909](https://github.com/odvcencio/gotreesitter/pull/1909);
  - Owned Go DSL cohorts: HEEx, HTTP, Liquid, and Robot [#1911](https://github.com/odvcencio/gotreesitter/pull/1911); Fish, F#, Hurl, and jq [#1912](https://github.com/odvcencio/gotreesitter/pull/1912); COBOL, Disassembly, Earthfile, Jsonnet, Nickel, and reStructuredText (`rst`) [#1913](https://github.com/odvcencio/gotreesitter/pull/1913); DOT, GN, Properties, Requirements, Squirrel, and Uxntal [#1914](https://github.com/odvcencio/gotreesitter/pull/1914).
- Route C registry helpers (`LangEntry.Parse`, `ParseContext`, `ParseStrict`,
  `grammars.ParseFile`, `ParseFilePooled`, `LangEntry.NewHighlighter`, and
  `ParseIncrementalWithTokenSource` with the registered factory) through `ccore`
  using the `table-v1` scan provider, and count declined registry requests with
  their reason in the route counters ([#1787](https://github.com/odvcencio/gotreesitter/pull/1787)).
- Expand `Ranges` (to 141/206 grammars) and `ErrReuse` (to 163/206 grammars)
  across top-50 and long-tail grammars, including Haskell, JSON, TSX, Java, C#,
  PHP, Bash, Python, Ruby, YAML, GDScript, TypeScript, Swift, D, and C ([#1842](https://github.com/odvcencio/gotreesitter/pull/1842),
  [#1868](https://github.com/odvcencio/gotreesitter/pull/1868), [#1870](https://github.com/odvcencio/gotreesitter/pull/1870), [#1871](https://github.com/odvcencio/gotreesitter/pull/1871), [#1875](https://github.com/odvcencio/gotreesitter/pull/1875), [#1876](https://github.com/odvcencio/gotreesitter/pull/1876), [#1881](https://github.com/odvcencio/gotreesitter/pull/1881), [#1883](https://github.com/odvcencio/gotreesitter/pull/1883), [#1884](https://github.com/odvcencio/gotreesitter/pull/1884), [#1887](https://github.com/odvcencio/gotreesitter/pull/1887),
  [#1889](https://github.com/odvcencio/gotreesitter/pull/1889), [#1890](https://github.com/odvcencio/gotreesitter/pull/1890), [#1892](https://github.com/odvcencio/gotreesitter/pull/1892), [#1896](https://github.com/odvcencio/gotreesitter/pull/1896), [#1897](https://github.com/odvcencio/gotreesitter/pull/1897), [#1899](https://github.com/odvcencio/gotreesitter/pull/1899), [#1901](https://github.com/odvcencio/gotreesitter/pull/1901), [#1902](https://github.com/odvcencio/gotreesitter/pull/1902), [#1904](https://github.com/odvcencio/gotreesitter/pull/1904)).
- Retire the compact scheduler (`internal/parsercorephase0/`), removing 165,918
  lines across 594 files (172 root Go files; `rootBudget` tightened from 621 to
  449), and relocate 29 admission and parse test files to `roottest/` ([#1762](https://github.com/odvcencio/gotreesitter/pull/1762),
  [#1763](https://github.com/odvcencio/gotreesitter/pull/1763), [#1858](https://github.com/odvcencio/gotreesitter/pull/1858)).
- Optimize `internal/ccore` memory layout, table lookup, lexing, and incremental
  reuse across four passes: shrink stack nodes from 224 B to 48 B with flat
  tables and inline single-head reductions ([#1860](https://github.com/odvcencio/gotreesitter/pull/1860)), grow publish stacks on demand
  and use allocation-log mark clearing in `findMultiWalk` ([#1900](https://github.com/odvcencio/gotreesitter/pull/1900)), specialize
  prepared action/goto lookups and in-place repeat reductions ([#1906](https://github.com/odvcencio/gotreesitter/pull/1906)), and add
  bounded 768 KiB flat parse tables with pre-decoded `ActionEntry` fast kinds
  ([#1907](https://github.com/odvcencio/gotreesitter/pull/1907)); also reduce view-edit conversion and summary-walk overhead ([#1765](https://github.com/odvcencio/gotreesitter/pull/1765),
  [#1767](https://github.com/odvcencio/gotreesitter/pull/1767), `b1334ed9`).
- Upgrade Swift to `alex-pinkus/tree-sitter-swift` 0.7.4 (`171fa3bc`) with
  upstream `queries/highlights.scm`, bump F# to `b576ecf7ced0`, ship `yaml-core`
  tables for YAML, and build Go from upstream `tree-sitter-go` (`2346a3ab`) with
  `internal/tablebuild` ([#1769](https://github.com/odvcencio/gotreesitter/pull/1769), [#1775](https://github.com/odvcencio/gotreesitter/pull/1775), [#1816](https://github.com/odvcencio/gotreesitter/pull/1816), [#1859](https://github.com/odvcencio/gotreesitter/pull/1859)).
- Split CI into a light PR tier and a heavy nightly/release tier
  (`ci [tier: heavy]`) with split matrix guard, build, and vet jobs ([#1771](https://github.com/odvcencio/gotreesitter/pull/1771),
  [#1802](https://github.com/odvcencio/gotreesitter/pull/1802), [#1826](https://github.com/odvcencio/gotreesitter/pull/1826)).

### Fixed

- Accept trailing non-ASCII Unicode whitespace skipped by the grammar and extend
  root spans to the end of parsed input ([#1885](https://github.com/odvcencio/gotreesitter/pull/1885), closes [#1866](https://github.com/odvcencio/gotreesitter/issues/1866)).
- Narrow `DiffChangedRanges` on legacy-engine trees to the span between
  unchanged leading and trailing children (pasting a 42-byte function into a
  20 KB Go file dropped from 20,346 bytes reported to 91 bytes) and use `ccore`
  for public syntax changed ranges ([#1744](https://github.com/odvcencio/gotreesitter/pull/1744), [#1812](https://github.com/odvcencio/gotreesitter/pull/1812)).
- Make `QueryMatch.SetValues` last-wins for repeated `#set!` keys, compile
  quote-led query groups as siblings, return every alternation match in C order,
  decode escaped `\?` punctuation tokens in the core query adapter, and route
  ranged queries on materialized core trees through `internal/query` ([#1734](https://github.com/odvcencio/gotreesitter/pull/1734),
  [#1753](https://github.com/odvcencio/gotreesitter/pull/1753), [#1764](https://github.com/odvcencio/gotreesitter/pull/1764), [#1882](https://github.com/odvcencio/gotreesitter/pull/1882)).
- Keep table flattening in bounds, align missing-token placement in excluded
  ranges, honor end tokens and adjacent boundaries in included ranges, and
  preserve lookahead on ordinary EOF reductions in `repairNoLookaheadLexModes`
  ([#1888](https://github.com/odvcencio/gotreesitter/pull/1888), [#1895](https://github.com/odvcencio/gotreesitter/pull/1895), [#1903](https://github.com/odvcencio/gotreesitter/pull/1903)).
- Accept complete final Go `type`, `var`, and `const` declarations without a
  trailing newline through the grammar file APIs ([#1855](https://github.com/odvcencio/gotreesitter/pull/1855)).
- Keep a bare `&` as JSX text in both TSX and JavaScript scanners ([#1709](https://github.com/odvcencio/gotreesitter/pull/1709),
  [#1797](https://github.com/odvcencio/gotreesitter/pull/1797)).
- Align Go external scanner ports with pinned C and eliminate hangs, crashes,
  and state or race defects across the fleet (including COBOL, Disassembly,
  Earthfile, Jsonnet, Nickel, reStructuredText, Fish, F#, Hurl, jq, Pug,
  Properties, ReScript, Nginx, Nim, Scala, PHP, SQL, C++, C#, Less, D, and
  earlier scanner waves; [#1715](https://github.com/odvcencio/gotreesitter/pull/1715), [#1717](https://github.com/odvcencio/gotreesitter/pull/1717), [#1725](https://github.com/odvcencio/gotreesitter/pull/1725), [#1728](https://github.com/odvcencio/gotreesitter/pull/1728), [#1729](https://github.com/odvcencio/gotreesitter/pull/1729),
  [#1731](https://github.com/odvcencio/gotreesitter/pull/1731), [#1746](https://github.com/odvcencio/gotreesitter/pull/1746), [#1750](https://github.com/odvcencio/gotreesitter/pull/1750), [#1756](https://github.com/odvcencio/gotreesitter/pull/1756), [#1757](https://github.com/odvcencio/gotreesitter/pull/1757), [#1835](https://github.com/odvcencio/gotreesitter/pull/1835), [#1837](https://github.com/odvcencio/gotreesitter/pull/1837),
  [#1882](https://github.com/odvcencio/gotreesitter/pull/1882), [#1909](https://github.com/odvcencio/gotreesitter/pull/1909), [#1912](https://github.com/odvcencio/gotreesitter/pull/1912), [#1913](https://github.com/odvcencio/gotreesitter/pull/1913)).
- Fix `ts2go` end-of-input lexer edges and NUL token names, preserve lexer
  metadata when incremental reuse sidecars grow, count bytes in shared lexer
  cursor columns, exclude impossible patterns from inferred tag queries, and
  keep selected trailing trivia in deferred result roots ([#1710](https://github.com/odvcencio/gotreesitter/pull/1710), [#1740](https://github.com/odvcencio/gotreesitter/pull/1740),
  [#1748](https://github.com/odvcencio/gotreesitter/pull/1748), [#1751](https://github.com/odvcencio/gotreesitter/pull/1751), [#1785](https://github.com/odvcencio/gotreesitter/pull/1785), [#1793](https://github.com/odvcencio/gotreesitter/pull/1793)).

### Evidence

- Certification records and route reachability at candidate base `b7d45f4e5`:
  [testdata/ccore_certificates.json](testdata/ccore_certificates.json) (206/206 built-in grammars certified),
  [roottest/admission/testdata/route_reachability.golden](roottest/admission/testdata/route_reachability.golden) (206/206 `parser_parse`
  served by core; 4,162 core / 884 legacy / 310 skip across 26 entry points),
  and [docs/grammar-dashboard.md](docs/grammar-dashboard.md) (`cmd/grammardashboard -check` enforced in CI).
- Raw graduation gate logs, 200,000-call `scandiff` runs, and 20-seed paired
  `benchstat` archives are published on the
  [`evidence` release](https://github.com/odvcencio/gotreesitter/releases/tag/evidence),
  including the public query/highlighter routing benchmark
  ([`query-public-routing-bench-e1e99b870.tar.gz`](https://github.com/odvcencio/gotreesitter/releases/download/evidence/query-public-routing-bench-e1e99b870.tar.gz))
  and the `internal/ccore` optimization passes ([#1860](https://github.com/odvcencio/gotreesitter/pull/1860), [#1906](https://github.com/odvcencio/gotreesitter/pull/1906), [#1907](https://github.com/odvcencio/gotreesitter/pull/1907)).
- Recovery parity is ratcheted in CI at **79 of 79** matching trees and
  **79 of 79** `HasError` agreement with the C reference runtime (`TestParityRecoveryBoard`,
  [#1857](https://github.com/odvcencio/gotreesitter/pull/1857)); `knownCOracleDifferences` dropped from 20 to 9.
- The exact candidate `ci [tier: heavy]` run and randomized release benchmark
  receipt are recorded with the release receipt at publication time.

## [0.58.0] - 2026-11-20

### Highlights

- 34 grammars now parse by default through `ccore`, the C-faithful parser
  core. Each passed the graduation gate in its pull request: trees and subtree
  reuse equal pinned C, and time and memory at or below the existing engine.
- Other grammars keep the existing engine, and calling code does not change.
  `parser.SetAdmissionCandidateRoute(false)` keeps one parser off the core.
- Add `LangEntry.ParseContext` and `LangEntry.ParseStrict` for cancellation and
  early-stop errors, and `Tree.RetryStopReason()`.

### Upgrade notes

- Trees for the 34 certified grammars can change where v0.57.0 differed from
  the C runtime, for example on text with syntax errors; they now match C. This
  affects callers that compare trees or node counts across versions. To keep
  the v0.57.0 engine for one parser, call
  `parser.SetAdmissionCandidateRoute(false)`; it takes effect on the next
  parse, and a tree the core built is then reparsed fresh.
  `ClearAdmissionCandidateRoute()` returns the parser to the default. The
  process-wide `SetAdmissionCandidateRouteDefault` and
  `GTS_ADMISSION_CANDIDATE` do not move certified grammars off the core.

### Added

- Add `LangEntry.ParseContext(ctx, src)` for cooperative context
  cancellation and deadlines. Existing `entry.Parse(src)` calls remain supported
  ([#1590](https://github.com/odvcencio/gotreesitter/pull/1590)).
- Add `LangEntry.ParseStrict(ctx, src)` to report early stops while preserving
  registered token-source selection. Non-nil trees remain caller-owned even
  when an error is returned. Both methods use the registered token source when
  there is one. Cancellation sets the parser's existing cancellation flag, so it
  cannot interrupt a blocking loader, scanner or token source, and a parse that
  finished before a late cancellation keeps its result
  ([#1590](https://github.com/odvcencio/gotreesitter/pull/1590)).
- Add `internal/ccore`, a C-faithful parser core: parser, stack, subtrees,
  lexer, error recovery, external scanners, edits and reuse, using only the
  standard library. It has no public API of its own; certified grammars reach
  it through the ordinary `Parser` (see Changed). On the test corpus it equals
  the C reference runtime on 1,197 of 1,198 decision traces, 1,283 of 1,283
  visible-tree digests, 1,233 of 1,233 record sets and 509 of 509 incremental
  session steps. On real files, 178 of 202 grammars are fully equal
  ([#1592](https://github.com/odvcencio/gotreesitter/pull/1592),
  [#1595](https://github.com/odvcencio/gotreesitter/pull/1595)).
- Add root adapters that build `ccore` tables from a `*Language`, the packages
  `internal/ccore/bind` and `internal/ccore/bind/bindtest`, table validation,
  and a required CI job, `ccore-equality-cgo`. On every pull request that
  changes code, the job compares the new core with pinned C for json, python, c
  and typescript
  ([#1595](https://github.com/odvcencio/gotreesitter/pull/1595)).
- Add `Tree.RetryStopReason()` and the `ParseRuntime.RetryStopReason` field. They
  report `ParseStopTimeout` or `ParseStopCancelled` when a timeout or the
  cancellation flag kept the parser from finishing its error-recovery retry and
  fallback work, and `ParseStopNone` otherwise. `ParseStopReason()` and the
  returned tree are unchanged: the stop reason stays the one of the pass that
  produced the tree, usually `ParseStopAccepted`
  ([#1600](https://github.com/odvcencio/gotreesitter/issues/1600)).

### Changed

- Serve 34 grammars through `ccore` by default. A grammar is served there
  only when its exact blob is in `testdata/ccore_certificates.json`, and only
  for the parse modes its certificate covers. A parse still uses the existing
  engine when it sets included ranges, a custom token source, parse work
  limits (`SetParseWorkLimits`) or parse-observability hooks. The grammars, by
  pull request:
  - JSON [#1665](https://github.com/odvcencio/gotreesitter/pull/1665), Diff [#1667](https://github.com/odvcencio/gotreesitter/pull/1667), Make [#1668](https://github.com/odvcencio/gotreesitter/pull/1668), Python [#1670](https://github.com/odvcencio/gotreesitter/pull/1670), GraphQL [#1672](https://github.com/odvcencio/gotreesitter/pull/1672);
  - BibTeX, Desktop Entry, Devicetree, SSH config and Textproto [#1673](https://github.com/odvcencio/gotreesitter/pull/1673);
  - Dockerfile [#1686](https://github.com/odvcencio/gotreesitter/pull/1686), Kotlin [#1695](https://github.com/odvcencio/gotreesitter/pull/1695), Erlang [#1693](https://github.com/odvcencio/gotreesitter/pull/1693), Elixir [#1671](https://github.com/odvcencio/gotreesitter/pull/1671), Cap'n Proto [#1697](https://github.com/odvcencio/gotreesitter/pull/1697);
  - Rust, Git Config, INI, Clojure, TOML, Zig, CSS and Solidity [#1676](https://github.com/odvcencio/gotreesitter/pull/1676);
  - R, Ruby, Todo.txt and Git Commit [#1699](https://github.com/odvcencio/gotreesitter/pull/1699), Go Modules [#1704](https://github.com/odvcencio/gotreesitter/pull/1704), EBNF [#1706](https://github.com/odvcencio/gotreesitter/pull/1706);
  - Objective-C [#1683](https://github.com/odvcencio/gotreesitter/pull/1683), Protobuf [#1688](https://github.com/odvcencio/gotreesitter/pull/1688), Groovy [#1691](https://github.com/odvcencio/gotreesitter/pull/1691), C [#1677](https://github.com/odvcencio/gotreesitter/pull/1677) and
    TypeScript [#1675](https://github.com/odvcencio/gotreesitter/pull/1675).
- Work counters for the certified grammars change: a fresh parse lexes the
  tokens C lexes, and an edit that starts from a malformed tree reparses fresh
  instead of reusing subtrees. Each grammar's pull request lists its
  counter-ledger rows and the reason for each.
- Run the editor-latency CI gate as one job per language, which cuts a pull
  request's CI from about two hours to about 26 minutes, and skip it for pull
  requests that change only `internal/ccore`, its harness tests or
  documentation ([#1594](https://github.com/odvcencio/gotreesitter/pull/1594)).
- Make the cgo harness repair file ownership after its Docker runs, so files
  that a root container writes into a mounted folder no longer block later
  non-root builds ([#1589](https://github.com/odvcencio/gotreesitter/pull/1589)).

### Fixed

- Compact projection: keep raw cumulative dynamic precedence through hidden
  projection, unary reductions and retained aliases, so checked additions match
  native `int32` boundary behavior ([#1588](https://github.com/odvcencio/gotreesitter/pull/1588)).
- Grammar generation: fall back to LALR when precise item-set construction
  exhausts its state budget. The old path kept the incomplete automaton, which
  gave an `ERROR` root for valid input in the regression fixture. If the
  fallback also exhausts its budget, generation returns an error instead of
  tables ([#1585](https://github.com/odvcencio/gotreesitter/pull/1585)).
- `ts2go`: stop reading the index in a designated C supertype initializer as an
  entry, which shifted the subtype table. Unsupported entries now return an
  error instead of partial metadata. This does not update the F# grammar
  ([#1584](https://github.com/odvcencio/gotreesitter/pull/1584)).
- Work-count diagnostics: make attempt counters and phase breakdowns
  exclusive, avoiding false `Overflow` reports caused by counting nested work
  twice. This applies only to `gts_workcount` builds
  ([#1591](https://github.com/odvcencio/gotreesitter/pull/1591)).
- Editor-latency gate: fix the preparation of the baseline module when shared
  harness tests import packages that the baseline lacks. Packages that the
  timing driver needs must still build
  ([#1595](https://github.com/odvcencio/gotreesitter/pull/1595)).
- Norg: the scanner ends verbatim-tag and paragraph-delimiter tokens where
  the pinned C scanner does and counts every detached marker it reads, so a
  5,382-byte document that used to stop with an error at byte 381 now parses
  to the end and matches C's tree
  ([#1674](https://github.com/odvcencio/gotreesitter/pull/1674)).
- Generated lexers: keep named string keywords as their own tokens
  ([#1642](https://github.com/odvcencio/gotreesitter/pull/1642)).
- TypeScript: preserve member names and generic fields ([#1604](https://github.com/odvcencio/gotreesitter/pull/1604)).
- JavaScript: keep the declarations that follow a stray quote ([#1701](https://github.com/odvcencio/gotreesitter/pull/1701)).
- Incremental parsing with a custom token source: retry a failed reparse from
  fresh input instead of returning the failed tree ([#1702](https://github.com/odvcencio/gotreesitter/pull/1702)).
- Parser: give each GLR stack its own lex mode for the shared lookahead, and
  revive a stack whose lex mode read a wider lookahead ([#1629](https://github.com/odvcencio/gotreesitter/pull/1629), [#1632](https://github.com/odvcencio/gotreesitter/pull/1632)); stop
  no-action re-lex steps from undoing each other ([#1630](https://github.com/odvcencio/gotreesitter/pull/1630)).
- Result trees: report error extras left beside the result root ([#1635](https://github.com/odvcencio/gotreesitter/pull/1635)).
- Make: an escaped comma stays inside a word ([#1611](https://github.com/odvcencio/gotreesitter/pull/1611)).
- `RootNodeWithOffset` and injected trees add points the way C's
  `point_add` does ([#1614](https://github.com/odvcencio/gotreesitter/pull/1614)).
- Legacy engine: bound forest searches by child end byte ([#1703](https://github.com/odvcencio/gotreesitter/pull/1703)), and synchronize
  parser switches and arena profiling so the race detector stays quiet ([#1700](https://github.com/odvcencio/gotreesitter/pull/1700)).
- `ts2go`: read character-range arrays strictly and fail closed ([#1605](https://github.com/odvcencio/gotreesitter/pull/1605)).
- Bound the pooled scratch that a tiny parse can receive ([#1613](https://github.com/odvcencio/gotreesitter/pull/1613)).
- External scanners: fourteen ports now do what their C scanners do on unusual
  input: a no-break space or a line separator where whitespace is expected, a
  NUL byte, or an invalid UTF-8 byte. Before, the
  ports of tablegen, nushell, godot_resource, julia, ron, lua, fennel, tcl,
  markdown_inline, gitcommit, powershell, luau, odin and fish could return
  another token than the C runtime on such input, for example a PowerShell
  statement terminator at U+00A0, or look at more or fewer characters
  ([#1658](https://github.com/odvcencio/gotreesitter/pull/1658)).
- External scanners: nine more ports now do what their C scanners do on
  unusual input: an embedded NUL byte, a non-ASCII space, letter or digit where
  C accepts ASCII only, or an invalid UTF-8 byte. Before, the ports of erlang,
  dockerfile, dart, kotlin, nim, r, c_sharp, markdown and ruby could return
  another token than the C runtime on such input, for example a Kotlin
  automatic semicolon, miss a Dockerfile heredoc marker that follows
  whitespace, or look at more or fewer characters
  ([#1660](https://github.com/odvcencio/gotreesitter/pull/1660)).

### Evidence

- Validation and measurement scope are recorded in the linked pull requests,
  including [#1592](https://github.com/odvcencio/gotreesitter/pull/1592) and
  [#1595](https://github.com/odvcencio/gotreesitter/pull/1595) for the `ccore`
  comparison with pinned C.
- A grammar joins the certificate list only after the one-grammar graduation
  gate ([#1663](https://github.com/odvcencio/gotreesitter/pull/1663), [#1666](https://github.com/odvcencio/gotreesitter/pull/1666); `docs/v1-design.md`). Each graduation pull request under
  Changed reports its results: correctness and reuse against pinned C, timing
  at 32 KiB, 137 KiB and 1 MiB, memory, race, and its counter-ledger changes.
  The CI job `ccore-equality-cgo` covers json, python, c and typescript; the
  other grammars rely on their own gate.
- Some graduation pull requests also timed a fresh parse and release of one
  file of about 2 KiB against pinned C in paired Go–C–C–Go cycles over 20
  seeds (the method is in the linked runs): JSON 0.43×, Python 0.44× and Diff 0.30× of C's time
  measured at `f3e39124` and `2b4f6885`
  ([runs](https://github.com/odvcencio/gotreesitter/releases/download/evidence/ccore-vs-c-fresh-f3e39124-2b4f6885.tar.gz)),
  and Kotlin 0.38× on its graduation branch
  ([runs](https://github.com/odvcencio/gotreesitter/releases/download/evidence/kotlin-direct-go-c-7576cb43.tar.gz)).
  These four are not a measurement of the release head or of the other
  grammars.
- TypeScript editing on the locked 19,950-byte W5 file, paired 20 seeds against
  the base before #1675: one-byte, 100-byte and typing edits went from 149×,
  188× and 255× of pinned C's time to 0.83×, 0.89× and 0.85× (about −99.5%)
  ([W5 job](https://github.com/odvcencio/gotreesitter/actions/runs/44699592485/job/136165477724)).

## [0.57.0] - 2026-11-07

### Highlights

- Add a pure-Go command for parsing, queries, highlights, symbols and corpus tests.
- Correct highlight priorities and inheritance, with explicit upgrade notes for changed captures.
- On pinned fixtures, legacy YAML parse time fell 5.39% over 20 paired runs;
  a compact 1 MiB Go parse allocated 17.52% fewer bytes ([#1486](https://github.com/odvcencio/gotreesitter/pull/1486), [#1504](https://github.com/odvcencio/gotreesitter/pull/1504)).

### Upgrade notes

- `grammars.JSONTokenSource`, `NewJSONTokenSource` and `NewJSONTokenSourceOrEOF`
  are removed, and the registry no longer routes `json` through a token source.
  To upgrade, call `parser.Parse(src)` where you called
  `ParseWithTokenSource(src, grammars.NewJSONTokenSourceOrEOF(src, lang))`, and
  `parser.ParseIncremental(src, old)` for incremental parses. Drop
  `WithTokenSourceFactory` from highlighters and taggers for JSON. Code that
  calls `entry.TokenSourceFactory(...)` without a nil check must check for nil
  and fall back to `Parse`. Trees differ from the old ones on 6 JSON files in the
  test corpus, and in each of them only the DFA tree matched C.

- `Highlight` and its incremental and UTF-16 variants no longer return a range
  for a `spell`, `nospell`, `conceal`, `none`, underscore-prefixed or
  locals-directive capture. Code that reads a `spell`, `none` or underscore
  capture from `Highlight` no longer receives it.
- Injected child layers keep their own pattern order on identical spans, as a
  standalone file does. Before, a layer lost its pattern indexes and the order of
  the matches decided. In a Markdown fence of starlark, `{` changes from
  `punctuation.bracket` to `punctuation.special`.
- On a span that an injected language and its host both capture, the injected
  capture now wins. Before, the host's capture won unless it came from the first
  pattern of the host's query.
- Queries that set `(#set! priority N)` now resolve overlaps by priority. Before,
  the directive had no effect and the narrower capture won. Sixteen shipped
  queries set a priority. In the diff query, the `---`, `+++`, `-` and `+`
  markers now take `diff.minus` or `diff.plus` instead of `punctuation.special`.
  In hare, `:outer` in `break :outer;` is one `label` range where it was a
  `punctuation.delimiter` range and a `variable` range, and in tablegen, `!add` is
  one `function` range where it was a `punctuation.special` range and a
  `function` range.

- `ExternalVM` scanner APIs are removed. Implement a Go
  `gotreesitter.ExternalScanner` instead ([#1536](https://github.com/odvcencio/gotreesitter/pull/1536)).
- The `grammars` facade drops per-language scanner aliases and unused helpers,
  including `DecodeAndCertifyLanguageBlob`. Import `grammars/runtime` for the
  equivalents exported there ([#1536](https://github.com/odvcencio/gotreesitter/pull/1536)).
- Replace `corpuscheck.RunLanguageLimited` with `RunLanguageWithOptions` and
  `RunOptions{MaxCases: n}` ([#1536](https://github.com/odvcencio/gotreesitter/pull/1536)).
- The `tsquery` command now requires `-lang`. Supply the registered grammar
  name so the query is compiled and validated before code generation
  ([#1537](https://github.com/odvcencio/gotreesitter/pull/1537)).
- Use `gotreesitter test` in place of the standalone `corpuscheck` command.
  Corpus mismatches return exit status 1; an empty selection or a requested
  language that cannot run returns status 2 ([#1524](https://github.com/odvcencio/gotreesitter/pull/1524)).
- Callers can no longer use a nil root to recognize an accepted parse with no
  syntax nodes. Check the input itself for an empty byte slice and inspect
  `HasError()` for parse errors ([#1543](https://github.com/odvcencio/gotreesitter/pull/1543)).
- Curated and inherited highlight queries change some capture names. Check
  themes that map built-in captures to colors ([#1539](https://github.com/odvcencio/gotreesitter/pull/1539)).

### Added

- Add `cmd/scannercert`, a report-only tool that replays external scanner calls
  from saved state and reports any difference from the live result. It grants no
  incremental-reuse approval and changes no scanner capability flag
  ([#1518](https://github.com/odvcencio/gotreesitter/pull/1518)).

- Add the pure-Go `gotreesitter` command for parsing, querying, highlighting,
  tags, outlines, code patterns and corpus tests. It accepts files or standard
  input and supports JSON output ([#1524](https://github.com/odvcencio/gotreesitter/pull/1524)).
- Add `LangEntry.Parse`, `NewParser` and `NewHighlighter` helpers that use the
  entry's registered token source when one is available ([#1537](https://github.com/odvcencio/gotreesitter/pull/1537)).

### Changed

- Make the highlighter return only captures that name a color. It no longer
  returns private captures (a leading underscore), `@spell`, `@nospell`,
  `@conceal`, or the directives of a locals query (`@local.scope`,
  `@local.reference`, `@local.definition`, `@local.definition-value` and
  `@local.definition.*`); predicates and directives still read them. `@none`
  clears the colors of its own priority beneath it, including the color of an
  enclosing capture of that priority, and is not returned. It does not clear a
  capture of a lower priority, so the reset that the Markdown query puts on a
  fence leaves the injected language's own colors, such as zig's strings at
  priority 95. This follows the convention nvim-treesitter documents for
  `@none`; tree-sitter-highlight and Neovim's own highlighter keep the enclosing
  color under an inner `@none` node. `(#set! priority N)` sets the priority of a
  pattern's captures, with a default of 100. Injected child queries follow the
  same rules, and at equal priority an injected capture wins over the host's
  capture on the same span. A VHDL comment keeps its `@comment` color, and a
  private capture such as `@_key` no longer hides the color of its node
  ([#454](https://github.com/odvcencio/gotreesitter/issues/454)).
- Remove the BitBake, Corn, DTD, Templ, and Wolfram result-compatibility
  arms. None of them rewrote a node on any registered witness, and the trees
  on the production, compact, forest, and incremental routes are the same with
  the arms removed. `ParseRuntime().NormalizationPasses` and the
  `GTS_DISPATCHER_CENSUS` output no longer list a `dispatch.<language>` pass
  for these five languages. The five languages are now eligible for
  compact-tail elision. The Perl arm stays: it still regroups `push @a => ...`
  arguments the way locked C does.

- Reduce YAML parse time and allocation. The YAML scanner caches the current
  rune within each request ([#1486](https://github.com/odvcencio/gotreesitter/pull/1486)), prepares its scanner bindings once
  ([#1491](https://github.com/odvcencio/gotreesitter/pull/1491)) and keeps indentation type and width in one frame stack ([#1514](https://github.com/odvcencio/gotreesitter/pull/1514)).
  The cached-rune change cut legacy YAML parse time by 5.39% (p=.004, 20 pairs);
  the prepared bindings cut ordinary YAML parse time by 2.60% (p=.028).

- Reduce memory on the compact parse route. Allocated bytes for a fresh 1 MiB
  Go parse fall 17.52% (453,602,488 to 374,143,160 B/op, p<.001) because public
  subtrees now live in 64K-record blocks ([#1504](https://github.com/odvcencio/gotreesitter/pull/1504)). Graph nodes shrink from 24
  to 16 bytes ([#1500](https://github.com/odvcencio/gotreesitter/pull/1500)) and no longer copy the whole arena when it grows
  ([#1502](https://github.com/odvcencio/gotreesitter/pull/1502)). Dependency and lexer-history allocations also shrink ([#1480](https://github.com/odvcencio/gotreesitter/pull/1480));
  allocation for a 20 KB query compile falls from 140,563 to 10,512 B. Timing
  differences were inconclusive. The compact route is not the default for every
  language.

- Parse JSON with the grammar's own DFA lexer, and delete its hand-written token
  source (`grammars/runtime/json_lexer.go`). Both paths were compared with the
  locked C parser on 303 JSON files: the DFA path matched C on 303 files, and the
  token source on 297. No file matched C only through the token source.
  `LangEntry.TokenSourceFactory` is now nil for JSON, so `ParseFile`,
  `ParseFilePooled` and the other registry helpers use `Parser.Parse`. The Java
  token source stays: it is the only implementation of the end-of-file comment
  append proof, and without it typing at the end of a trailing comment in a
  Java file runs a hidden fresh parse on every keystroke. C, C++ and authzed
  also keep their token sources: C matched C on 4 corpus files where the DFA path
  did not, and the C++ token source matches C on a malformed class body that the
  DFA path parses without an error.

- Compose highlight queries from first-line `; inherits:` directives and add
  curated query coverage, including Apex, Vue, V, Typst and HLSL. Imported
  queries carry source and license attribution ([#1539](https://github.com/odvcencio/gotreesitter/pull/1539)).
- Scan YAML comment content in batches ([#1567](https://github.com/odvcencio/gotreesitter/pull/1567)).
- Reduce DFA, publication and read-history overhead in certified Go incremental
  parsing. Unsupported or unproven reuse retains fresh verification
  ([#1570](https://github.com/odvcencio/gotreesitter/pull/1570)).
- Publish compact parse results through owned node views and preserve recovery
  and scanner-history checks ([#1569](https://github.com/odvcencio/gotreesitter/pull/1569)).

- Page compact compatibility snapshots and cap the scrubbed workspace retained
  between calls. On the qualified roughly 2 KiB TypeScript fixture, allocated
  bytes fell from 167.425 to 3.139 KiB per parse; the separate 1 MiB probe's peak
  RSS fell from 294,732 to 165,056 KiB ([#1577](https://github.com/odvcencio/gotreesitter/pull/1577)).

### Fixed

- Go: make compact recovery return `(source_file (ERROR))` for `,`, as the C
  parser does. Reuse completed Scala snippet roots, which removes about 17 MB of
  allocation for malformed 24-30 byte Scala inputs ([#1452](https://github.com/odvcencio/gotreesitter/pull/1452)).
- TypeScript and TSX: parse an async generic arrow such as
  `async <T>(v: T): Promise<T> => v` correctly instead of as a
  `binary_expression` ([#1483](https://github.com/odvcencio/gotreesitter/pull/1483)).
- TypeScript and TSX: parse generic tagged template calls such as
  ``tag<string[]>`text` `` instead of reading them as comparisons or failing
  ([#1515](https://github.com/odvcencio/gotreesitter/pull/1515)). This regenerates `typescript.bin` and `tsx.bin`.
- Generated grammars: keep the span of a consumed hidden newline when a
  newline-or-NUL terminator follows ([#1513](https://github.com/odvcencio/gotreesitter/pull/1513)). None of the 206 shipped grammars
  takes the changed branch.
- 32-bit builds: fix a panic when a parser state with the high bit set became a
  negative `int` in a bounds check ([#1485](https://github.com/odvcencio/gotreesitter/pull/1485)).
- Compact projection: publish hidden-supertype ancestry and synthetic-root
  metadata exactly. The Go supertype query failed before this fix ([#1484](https://github.com/odvcencio/gotreesitter/pull/1484)).

- Make: accept builtin names such as `$(file)` and `${dir}` as variable
  references, including nested expressions, while preserving function calls
  ([#1561](https://github.com/odvcencio/gotreesitter/pull/1561)).
- Kotlin: preserve queued reduction alternatives for the certified shipped
  grammar, including the generic-call regression cases ([#1568](https://github.com/odvcencio/gotreesitter/pull/1568)).
- Accepted parses with no syntax nodes now return a zero-width `ERROR` root
  instead of a nil root, matching locked C on the affected cases ([#1543](https://github.com/odvcencio/gotreesitter/pull/1543)).
- Generated C exports for pre-ABI-15 grammars compile against the pinned runtime
  headers while retaining the older lexer-mode table layout ([#1579](https://github.com/odvcencio/gotreesitter/pull/1579)).

- PowerShell: update the pinned grammar and scanner so native arguments such
  as comma lists, bare `--` and `-`, attached option values and trailing `&`
  parse cleanly. The replay preserves the original contributor's work
  ([#1576](https://github.com/odvcencio/gotreesitter/pull/1576), [#1574](https://github.com/odvcencio/gotreesitter/pull/1574)).

- Keep trailing comments outside recovered `ERROR` nodes when an ancestor
  recovery path contains a discontinuity ([#1580](https://github.com/odvcencio/gotreesitter/pull/1580)).

### Evidence

- Validation and measurement scope are recorded in the linked pull requests,
  including the [qualified Go incremental run](https://github.com/odvcencio/gotreesitter/actions/runs/42080641055),
  [#1569](https://github.com/odvcencio/gotreesitter/pull/1569) and [#1579](https://github.com/odvcencio/gotreesitter/pull/1579). The release receipt binds the final commit and its full manual CI run.

## [0.56.0] - 2026-10-13

### Added

- Add opt-in Python, JavaScript, TypeScript and TSX declaration, signature and
  call-argument facts through the existing grammar-owned options. Share symbol
  sets, binding selectors and parameter extraction while preserving Go and
  legacy outputs. Include Python unpacking and keyword arguments, JavaScript
  named function bindings, TypeScript optional parameters and typed members,
  and standalone constructor arguments in JavaScript, TypeScript and TSX.
  Type shapes remain types-only; defaults and member modifiers are omitted
  ([#1435](https://github.com/odvcencio/gotreesitter/issues/1435)).

- Complete opt-in Go declaration facts with embedded fields, interface embeddings
  and dotted anonymous-struct containers. Add `FactSignatures` and
  `FactCallArguments` through parallel grammar-owned rule options, preserving
  exact parameter type text and argument order/ranges. Function literals and
  function types have no signature facts; other languages remain out of scope
  ([#1435](https://github.com/odvcencio/gotreesitter/issues/1435)).

- Add opt-in Go declaration facts through `NewFactProgramWithOptions`,
  `FactDeclarations`, and `WithDeclarationRules(grammars.DeclarationRules(entry))`.
  `FactSet.Declarations` contains separate package variable and constant names,
  named struct fields, explicit interface methods, aliases, type shapes, and
  member containers. `NewFactProgram`, `DefinitionSpan`, `Definitions`, and
  `FactAll` retain their existing contracts
  ([#1435](https://github.com/odvcencio/gotreesitter/issues/1435)).

### Changed

- Add bounded lexer-read certificates for incremental subtree reuse. Keep fresh
  verification when scanner history, recovery, or ownership remains unproven
  ([#1402](https://github.com/odvcencio/gotreesitter/pull/1402)).
- Extend certified incremental reuse to Go, Java, JavaScript, TypeScript,
  Python, Rust, C, and C++
  ([#1413](https://github.com/odvcencio/gotreesitter/pull/1413)).
- Reuse certified ASCII run edits in Lua, Nickel, Starlark, Properties, and
  FIRRTL; keep fresh parsing for unsupported edits
  ([#1412](https://github.com/odvcencio/gotreesitter/pull/1412)).
- Bound external-scanner checkpoint memory growth
  ([#1410](https://github.com/odvcencio/gotreesitter/pull/1410)).
- Retain certified subtree reuse for large edits without a redundant fresh
  parse. Keep fresh verification for unproven histories and recovery results
  ([#1421](https://github.com/odvcencio/gotreesitter/pull/1421)).
- Reduce compact-route runtime and acceptance costs, including end-of-file
  completion for owned YAML document streams
  ([#1434](https://github.com/odvcencio/gotreesitter/pull/1434)).
- Reuse authenticated private scanner checkpoint copies, share immutable
  owned-lexer metadata, and validate each checkpoint with one retained-record
  lookup. Owned YAML parses allocate less and run faster
  ([#1446](https://github.com/odvcencio/gotreesitter/pull/1446),
  [#1447](https://github.com/odvcencio/gotreesitter/pull/1447),
  [#1448](https://github.com/odvcencio/gotreesitter/pull/1448)).

### Fixed

- Keep an earlier TSX generic call intact when a typed function is appended
  after it, instead of reparsing the call as a binary expression
  ([#1443](https://github.com/odvcencio/gotreesitter/issues/1443)).
- Retain reduction alternatives for incomplete scanner histories, so the Go
  input `Foo[int](Foo[int](a))` matches locked C again
  ([#1434](https://github.com/odvcencio/gotreesitter/pull/1434)).
- Keep a new blended-lineage marker when the same alternative-set members are
  republished, and invalidate stale reused-lineage proofs
  ([#1447](https://github.com/odvcencio/gotreesitter/pull/1447)).
- Record every discarded live alternative in the parse-wide pruning state,
  independently of diagnostic counters, so pruned parses never publish an
  incremental-reuse certificate. Pruned large recovery edits now receive fresh
  verification, and the GSS eight-link cap regression is fixed. Six large-edit
  token-work cells carry exact exemptions that expire with certificate v2
  ([#1440](https://github.com/odvcencio/gotreesitter/pull/1440)).
- Include Go type declarations, aliases, parenthesized types and explicit
  interface methods in inferred Go tags and outlines
  ([#1438](https://github.com/odvcencio/gotreesitter/pull/1438)).
- Preserve YAML syntax errors and recovered nodes during result compatibility
  normalization ([#1400](https://github.com/odvcencio/gotreesitter/issues/1400)).
- Include `ERROR` roots and children in `Node.SExpr` even when recovery leaves
  their named flag unset ([#1400](https://github.com/odvcencio/gotreesitter/issues/1400)).
- Preserve C recovery state across edit sessions and complete long EOF
  reductions without a false iteration-limit stop
  ([#1416](https://github.com/odvcencio/gotreesitter/pull/1416)).
- Match locked C's AWK scanner token boundaries and recovered histories
  ([#1420](https://github.com/odvcencio/gotreesitter/pull/1420)).
- Correct conflict ordering, scanner behavior, and missing-token recovery for
  TypeScript, Bash, C++, C#, Swift, Dart, and SQL
  ([#1414](https://github.com/odvcencio/gotreesitter/pull/1414)).
- Preserve verified fresh results when a large-edit retry would discard them
  ([#1408](https://github.com/odvcencio/gotreesitter/pull/1408)).
- Require incremental verification to match fresh stop reasons and preserve
  recovery results across edit sessions
  ([#1409](https://github.com/odvcencio/gotreesitter/pull/1409)).
- Preserve operation deadlines, propagate verifier errors, and authenticate
  the concrete lexer before trusting EOF reuse proofs
  ([#1426](https://github.com/odvcencio/gotreesitter/pull/1426)).
- Preserve recovered YAML mappings after unclosed flow sequences followed by
  comments or single-quoted scalars
  ([#1424](https://github.com/odvcencio/gotreesitter/pull/1424)).
- Preserve `HasError()` when hidden missing tokens are removed from the
  public tree, including malformed COBOL program names
  ([#1419](https://github.com/odvcencio/gotreesitter/pull/1419)).

### Maintenance

- Distinguish historical AWK raw-tree receipts from current parser results
  ([#1422](https://github.com/odvcencio/gotreesitter/pull/1422),
  [#1424](https://github.com/odvcencio/gotreesitter/pull/1424)).
- Extend required locked-C CI coverage for scanner and lexer regressions and
  JavaScript/TypeScript edit sessions
  ([#1425](https://github.com/odvcencio/gotreesitter/pull/1425)).

### Publication exception

On 2026-10-04, the owner authorized the v0.56.0-only tag-creation exception.
The exception permits publication without a workflow-only tag-creation actor rule.
All other gates remain mandatory under
[the release process](docs/releasing.md#tag-creation-rule-gap).
This standard minor release still requires full CI and performance evidence for
the exact candidate, a signed receipt, and protected release environment approval.

## [0.55.1] - 2026-09-26

### Fixed

- Restore the Python initial stack cap of two when the source has no possible unpacking expression.
  Keep eight stacks for possible unpacking and preserve explicit stack overrides
  ([#1290](https://github.com/odvcencio/gotreesitter/pull/1290)).
  The report's inline generator builds 371,146 work nodes instead of 623,912.
  Production fresh parsing fell from 267.331 to 161.811 ms; the tree retains 59,105 nodes.
  The seven list-splat fixtures still match locked C. Django retains six differences across 2,932 files.
- Preserve conflict forks beyond stack depth 4,096 and reset the dispatch guard when reductions reach a new minimum depth
  ([#1291](https://github.com/odvcencio/gotreesitter/pull/1291)).
  C now returns clean, complete trees for 4,091 functions and up to 65,536 string calls in one function.
  Both lexers pass fresh, incremental, and locked C comparisons at the tested counts.
  At 8,192 calls, TokenSource parsing fell from 2,445.8 to 115.7 ms.
  The deterministic finite automaton (DFA) lexer fell from 2,425.1 to 123.7 ms.
- Remove a duplicate clone during hidden-node alias materialization
  ([#1292](https://github.com/odvcencio/gotreesitter/pull/1292)).
  Scala work nodes fell from 168,685 to 149,592 on both routes; the tree retains 57,281 nodes.
  Production fresh parsing fell from 73.565 to 70.638 ms.
  Work remains 4.5% above the old grammar's 143,197 nodes.
- Extend the poor-yield reuse guard to roots with more than four children
  ([#1292](https://github.com/odvcencio/gotreesitter/pull/1292)).
  A Dart proxy fixture now retries fresh for expensive edits and retains profitable suffix reuse.
  Production insertion fell from 240.990 to 123.209 ms; deletion fell from 718.243 to 123.759 ms.

### Documentation

- Align the roadmap, repository map, and agent workflow with the owner's v1 design
  ([#1329](https://github.com/odvcencio/gotreesitter/pull/1329)).
  This patch adds no public API or admission-default change.

### Measurement scope

The linked pull requests contain separate correctness and performance evidence.
Each completed the randomized Go benchmark trio with 20 shuffle seeds and 750 ms per case.
The runs used one process per seed and `GOMAXPROCS=1`.
No primary timing change was significant; primary allocations stayed at eight, five, and zero per operation.
These Linux measurements do not establish Windows performance.
Python uses the reporter's inline generator. Dart uses a 137 KiB proxy with 45.4% baseline reuse.
The reporter measured 41.8% Dart reuse; the exact fixture remains unverified.
Scala compact timing varied, with some medians increasing despite fewer work nodes.
The standard Scala grammar importer still rejects `_end_marker_named_tail`; focused locked C checks pass.
C corpus results remain 23/25 clean files and 20/25 deep matches.

### Publication exception

On 2026-09-26, the owner authorized the v0.55.1-only tag-creation exception.
The exception permits publication without a workflow-only tag-creation actor rule.
All other gates remain mandatory under [the release process](docs/releasing.md#tag-creation-rule-gap).
This urgent patch addresses the Python regression and false C errors reported in [#454](https://github.com/odvcencio/gotreesitter/issues/454).
Waiting prolongs Python keystroke delays and false errors in valid C documents.

### Known gaps

- [#1280](https://github.com/odvcencio/gotreesitter/pull/1280) remains open and excluded.
  Transient-error incremental trees, `ERROR` roots with false `HasError()`, and diff and LESS edit mismatches remain unresolved.
- C# still misses the sub-second target at 137 KB. This patch contains no C# merge-preflight optimization.
- Scala retains extra work from the refreshed grammar and seven existing suffix gaps.
- VHDL inner `@spell` captures, blank HTTP comments, and compact sibling traversal remain unresolved.
- Six Django tree differences, two CSV comma witnesses, and the PHP compact recovery winner remain open.

## [0.55.0] - 2026-09-24

### Added

- Add `WithHighlighterAdmissionCandidateRoute` to select the route for the
  document parser and injected parsers ([#1281](https://github.com/odvcencio/gotreesitter/pull/1281)).
- Add optional compact parser telemetry for peak frontier headers and derivations
  ([#1285](https://github.com/odvcencio/gotreesitter/pull/1285)).
  Locked C checks cover three fresh JSON trees and seven fresh CSV witnesses.
  One incremental edit per language also matches with subtree reuse.

### Changed

- Give explicit process settings priority over the language admission allowlist.
  A parser override still has first priority. The allowlist now widens only
  the implicit default. This behavior change requires a minor release.
  Both `SetAdmissionCandidateRouteDefault(false)` and
  `GTS_ADMISSION_CANDIDATE=0` keep production selected
  ([#1281](https://github.com/odvcencio/gotreesitter/pull/1281)).

### Fixed

- Ignore `Accept` when the compact reduction collector checks whether a source can shift
  ([#1284](https://github.com/odvcencio/gotreesitter/pull/1284)).
  Four strict Scala witnesses match locked C without compact fallback.
- Elect accepted material paths inside the winning compact recovery group
  ([#1286](https://github.com/odvcencio/gotreesitter/pull/1286)).
  Preserve acceptance identity across grammar forks and closed error regions.
  Decline unsupported paths without publishing a guessed tree. The PHP compact request still falls back before acceptance.
- Bound end-of-file (EOF) recovery versions before allocating reduction parents
  ([#1287](https://github.com/odvcencio/gotreesitter/pull/1287)).
  Apply the native symbol-zero trial only to the certified Scala grammar blob.
  The Scala suffix suite records 50 exact matches and seven unchanged gaps across 57 cases.
  The 104,681-byte Swift witness completes without truncation or a memory stop.
- Prevent overlapping Python `escape_sequence` nodes when escaped backslashes
  precede a newline. All 18 fixtures now match the locked C tree on both routes;
  12 matched before the fix. Fixes [#1275](https://github.com/odvcencio/gotreesitter/issues/1275)
  ([#1276](https://github.com/odvcencio/gotreesitter/pull/1276)).
- Preserve Python `list_splat` binding for attribute and subscript suffixes
  during mixed flat and graph stack merges. Seven C fixtures match on both routes.
  Exact C tree differences across 2,932 Django files fell from 101 to 6.
  Fixes [#1274](https://github.com/odvcencio/gotreesitter/issues/1274)
  ([#1277](https://github.com/odvcencio/gotreesitter/pull/1277)).
- Reject query runs that cannot reach a required successor before enumerating
  capture combinations. Preserve highlight capture order for identical spans
  and prefer a highlight over `@spell`. Report quantified roots as non-rooted
  in `IsPatternRooted` ([#1278](https://github.com/odvcencio/gotreesitter/pull/1278)).
  The production query on 755 Nushell comments fell from 16,577.358 to 0.360 ms.
  Full highlighting of that 8 KB file took 20.132 ms after the change.
- Cache raw-shape error costs during generalized left-to-right (GLR) elections.
  Bound graph reachability checks and reject impossible merges earlier
  ([#1279](https://github.com/odvcencio/gotreesitter/pull/1279)).
  The reporter's C# fixture changed from quadratic growth to approximately linear growth.
  Production parsing at 32 KB fell from 12,662 to 900 ms.
  A separate 137 KB run measured a 3,008 ms median after the final merge precheck.
- Stop Make forest rescue at the first dead end when it cannot accept recovery.
  A reconstructed 3.5 KB fixture with an early error fell from 27,377.173 to
  13.015 ms on production ([#1282](https://github.com/odvcencio/gotreesitter/pull/1282)).
- Build C-certified HTTP sections directly for newline-terminated, nonblank
  `# ` comments under the certified grammar hash. Preserve deadlines and
  memory budgets; disable incremental reuse for these direct trees
  ([#1282](https://github.com/odvcencio/gotreesitter/pull/1282)).
  Production parsing at 32 KB fell from 2,160.112 to 1.657 ms.
  The result now matches the complete C tree instead of returning one error node.
  Maximum resident memory fell from 2,178,624 to 12,892 KiB.
- Stop incremental reuse with low yield after bounded work and retry a fresh parse.
  The guard requires an early edit, a live graph fork, and at most four root children.
  The guard applies across grammars ([#1282](https://github.com/odvcencio/gotreesitter/pull/1282)).
  Production insertion in the reconstructed 137 KB Dart fixture fell from
  258.646 to 119.063 ms. Maximum resident memory fell from 220,912 to 123,796 KiB.

### Measurement scope

These measurements come from the linked pull requests on Linux amd64.
They do not establish Windows performance. C# runs used the reporter's exact
fixture; Make, HTTP, and Dart used deterministic reconstructions.
Host load varied during the C# sweeps. The Nushell baseline used one repetition;
the result after the change used the median of three repetitions.

PR #1282 completed the standard Go trio with 20 shuffle seeds and 750 ms per benchmark.
It used one process per seed, `GOMAXPROCS=1`, and `GOWORK=off`.
The benchmark comparison found no significant time change:

| Benchmark | Before ns/op | After ns/op | B/op, unchanged | allocs/op, unchanged |
| --- | ---: | ---: | ---: | ---: |
| Full parse | 3,456,000 | 3,411,000 | 1.224 KiB | 8 |
| Single-byte edit | 91,310 | 90,720 | 386 | 5 |
| No edit | 3.307 | 3.294 | 0 | 0 |

The linked pull requests contain reproduction commands and separate correctness evidence.

PRs #1284–#1287 each record 20-seed randomized comparisons without significant changes in the three primary parse times.
PR #1285 shared its host with another workload; its timing evidence has that limit.
PR #1286 measured 111,092 KiB maximum resident memory for a 512 KiB Go parse.
PR #1287 measured warm Swift maximum resident memory of 257,440 KiB before and 257,332 KiB after the change.
Its primary allocation counts remained 8, 5, and 0.

### Publication exception

On 2026-09-24, the owner approved a one-time tag-creation exception for v0.55.0.
The exception permits publication without a workflow-only tag-creation actor rule.
All other gates remain mandatory under [the release process](docs/releasing.md#tag-creation-rule-gap).

### Known gaps

- [#1280](https://github.com/odvcencio/gotreesitter/pull/1280) remains open and is excluded.
  Transient-error incremental trees and the diff and LESS edit mismatches remain unresolved.
  Its locked C gate still fails for malformed JavaScript, LESS, and TOML fixtures.
- C# still takes about three seconds at 137 KB on the measured host.
  Graph stack merges remain under investigation; the sub-second target remains open.
- Scala remains unresolved. A Linux bisect identifies grammar update `74159ec1b`
  as the fresh-parse regression trigger. Linux edits did not reproduce the
  Windows slowdown. Preserve the new grammar's coverage while investigating its cost.
- Blank HTTP `# ` comments retain the existing parser route and need a locked C regression.
- Six Django files retain separate C tree differences after the Python splat fix.
- CSV `,` and `a,b,` still differ from locked C on both parser routes.
- The PHP compact recovery winner remains open; the generated corpus records 6 of 25 exact deep matches.
- Seven Scala suffix gaps predate the EOF recovery bound. Other grammar blobs retain the exact EOF row.

## [0.54.0] - 2026-09-23

### Added

- Add `FactProgram.ExtractInto` to reuse caller-owned fact storage across trees.
- Add a per-language admission allowlist (empty by default) so a later change
  can graduate one language's compact route without flipping the global
  default.
- Add the `admission_route_performance_sanity` CI gate, comparing the compact
  route against the production route in-process, interleaved, on a fixed
  9-language corpus.

### Changed

- Default the compact ("candidate") admission route to off. A benchmark
  host's harness measured it 1.1x to 2.2x slower than production on typical
  files across Python, Rust, Markdown, Lua, CSS, Bash, and Go, and
  TypeScript/YAML paid for both routes on every parse (compact declines, then
  production reparses). Set `GTS_ADMISSION_CANDIDATE=1` (or `true`/`on`/`yes`)
  to opt back in.
- Throttle the compact scheduler's memory-footprint poll: recompute the exact
  footprint on the first poll of a parse attempt, every 64th poll after it, or
  whenever a cheap, O(1) capacity-based growth proxy shows growth covering
  1/16th of the configured budget since the last exact check. This bounds
  worst-case overshoot by construction, not just by dispatch count. Measured
  peak-footprint overshoot: 1.25-2.16% over budget on an adversarial witness.
- Make `ExternalLexer`'s read-frontier tracking lazy: skip the frontier
  recompute once the recorded values already provably cover the current
  position. This benefits every route that uses an external scanner (YAML,
  Python, Markdown, Bash, and others), not just the compact route.

### Fixed

- Preserve explicit end-token acceptance when importing and minimizing C lexer
  states. Regenerate CSV from its locked C source. Older blobs retain their
  end-of-input fallback.
- grammargen gives a named `token.immediate()` terminal with a string body the
  same specificity bonus that an inline one gets. The lexer again accepts the
  immediate terminal instead of a plain string literal with the same text.
  Swift `var opt: Int?` parsed with an ERROR after a table rebuild, because the
  anonymous `?` won the same-span tie over `_immediate_quest`. Pattern-bodied
  named immediate terminals keep their authored precedence.
- Fix `parser_result_yaml.go` silently clearing `HasError()` for a lone
  unmatched YAML flow-collection opener (for example a bare `[` at end of
  input), which diverged from the C reference's `(ERROR ...)` shape. The
  production route now declines recovery for a bare `[`/`{` and promotes an
  all-`ERROR` reduction to the `ERROR` root itself. This bug predates this
  release; the compact-route default flip is what exposed it.
- The scanner fuzz allocation check now measures the minimum across 5 samples
  instead of requiring every re-run to exceed budget, removing a transient
  GC-timing false failure. The byte-budget assertion is skipped under the
  race detector, where instrumentation noise swung a measured TotalAlloc delta
  for the same input from about 66KB to about 29MB (more than 400x) and could
  no longer separate noise from a real finding. The elapsed-time check and the
  parser memory budget (`WithParserPoolMemoryBudgetBytes`) remain the hard
  bounds under `-race`.
- Invalidate the GLR shape-prefix cache only when a stack merge rewrites a
  link 0, not on every successful merge. A fixed nesting depth that forks and
  merges on every token used to rewalk the whole spine on the next head hash,
  which turned the parse superlinear past depth 1600 (issue #454). An
  extra-link-only merge now keeps its exact cached prefixes.
- Resume C and Java `TokenSource` scanning from the still-valid queued
  literal-tail tokens, instead of resetting and relexing, when incremental
  reuse resumes inside an already-queued string or character literal. The
  reset path used to drop the queue and misread the remaining bytes, so the
  incremental tree could differ from a fresh parse.
- Track reused bytes for plain `ParseIncremental`, not only for
  `ParseIncrementalProfiled`, so the reuse-budget stop arms on both entry
  points. `ParseIncremental` allocates no timing record, so a reuse-hostile
  edit taken through that entry point never armed the stop before this fix.
- Exempt extra (comment and whitespace) leaves from the compact incremental
  reuse proof. One unproven extra leaf used to disable incremental reuse for
  the whole compact tree; an ordinary leaf still requires a proof.
- Fall back to a fresh full parse when `ParseIncremental` receives an old
  tree with no recorded `Tree.Edit` call and a new source of a different
  length. The incremental path used to trust stale byte positions against
  the new source in that case, with no error or `ParseStoppedEarly` signal.
- Route every Groovy incremental parse through a fresh full parse. The
  Groovy grammar table derives a function-call juxtaposition only for a
  block's first statement, so spliced incremental reuse could produce a tree
  that a fresh parse of the same bytes never produces. Groovy's incremental
  performance is unchanged; parity with a fresh parse is now guaranteed
  instead of usually holding.

### Known gaps

- COBOL's column-dependency edit-invalidation over-invalidates a later-line
  token after an earlier-line, non-crossing edit. This is fail-safe (extra
  reparse work, not a wrong tree); COBOL does not support incremental reuse
  today, so it has no current observable effect. Root cause is out of scope
  for this release.

### Breaking Changes

- `GTS_ADMISSION_CANDIDATE` now defaults off; its meaning is inverted from the
  prior release. Set it to `1`, `true`, `on`, or `yes` to keep the compact
  route on.

### Performance evidence

A benchmark host's harness measured the default route's in-process Go/C
ratio across three independent interleaved runs on a fixed 9-language
typical-file corpus, comparing this release's candidate code against the
prior default:

| lang | before | after | speedup |
| --- | ---: | ---: | ---: |
| go | 5.97x | 5.42x | 1.10x |
| python | 2.87x | 1.54x | 1.86x |
| typescript | 3.17x (100% fallback) | 2.31x | 1.37x |
| rust | 5.06x | 2.53x | 2.00x |
| yaml | 3.56x (100% fallback) | 2.34x | 1.52x |
| bash | 3.65x | 2.08x | 1.75x |
| markdown | 6.36x | 2.87x | 2.22x |
| lua | 4.66x | 2.33x | 2.00x |
| css | 4.60x | 2.36x | 1.95x |

The lever-2 overshoot-bound refinement (dominant-capacity growth trigger) cost
nothing measurable; the ratio table is unchanged within run-to-run noise after
it landed. Source: #1264. A downstream #454 report attributes its resolved
regressions to the production route becoming the default.

## [0.53.0] - 2026-09-19

### Release overview

- This release fixes public API contract faults and C-parity gaps that a
  repository audit found. It also includes the maintenance work merged after
  v0.52.0.
- Each parse applies its timeout once. Tree handles are safe to release in
  the C order. Incremental reuse is correct for edit sequences and changed
  included ranges.
- The default memory budget grows with the input size, so valid large inputs
  no longer stop early.
- Reserved words, query predicates, and generated grammar tables match C in
  more cases.
- Eligible fresh parses use the compact parser by default. Unsupported cases
  retain the legacy fallback. This release does not complete compact parser
  graduation.

### Performance evidence

Paired randomized benchmarks compare v0.52.0 with the v0.53.0 candidate code at
`48503fef`. The run used 20 shuffle seeds, alternating order, `-benchtime=750ms`,
`GOMAXPROCS=1`, and the `gts_parsercorephase0` tag. It ran in the harness
container with 4 GiB of memory and one pinned CPU (Intel Core Ultra 9 285).

| Benchmark | v0.52.0 | v0.53.0 | Change |
| --- | ---: | ---: | ---: |
| `BenchmarkGoParseFullDFA` | 13.099 ms, 258.6 KiB, 42 allocs | 9.637 ms, 226.5 KiB, 37 allocs | -26.43% time |
| `BenchmarkGoParseIncrementalSingleByteEditDFA` | 2,294.1 us, 184.2 KiB, 95 allocs | 127.5 us, 3.5 KiB, 5 allocs | -94.44% time |
| `BenchmarkGoParseIncrementalNoEditDFA` | 2.612 ns, 0 allocs | 4.043 ns, 0 allocs | +54.80% time |

All three time changes have p=0.000 with n=20.

- The single-byte edit gain comes from the authenticated token-invariant
  reuse that v0.52.0 disabled and that returned after it.
- The no-edit regression is 1.4 ns. The unchanged-tree fast path now adds a
  tree handle and compares included ranges. It stays in single-digit
  nanoseconds with no allocations. Recover it in a later release.
- Each returned tree now allocates one new `Tree` value, because released
  trees no longer return to a pool.

A one-shot large-file run parses the canonical `grammargen/lr.go` fixture with
`BenchmarkParityGoCanonicalFull` under `/usr/bin/time -v` in the same container.

| Measure | v0.52.0 | v0.53.0 |
| --- | ---: | ---: |
| Maximum resident set size | 151,444 KiB | 137,540 KiB |
| Bytes allocated for each parse | 4,304,096 B | 134,560 B |
| Allocations for each parse | 64,132 | 3,080 |

The run used `GOMAXPROCS=1` and `-benchtime=1x`. The raw outputs stay outside the repository.

### Parse timeout

- Apply `SetTimeoutMicros` once for each parse. The compact route and the production fallback now share one deadline.
- A parse that the compact route stopped on a timeout ran for about twice the configured timeout before this change.

### Tree handles

- Make a second `Release` on a released tree do nothing. A stale call no longer frees the tree of a later parse.
- Stop pooling `Tree` values. Each returned tree now costs one new 3,296-byte value.
- Add a handle when an unchanged incremental parse returns its old tree. Releasing the old tree no longer invalidates the result.
- Document that `ParseIncremental` updates parent links in the old tree, and that `Node.Edit` after `Tree.Edit` moves spans twice.

### Incremental edit sequences

- Clear dirty nodes on byte-identical source only when the recorded edits restore every node span. A delete-then-reinsert sequence no longer reuses a collapsed leaf.
- Parse again from the start when the parser included ranges differ from the old tree ranges.
- Compare random multi-edit sequences with fresh parses for JSON and Go.

### Memory budget

- Scale the default per-parse memory budget with the input. It is the larger of 512 MiB and 512 bytes for each input byte. Valid 7 MB JSON no longer stops with `ParseStopMemoryBudget`.
- Keep the process-heap ceiling at the larger of 2 GiB and twice the budget.
- Add `Parser.SetMemoryBudgetBytes`, `Parser.MemoryBudgetBytes`, and `WithParserPoolMemoryBudgetBytes` for a fixed budget.

### Reserved words

- Promote a reserved word to its keyword token, as C `ts_parser__lex` does. JavaScript `var if = 1;` now reports an error.
- Attach reserved-word tables for JavaScript, OCaml, PHP, Pkl, Python, and templ from generated sidecars. Blob hashes do not change.
- Add the `ts2go -reservedwords-only` sidecar mode.

### Query predicates

- Apply text predicates to every node of a quantified capture. The `any-` predicates need one matching node.
- Reject a predicate that names a capture the query has not bound, as C does.
- Keep matching unchanged after `DisableCapture`. The returned match only omits the disabled capture.

### Generated grammar tables

- Encode shift targets with 32 bits in action-group keys. Grammars with more than 65,535 states no longer merge unrelated shift actions.
- Expand case-insensitive character-class ranges without extra characters.
- Reject a production with more than 255 right-hand-side symbols.

### Continuous integration gates

- Fail continuous integration when a workflow `-run` pattern names a test that does not exist. Correct seven stale names.
- Run the exhaustive 206-language parity sweep every night.
- Require the `build` check for merges to `main`. Administrators can still bypass it.

### Stack hashing

- Pack node flags with masks and shifts without changing hash values.

### Generated CSS token precedence

- Preserve the authored precedence of named immediate tokens.
- Keep longer preferred tokens reachable after an immediate token accepts a prefix.
- Parse escaped CSS unit suffixes without introducing error nodes.

### Generated HCL splat expressions

- Preserve right associativity when a proven repeat continuation has equal precedence.
- Keep attribute and index chains inside HCL splats in nested blocks.
- Compare generated splat trees with the locked C grammar.

### Generated supertype aliases

- Use public alias symbols in generated supertype maps.
- Remove duplicate subtype entries after alias resolution.
- Test named aliases, anonymous name collisions, query captures, and the locked C map for Go's `_simple_type`.

### Test package execution coverage

- Execute 13 previously omitted test packages in continuous integration.
- Check package assignments against the workflow and use the same plan for race execution.
- Reject new test packages without an execution lane.

### Compact parser maintenance

- Move scheduler memory accounting and stop checks into a dedicated source file.
- Share symbol metadata projection between recovery and selected-store materialization.
- Include retained recovery-memo capacity in scheduler memory limits, including after reset.
- Document source ownership and the checks required for new retained state.

### Recovery symbol allocation

- Reuse one symbol table for recovery per compact parse across all language grammars.
- Count the table in the memory budget and discard it when the scheduler resets.
- Reduce allocated bytes by 81.58 percent on the real Go query compiler fixture. Parse timing shows no significant change.

### Recovery memo pressure

- Compute leaf error costs and visible counts without occupying recovery memo entries.
- Preserve error-region costs, missing-token costs, cache limits, and cleanup.

### Compact incremental allocation

- Grow borrowed incremental arenas as needed instead of reserving capacity for the complete source.
- Preserve full-parse reservation, memory limits, and cleanup after a compact decline.

### Incremental profile accounting

- Count discarded retry work without adding its reuse coverage to the selected result.
- Preserve fallback work, phase times, and maximum resource counts in incremental profiles.
- Keep reuse status and parse boundaries tied to the returned tree.

### Standalone grammar packages

- Add generated standalone packages for all 206 blob-backed grammars without build tags.
- Share scanners, decoder repairs, caches, and certified profiles through `grammars/runtime`.
- Remove the aggregate catalog dependency from the native Lean package.

### Generated source ownership

- Standardize generated Go markers and name each generator command as the
  owner. Continuous integration now rejects unknown owners, malformed markers,
  and generated file names without markers.
- Move the grammargen marker before the package clause. Go tools can now
  identify emitted grammar source as generated code.

### C parity program, round one: query semantics

- Resolve node types in query patterns the way the C query compiler does:
  only a visible or supertype named symbol is a node type. A hidden rule
  name or an anonymous token in a node pattern is now a compile error, as in
  C. The inferred tags queries use the same lookup, so a grammar whose
  `call` is a keyword no longer receives a call pattern.
- Compile a supertype node pattern such as `(expression)` into a wildcard
  step that requires the supertype among the node's hidden ancestors, and
  support the `super/sub` form with the C subtype check. Nodes record the
  hidden supertype wrappers that reduction elided in a parallel arena table
  (`Node` stays 104 bytes); the record survives final tree compaction and
  incremental clones.
- Port the C wildcard-root rule: a pattern whose root is a wildcard (a
  supertype counts) and whose first child is a concrete node type never
  tests the root. `(expression (identifier) @i)` matches every identifier
  whose parent is not an ERROR node, as it does in C.
- Wildcard steps never match ERROR nodes, and a top-level bare `_` pattern
  compiles.
- Share one Lua-pattern compiler between production queries and both C query comparisons.
  The outline comparison now evaluates `#lua-match?` predicates instead of rejecting them.
- `TestParityQuerySemantics` runs 103 query cases on both engines: 101
  agree, 2 carry a named divergence (an aliased subtype in the grammargen
  supertype map, and a hidden wrapper lost inside a compact error region).
  Highlight parity holds on 204 of 206 languages with no tolerance entry;
  hare and luau, the last two tolerated languages, now match C.
- `TestParitySupertypeMap` compares every grammar's ABI 15 supertype map
  with the C runtime: 40 languages agree, 29 diverge. The board is
  informational until the grammargen map is rebuilt.

### C parity program, round two: recovery

- Add `TestParityRecoveryBoard`: 78 malformed sources in eight languages
  parsed on the C oracle and on every Go route, compared node by node. The
  default route agrees on 36 (29 before this round); with the C recovery
  port forced on for JavaScript, 46.
- An absorbed leaf inside an ERROR region carries no error bit, as in C,
  where only a missing leaf has an error cost. The region proof that used
  to decide when a leaf could stay clean is gone.
- The A0 dispatcher census receipts for cobol and wgsl, and the cooklang
  witness digests, now pin the trees without leaf error bits. The cobol
  `MBANK30.cpy` fixture matches the C oracle exactly.
- Keyword capture follows `ts_parser__lex`: a keyword stays a keyword when
  the parse state has an action for it or reserves it; otherwise the lexer
  returns the word token. The reserved-word rule was inverted before.
- A missing leaf takes an inherited field, as a relevant child does in C.
- cpp, html, javascript, and julia stay on the legacy recovery path behind
  measured witnesses recorded in `docs/c-parity-boards.md`.
- An accepted GLR version stays out of the stack merge, as C removes it
  from the version pool, so a recovery fork created at end of input still
  competes as its own tree. An ERROR node keeps the fields a hidden child
  gave its spliced children. The recovery board moves to 36 of 78.
- The incremental invariant gate records its first two entries: python
  `setup.py` byte 1241 (delete and replace) parses without an error bit on
  both routes while C reports an ERROR, and the fresh and incremental
  parses keep a different number of GLR stacks after the site. The C
  keyword rule exposed the site; the divergence itself is older.
- Retire the Python interpolation compatibility pass after native clean-tie
  election reaches parity with the pinned C parser.
- Keep raw-shape ordering for forest-local alternatives when compact primary
  derivation selection is certified. Python f-string splats now match locked C
  on the forest route.

### Compact core cost, round two (issue #454)

- Fuse the top-down parse-state replay into the postorder materialization
  visit. The visit computes each subtree's pre-goto and parse state at push
  time with the same transition rules, so the tree needs no second
  full-derivation pass and no arena-length replay tables.
  `TestCompactFusedReplayMatchesTopDownReplay` proves the states equal the
  separate replay on every subtree.
- Remove the dead `tokenCell` election record and its five save-and-restore
  sites, read the reuse-dependency subtree count and head path count through
  narrow accessors instead of `Core.Stats`, and build the election record in
  place.
- Stop copying large records on the hot path: headers, reduction outputs,
  pop paths, boundary outputs, and canonical groups are read through
  pointers; the
  direct-append condense reads the predecessor it already resolved instead of
  validating a synthetic link and resolving it again; a zero stored cost no
  longer republishes a fresh node's lineage.
- Validate link records at node publication, including copied adjacencies.
  Single-link pop enumeration can trust immutable published records.
  The relex payload scratch no longer clears its whole buffer on
  every election, the head owner record runs without a closure per dispatch,
  and a single fresh reduction output updates its header in place.
- Earlier exploratory measurements predate the correctness review and
  benchmark lifetime fixes. They do not establish current performance gains.
  The route decision record retains them as historical measurements.
- Extract the accepted-tree visit into `compactMaterializer`, a struct the
  scheduler can drive as well as the postorder pass. The postorder pass
  now fills one scratch view in place and visits it through a pointer, and
  it can skip subtrees that already own a public node
  (`VisitMaterializationPostorderPrebuilt`). The extraction changes no
  tree and no work count.
- Add the eager materialization lane (`GTS_COMPACT_EAGER=1`). After each
  single-header shift and each in-place reduction the scheduler builds the
  new subtree's public node at once, and it builds the subtrees a
  multi-header phase left pending as soon as a single header consumes them.
  On every Go witness the lane builds the whole tree before acceptance and
  publishes the same tree, the same replay stamps, and the same work as the
  postorder pass (`TestCompactEagerMaterializationMatchesPostorder`). The
  lane stays off by default: on the Go 137 KiB witness it costs about ten
  percent more wall time, because construction interleaved with dispatch
  loses the locality of the batch pass while the compact core still writes
  every record. The lane is the construction half of the single-head kernel,
  which will stop writing compact records for subtrees that already own a
  public node.
- Skip the canonical-boundary probe when a single header holds a node the
  dispatch just published: a fresh node is the latest node of its phase
  identity, so the probe would return the head the header already holds.
  The generic shift, the in-place reduction, and the corridor direct shift
  all take the skip when the header sits outside recovery isolation with no
  pending freshness; the skip records the barrier, the header peak, and the
  verifier binding, so every work vector and receipt stays identical. Parents take their span
  from the point index only when their visible children do not tile the
  record, and a reduction sums its pop payload work once.
- Turn the C4 bytecode corridor on by default (stage 3 of
  spec.c4-bytecode-isa.v1). The 137 KiB full-parse comparison is faster on
  14 of 15 grammars. A JavaScript recovery mutation once changed the C tree
  with the lane on; the lane now stays off while a version-owned lexer
  request is live, and the evidence for the default is: the runtime
  equivalence test keeps every work count and digest equal; the exhaustive
  curated structural parity suite (fresh, incremental, no-error) passes on
  every grammar with the lane on; the pinned-oracle T3 recovery adjudication
  in the harness container matches C on every html and JavaScript witness
  with the lane on; and the JavaScript recovery mutation differentials pass
  in both modes. `GTS_C4_CORRIDOR=0` turns the lane off.
- Keep version-owned lexer requests on the generic dispatch path. The
  corridor reads a shared token and cannot publish an owned request.
- Preserve separate canonicalization output buffers for single headers.
  Reusing the input slice changed earlier snapshots and broke rollback isolation.
- Answer point lookups from the line of the previous answer or the next
  line before the hashed cache and the binary search: materialization asks
  for points in source order. Skip the scanner-provenance search for a
  terminal that cannot carry an entry, and the skipped-prefix search when
  no prefix was recorded. Together about 3 percent on the Go 137 KiB
  witness.

### Production engine fixes kept until retirement (issue #454)

The compact route stays the default fresh full-parse route. The owner's
direction is to retire the production engine once the compact core
outperforms it; until then production still serves incremental, injection,
included-range, and fallback parses, so these fixes stay.

- Isolate parser scratch lifetimes across parses. A pooled scratch kept the
  transient parent and child slabs of the largest earlier parse, up to 512K
  elements, and billed them to every later parse in the process: a 4 KiB
  parse after a 315 KiB parse reported 35 MB of inherited scratch. Each parse
  now drops inherited transient slabs above four times its own initial arena
  estimate before it starts. A new small-large-small test guards the bound
  through the new `ParseRuntime.TransientScratchBytesAllocated` counter.
- Shrink `Token` from 80 to 64 bytes. The five unexported provenance bits
  pack into one flag byte, and the stack position behind a synthetic missing
  token moves to a parser-owned anchor table that the token indexes. Tokens
  are copied by value on every election and dispatch, so the size shows up
  directly as copy cost on both routes. The public fields are unchanged.
- Bound reuse-hostile incremental parses. An old-tree reuse parse that has
  built four times the larger of the old tree's nodes and the fresh-parse
  arena estimate while reusing under one eighth of the source now stops with
  `ParseStopReuseBudget`, and the parser runs one plain full parse, the same
  fail-closed retry the memory budget uses. The issue #454 C single-byte
  delete built 3.2 million nodes before the memory budget stopped it; it now
  stops near 370 thousand and returns the fresh-parse tree. The profile names
  the retry `incremental_parse_reuse_budget_full_retry`.

### Compact route repair (issue #454)

- Repair the three regressions on the compact candidate route that issue
  [#454](https://github.com/odvcencio/gotreesitter/issues/454) measured on
  137 KiB editor fixtures.
- Compact error recovery scales linearly. The recovery cost memo grew to the
  exact size on every store and was reallocated on every call, so a fresh
  parse of a 16 KiB Go file with one syntax error took 4.9 seconds. The memo
  now grows geometrically and lives for the whole parse. The same parse takes
  49 milliseconds, and the 137 KiB single-byte delete completes in 178
  milliseconds instead of never.
- Compact-materialized old trees reuse top-level siblings under the same
  compatible-goto contract as production trees. TOML insert reuse returns
  from 62 percent to 100 percent, and TypeScript from 54 percent to 98 percent.
- A synthesized root no longer disables reuse for the whole tree. INI files
  that end in a blank line return from 0 percent to 97 percent reuse. The
  unsupported-reuse reason now names the clause that failed.
- The compact incremental attempt declines after eight unauthenticated
  in-scope candidates or 32 KiB past the edit with zero reuse, so INI and
  JSON no longer pay a discarded whole-file compact parse per keystroke.
- The compact scheduler checks its current footprint at every memory-budget
  poll. A cached small footprint did not detect subsequent storage growth.
  Regression tests cover both the memory budget and the hard ceiling.
- The compact scheduler skips avoidable per-token work: the checkpoint
  interner compares against the last interned
  record before hashing, the relex probe authenticates its payload by byte
  comparison instead of SHA-256, and the materialization walk passes records
  by pointer. Earlier performance measurements predate the review fixes.
  Run randomized comparisons before reporting gains for the corrected code.
- Halt a production GLR stack at a no-action point when a sibling stack
  accepts the lookahead, before the previous-shift recovery runs. Pull
  request [#709](https://github.com/odvcencio/gotreesitter/pull/709) added a
  per-stack re-lex that kept the constructor-specifier fork of
  `static inline void f(int *v) {}` alive, and the recovered fork won
  selection with an ERROR node. Five C++ witnesses now match the compact route.
- Add `cmd/issue454bench`, which reproduces the downstream measurements on
  synthetic fixtures with an optional CPU profile.
- Serve a mid-file transient-error keystroke on a compact old tree with
  production incremental reuse, the v0.48.1 mechanism, when the compact
  borrow attempt declines at recovery. The fresh compact recovery route never
  produced those trees; it declined after a whole-file pass. Edits within 256
  bytes of end of file keep the compact recovery route. Go single-byte deletes
  drop from 178 to 15 milliseconds at 137 KiB, and every measured tree equals
  the fresh default-route parse except two pre-existing divergences that the
  new parity gate documents.
- Skip the fail-closed whole-file reparse after an incremental parse whose
  errors sit inside top-level items covering at most a quarter of the source.
  Pull request #613's wide-stack condition fired on TypeScript's ordinary GLR
  ambiguity, so a single-byte delete at 137 KiB cost 296 milliseconds against
  78 at v0.48.1; it now costs 75. Degenerate results still retry.
- Decline an unpublishable compact recovery when its region commits instead
  of after a whole-file pass. A fresh compact parse of a 137 KiB Go file with
  a mid-file error drops from about 424 to 275 milliseconds; the production
  parse alone costs 240.
- Shrink `Token` from 88 to 80 bytes, memoize the scanner identity
  fingerprint per parse, and compute per-election checkpoint receipt digests
  only under full receipts. Scala and CMake compact full parses gain about
  another 12 percent.
- Cut the production engine's drift since v0.48.1, which both routes
  inherit. The token source passes tokens by pointer through its per-token
  helper chain instead of copying 80 bytes about ten times per token, both
  lexers decode the frontier rune only for non-ASCII bytes, the contextual
  close-angle probe checks the token bytes before symbol names, and the
  external scanner failure-mode probes are answered once per language.
  Production full parses of 137 KiB fixtures move from 1.1 to 1.4 times
  v0.48.1 to 1.06 to 1.19 times, with Rust at 1.33. The report attributes
  the remaining gap and records the compact route's graduation status.
- Remove four avoidable per-token costs from the compact scheduler: the
  cap-pressure poll reads the node count without validating the head, the
  per-state relex probe caches the scanner contract and identity and uses
  scheduler-owned snapshot scratch, the election reads the cached checkpoint
  identity instead of asking the order adapter, and the reuse-proof
  invalidation takes the lineage record by pointer. Go compact full parses
  gain 7 percent; the other grammars are within 2 percent.

### Compact parser correctness

- Authenticate terminal aliases at ordinary grammar reductions during recovery. Preserve separate rules for synthetic ERROR reductions and retain span coverage checks.
- Preserve inherited alternative history when a reduction joins an active sibling.
- Retain convergence and resurrection restrictions after adoption. Preserve existing blended-history rejection checks.
- Parse `foo<A00>(2);` through compact without fallback, with exact locked-C tree parity.
  Malformed TypeScript recovery remains unfinished.
- Preserve numeric-edit reuse for newly admitted TypeScript trees after authenticating lexer dependencies and scanner equivalence.

### Incremental correctness

- Restore bounded token-invariant reuse after authenticating earlier lexical
  dependencies and the edited token. Unknown coverage requires reparsing.
- Retain examined-byte coverage through failed scans, rollback, and accepted
  tree ownership. Include UTF-8 continuation bytes beyond token boundaries.
- Add optional scanner byte-equivalence declarations. These declarations do
  not authorize general subtree reuse or replace scanner checkpoints.
- Check repeated edits against locked C trees for Go, CSS, SCSS, TypeScript,
  and Julia. Keep malformed and unsupported cases on their existing fallback paths.

Twenty paired benchmark samples compare this change with v0.52.0.
Generated Go single-byte edits improve from 3,033.2 to 182.1 microseconds.
Allocations decrease from 95 to 3 per edit. Full parsing regresses 1.68 percent.
See [pull request #1093](https://github.com/odvcencio/gotreesitter/pull/1093) for the restoration and its validation.
These changes do not complete compact parser graduation or retire the legacy parser.

## [0.52.0] - 2026-09-05

### Release overview

- Eligible fresh parses use the compact parser by default. Unsupported cases
  retain the legacy fallback. This release does not complete compact parser
  graduation.
- Compact incremental parsing now reuses authenticated unchanged subtrees.
  The bounded route includes nested nonterminals with lexer dependency proofs.
  Edits invalidate affected proofs, including dependencies on examined suffix bytes.
- The authenticated Go profile supports bounded end-of-file recovery with
  native error-tree construction. Unsupported recovery cases retain fallback.
- The detailed entries below preserve the development history, including
  rejected experiments, superseded measurements, and unresolved parity blockers.

Issue [#1087](https://github.com/odvcencio/gotreesitter/issues/1087) remains open.
This release temporarily disables the unsafe same-width token-invariant shortcut.
Real edits reparse through the supported incremental or full-parse route.
Ordinary subtree reuse and no-edit reuse remain available.
Restore the shortcut only after complete lexical dependency proofs pass.
The full correction remains deferred; this mitigation does not close the issue.
The owner approved the temporary slowdown. The measured single-byte edit rises
from 1.706 us to 3,350.460 us, with 184.4 KiB and 95 allocations per operation.
Full-parse and no-edit timing changes are not significant. Full parsing reduces
allocated bytes by 42.90 percent and allocations by 99.72 percent.

Lexical error-leaf flags and TypeScript recovery divergences remain graduation work.
The attempted flag correction changed AWK recovery selection and remains deferred.

### Performance tooling and optimizations

- Pull request [#1089](https://github.com/odvcencio/gotreesitter/pull/1089)
  restores paired performance evidence and authenticated work counts.
  The paired driver alternates execution order and rejects incomplete evidence.
- Pull request [#1090](https://github.com/odvcencio/gotreesitter/pull/1090)
  caches recovery visible-subtree counts and removes canonicalization callback
  allocations. The cache reduces time across four frozen Go fixtures.
  The callback change reduces allocations without a significant timing change.
  These measurements precede the temporary shortcut mitigation.

The owner authorized a v0.52.0-only exception for an unsupported tag-creation
actor rule. All other publication gates remain mandatory. See
[the dated exception](docs/releasing.md#tag-creation-rule-gap).

### Performance

- Bound temporary conflict-frontier growth with the maximum of the resolved
  stack-cull trigger and the four-stack full-parse overflow window. The
  reported pinned-file result was 250.8 seconds with an error root. The
  changed parser completes the pinned file in about 3 seconds with a clean
  root and no truncation. The raw non-API benchmark route retains its
  historical unbounded frontier search. Exact C# route and census checks pass,
  as does uniform initializer parity through 72 entries. The cap does not fix
  the separate 87-byte branch limitation.

- Reduced the temporary recovery memo tier from 262,144 entries to 131,072
  entries. The active table now uses 3 MiB on 64-bit systems. The retained
  standard table uses 384 KiB. Total memo storage is 3.375 MiB before slice
  overhead. The 20-seed C# issue #454 benchmark reduces bytes per operation
  by `20.79%`, with `p<0.001`. Time is `155.9` ms for base and `158.0` ms for
  the changed build, with `p=0.529`. Allocations are `998.5` and `998.0`, with
  `p=0.074`. Both results are inconclusive. Two execution orders reduce
  maximum resident set size by `11,520` KiB and `4,160` KiB. The primary trio
  is order-sensitive and inconclusive. Focused C# correctness, locked-C
  parity, and memory-budget contract tests pass.

- Recorded P25aw at merged main commit
  `af9ded2b77b7828b12b1d2da7c9fff8dd5ca053b`. Four authenticated Swift corpus
  edits used old trees and one final-newline edit. Every profile reported
  `external_scanner_unsupported`, zero reused subtrees, zero reused bytes, and
  no incremental arena route. The result is **NO-GO / NO WITNESS**. No
  six-seed, 20-seed, or maximum resident set size (RSS) run was justified.
  See `docs/perf-attribution.md` for exact commands, identities, and artifacts.

- Recorded P25at at publication base `b65a9c235915edc3198851cf07b0257e3caed6d6`.
  Measurements used `3c2a2106102769bab891047174dbcfec15045e74`; relevant
  source files are unchanged between these bases.
  `nodeArena.ensureNodeCapacity` ran twice for authenticated recovery.
  The exact-fit candidate improved recovery bytes per operation (B/op) by
  `9.39%`, but increased allocations by `4.92%`. Primary full parse time
  increased by `+7.95%`.
  Primary full parse B/op increased by `+7.88%`. Primary edit time increased
  by `+12.47%`.
  The candidate is **NO-GO / REVERTED**. No 20-seed or maximum resident set
  size (RSS) run was justified.
  See `docs/perf-attribution.md` for exact identities, commands, and artifacts.

- Recorded P25ay at base `af9ded2b77b7828b12b1d2da7c9fff8dd5ca053b`.
  The probe measured hidden-field flattening across the primary trio, recovery,
  and JavaScript control.
  Recovery made 2,207 helper calls and appended 1,213 nodes.
  JavaScript made 399 helper calls and made 25 deferred field calls.
  Primary no-edit made zero helper calls.
  P25ab showed that the helper was not the dominant allocation source.
  No grammar-agnostic candidate met the proof boundary.
  The result is **NO-GO / NO CANDIDATE**.
  No six-seed, twenty-seed, or maximum resident set size (RSS) run was justified.
  See `docs/perf-attribution.md` for exact commands, artifacts, and hashes.
- Recorded P25az at main commit
  `6eed698a13e7371fa978adb893e8b89ad1cd81ba`. The recovery-prefix merge
  contract passed before and after the test-only contract addition. The helper
  remains a coarse synthetic-profile signal. No production candidate met the
  proof boundary. The result is **NO-GO / NO CANDIDATE**. No randomized
  benchmark or maximum resident set size (RSS) run was justified. See
  `docs/perf-attribution.md` for exact commands, artifacts, and hashes.

- Recorded P25ba at main commit
  `d72987b44b76cf39aa4ad0f5fff03860eed7cd0d`. Canopy selected the
  `cNodeErrorCostLangWithScratch` recovery-cost contract after the queued P25az
  prefix aggregate arm. Focused recovery-cost and memo tests passed in Docker.
  No authenticated issue #454 witness supplied call-depth or cache-hit proof.
  The result is **NO-GO / NO CANDIDATE**. No benchmark or maximum resident set
  size (RSS) run was justified. See `docs/perf-attribution.md` for the command,
  artifact hashes, and reopening condition.

- Recorded P25bb at main commit
  `83e0cfbc30ad82e2f327d58e35eea9f438a0ffda`. Canopy selected the
  `cRecoverStrategy1Election` summary contract after P25ba. Focused summary,
  election, scratch-reuse, and allocation tests passed in Docker. No
  authenticated issue #454 witness supplied election depth or reuse proof.
  The result is **NO-GO / NO CANDIDATE**. No randomized benchmark or maximum
  resident set size (RSS) run was justified. See `docs/perf-attribution.md`
  for the command, artifact hashes, and reopening condition.

- P25bc records the main commit
  `83e0cfbc30ad82e2f327d58e35eea9f438a0ffda`. Canopy selected the
  `cDoAllPotentialReductions` reduction-search contract after the queued P25bb
  election-summary arm. Focused reduction, version-order, summary-lifetime,
  and pointer-release tests passed in Docker. No authenticated issue #454
  witness supplied reduction-attempt or allocation proof. The receipt marks
  the result **NO-GO / NO CANDIDATE**. The proof boundary did not justify a
  randomized benchmark or maximum resident set size (RSS) measurement. See
  `docs/perf-attribution.md` for the command, artifact hashes, and reopening
  condition.

### Correctness

- Bind identity-bearing external scanner checkpoints to compact per-version
  lexer snapshots. Reject incomplete identities before publication. Reject
  changed identities before restore or owned snapshot publication. Do not
  share an equivalent sidecar after identity drift. Forward identities through
  scanner order adapters. Preserve legacy scanner behavior.

- Graduated the Markdown inline smoke route with four exact, compact-only
  conflict policies bound to the built-in grammar blob. Three repetition
  reductions require at least two live compact headers. The HTML entry row
  selects its sole shift. All other repetition rows still fail closed.
  The locked upstream corpus reports 15 direct routes and 348 fallbacks across
  363 cases. Every direct tree matches C exactly. The nested-emphasis
  counterexample remains a required fallback. The admission scorecard now
  reports 201 PASS, zero DIVERGE, zero FALLBACK, five SKIP, and zero ERROR rows.

- Apply the production route's contextual close-angle deferral in the
  compact dispatch and the C4 corridor (issue #983). Add the two Swift
  witnesses to the committed route-equality seed corpus. Totals stay
  unchanged: 69/0/30/10 canonical, 88/0/46/12 full. Re-adjudicate the
  `swift_log_1` and `swift_log_2` rows in the T3 oracle witness manifest:
  the compact route now reports the error tree, so `compact_has_error`
  moves from false to true and all three runtimes agree on both rows.

- Added bounded materiality-only acceptance for no-primary multi-derivation
  end-of-file (EOF) frontiers. The route selects a deterministic provisional
  candidate only for the existing bounded public-tree comparison. It routes
  only when every live candidate materializes to the same public tree. The
  comparison caps live candidates at eight and fails closed on a cap, missing
  context, materialization failure, or tree mismatch. The C# 642-byte
  `variableDeclarations.cs` row now routes. The 97-row matrix moves from 62
  PASS, 27 FALLBACK, and 8 SKIP to 63 PASS, 26 FALLBACK, and 8 SKIP, with zero
  DIVERGE or ERROR rows. Production, compact, and locked-C report the exact
  deep digest `005b39bd9a68ff9775129d3fb793b9d7a58b9f56812bb9ca9bd0eb753465dd86`.
  The C# collapsed-token regression fixture and three Dart constructor probes
  (class, private, and enum) route without a dispatch pass and with exact
  locked-C trees.
  The change grants no language profile or digest grant.

- Added a stored cumulative maximum for dynamic precedence, which ranks
  competing parse paths. Each node keeps C's running value. Merge
  transactions seed the fold from that stored value and apply the C rule
  table from `stack_node_add_link`: a same-pair assignment overwrites the
  value and can lower it, mergeable and appended links max the incoming
  predecessor's stored value plus the payload contribution, and duplicate
  or lower same-pair links change nothing. Publication never recomputes
  the value from the final link array. Leaf payloads contribute zero. The
  rule-table tests in `internal/parsercorephase0/precedence_rule_table_test.go`
  pin one case per C branch. The canonical real-corpus ratchet now pins
  69 PASS and at most 30 FALLBACK over 109 rows. The `nodeRecord` grows
  from 24 to 32 bytes. The Haskell small
  `Main.hs` row has 260 bytes and source SHA-256
  `c60b55de99836dacb00a0f2808835895132996a95d52304cefab548b8cbdef65`.
  It routes with counters `1/0` and real recursive link-union work. Production,
  compact, and locked C report deep digest
  `6e3806c54c39af93701157f87ac8ee9ef947108d66b7d6069d6908a4d5c71e9f`.
  The matrix moves from 63 PASS, 26 FALLBACK, and 8 SKIP to 64 PASS,
  25 FALLBACK, and 8 SKIP, with zero DIVERGE or ERROR rows. The eight-link
  cap remains. No language profile or grammar digest grant was added.

- Raw accepted-leaf coverage now preserves hidden terminals and exact `ERROR`
  provenance with bounded reusable scratch and cancellation polling. The
  authenticated matrix moves from 60 PASS, 29 FALLBACK, and 8 SKIP to 62 PASS,
  27 FALLBACK, and 8 SKIP, with zero DIVERGE or ERROR rows. Both HTML rows now
  convert directly. Isolated HTML Docker parity is 25/25.

- Added a default-off Core link provenance sidecar. It stores finalized
  drop-cohort reference indexes by LinkID. Compact routing and admission stay
  unchanged.

- Added a default-off reduction output provenance handoff. It carries an
  authenticated graph-chain reference from published node metadata. The
  reference follows `next` links and does not require adjacent LinkID values.
  It performs no adjacency walk and changes no derivation format, routing,
  admission, or compact counters.

- Included-range parsing now starts byte-seek sources at the first selected
  byte. The parser seeds its initial stack there and preserves the configured
  start point for recovery gaps. A non-seek source preserves a complete
  overlapping token because it cannot reproduce a trimmed boundary token.
  For grammars without an external scanner or external symbols, the internal
  DFA now advances across selected gaps before token acceptance. It preserves
  logical text and cursor state during reset, relex, and generalized LR (GLR)
  probes. A scannerless synthetic external token now advances the source to
  its reported end before the next token. The cursor increases the AMD64
  Parser layout by 40 bytes, from 2,184 to 2,224 bytes.
  The locked Go route now matches C at root byte 26. Child counts remain 10
  for Go and seven for C. Compact and forest included-range routes remain
  uncertified. Keep `dispatch.go.source-file-root` live until exact shape and
  all required route proofs pass. See `docs/root-normalization-retirement.md`.

- Recorded a generic Swift issue #576 recovery candidate at base
  `da6f71471aaaa835503accaa1bc2083ced90b4e6`. The active deterministic finite
  automaton (DFA) source now replays recovery from the exact skipped-prefix
  offset. It requires the original span, points, token identity, and unchanged
  scanner state. It resynchronizes the source before it emits `errorSymbol`.
  Recovery replay requires a non-empty scanner checkpoint and live state. A
  checkpointless scanner rejects recovery replay without changing the scanner.
  Generic relex still accepts stateless scanners with empty serialization. The
  Swift scanner now serializes its complete state for the recovery proof. The
  scanner no longer claims that failed scans preserve this state. The token
  source restores failed scans by default. A scanner can explicitly retain a
  required failed-scan state change. Swift uses that capability and records
  distinct start and end checkpoints. Incremental fast-forward restores the
  recorded end checkpoint. Generic relex rejects a synthetic end-of-file
  lookahead that would replace a real token. Swift defers `>?` to the DFA only
  when an unmatched `<` exists in the active scope.
  The parser records error-mode lexing only after the DFA produces the token.
  An outer parse operation resets the recovery memo size. Nested retries stay
  warm. Temporary memo growth restores an existing 16,384-entry standard slab.
  A shorter retained slab remains short. Two pooled tests protect the recovery
  lifecycle. The parser returns a rejected recovery probe before its legacy retry. Entry
  scratch now restores the required large-parse reservation after a small
  pooled parse. The 20-byte witness matches the locked C tree. The
  `stdlib_FloatingPointToString.swift` and `stdlib_CollectionAlgorithms.swift`
  witnesses still differ from locked C. The 20-seed repair comparison found no
  significant primary timing change. Bytes and allocations stayed unchanged.
  One warmed large-witness sample decreased 0.113090 percent. Keep issue #576
  open. See [the Swift #576 blocker receipt](https://github.com/odvcencio/gotreesitter/blob/6b6d49341699df9314b77d52ea92dc950e7364e4/docs/swift-576-compact-correctness-blocker.md).

- Recorded the unreceipted `dispatch.julia` blocker at base
  `b35b86cb84d620305515abf970d5598c9573a48b`. The focused Docker receipt
  covers raw, production, compact, forest, incremental, and locked-C routes.
  It pins the Julia grammar, blob, manifests, C artifact, runtime, binding,
  compiler, scanner, source hashes, route digests, divergences, compact
  outcomes, dispatch counts, and incremental reuse. The recovered return-range
  witness flips the root error flag. The checked-in Julia source keeps a type
  divergence. Compact falls back on two witnesses, and the authenticated corpus
  lock is absent. Keep the arm live. No parser or registry change is included.
- Recorded the next single-grammar normalization blocker, `dispatch.kotlin`,
  at base `d72987b44b76cf39aa4ad0f5fff03860eed7cd0d`.
  The focused Docker gate used the parser-produced witness
  `tasks.named<KotlinCompile>("compile") {}`.
  The raw and production deep digests differ.
  Production records `dispatch.kotlin` as checked 1, run 1, visited 22,
  and rewritten 23. The recovered-root subpass records zero rewrites.
  Keep the parent arm live. Stop before compact, strict forest, edited
  incremental, fatal locked-C, survivor, registry, or dead-reference proofs.
  Reopen only after native Kotlin derivation emits every listed shape without
  parent rewrites or parser-state changes. No parser or registry change ships.
  See `docs/root-normalization-retirement.md`.

- Recorded a TypeScript current-main follow-up at base
  `ab84e809297e945a6debd52ec3e211956b497893`.
  The one-CPU Docker gate reran raw, production, compact, forest, incremental,
  locked-C, scanner, and cap-one typed-arrow routes.
  The tracked witness keeps 15 production rewrites, 10 incremental rewrites,
  406 reused subtrees, and 2,289 reused bytes.
  Compact keeps its scheduler-frontier fallback, and the authenticated
  TypeScript and TSX corpus lock remains absent.
  Keep the arm live. No parser or registry change is included.
  See `docs/root-normalization-retirement.md`.

- Recorded the next unreceipted `dispatch.templ` blocker at base
  `3c2a2106102769bab891047174dbcfec15045e74`. The A0 manifest records three
  Templ files, three checks, three runs, 1138 visited nodes, 76 rewrites, and
  one error root. The focused Docker receipt covers raw, production with
  admission forced off, compact, forest, incremental, and locked-C routes.
  It pins source, manifest, grammar lock and blob, C artifact, runtime,
  binding, compiler, scanner identity, route digests, divergences, and dispatch
  counts. It also pins compact counters and reasons, forest outcomes, and
  incremental reuse. Templ has no authenticated corpus lock. The medium
  witness retains a locked-C divergence. The small witness matches locked C
  only after dispatch.
  Compact falls back, and the external scanner provides no incremental reuse.
  Keep the arm live. No registry or production code changes are included. See
  `docs/root-normalization-retirement.md`.
- Recorded the unreceipted `dispatch.wgsl` blocker.
  The evidence and measurement base is
  `cf58fba517ed4fa6a8f5d1328ac2f850d48a8c75`.
  The review publication base is
  `d134ed5f963c7ed1d27fa1247aeb2a16746ab585`.
  The receipt covers three A0 WGSL witnesses and two controls.
  It covers raw, production, compact, forest, incremental, and locked-C routes.
  It pins source, grammar, blob, C artifact, runtime, binding, compiler, and scanner identities.
  It also pins route digests, divergences, dispatch counts, compact outcomes, and reuse counts.
  The one-CPU Docker test passed.
  Keep the arm live because production rewrites remain.
  Compact also falls back on recovery.
  Locked C still differs in shape, type, and error state.
  No parser or registry change is included.
  See `docs/root-normalization-retirement.md`.
- Recorded the unreceipted `dispatch.perl` blocker at base
  `6eed698a13e7371fa978adb893e8b89ad1cd81ba`.
  The focused Docker receipt covers raw, production, compact, forest,
  incremental, and locked-C routes for two source-hashed Perl witnesses.
  It pins the grammar lock, blob, scanner, C artifact, runtime, binding,
  compiler, source digests, route digests, dispatch counts, compact counters,
  forest results, and incremental reuse status.
  Raw trees diverge from locked C, while normalized routes match after dispatch.
  The Perl corpus lock is absent, and the scanner provides no incremental reuse.
  Keep the arm live. No parser or registry change is included.
  See `docs/root-normalization-retirement.md`.

- Recorded the unreceipted `dispatch.wolfram` blocker at base
  `f8b9d718ee19f65598e274035f5481a899ab2b72`. The A0 manifest records three
  Wolfram files, six checks, six runs, 77 visited nodes, zero rewrites, and
  three error roots. The receipt covers raw, production, compact, forest,
  incremental, and locked-C routes. It pins the grammar lock, embedded blob,
  C artifact, runtime, binding, compiler, grammar repository, source digests,
  route digests, divergences, dispatch counts, compact deltas, and external
  scanner identity. The incremental profile records
  `external_scanner_unsupported` with zero reuse. Other routes log scanner
  identity without inventing reuse fields. The full authenticated corpus is
  absent. Keep the arm live.
  No registry or production code changes are included. See
  `docs/root-normalization-retirement.md`.
- Recorded the C26y SQL compact checkpoint trace on base
  `e24ccf5a87bbd7febc21f67f014c2d5301d229d0`. The pinned source uses commit
  `587f30d184b058450be2a2330878210c5f33b3f9`. The grammar and scanner source
  hashes are `42f011860137175a5a0cb820d1a694e5ccca1d17f226729ff6a4e886910cde1c`
  and `d437ad9f517d7a1f4248ccd05abe58370b5040c0037c877dab1f0aefeaa04af6`.
  The semantically correct locked-blob and target-symbol routes share four
  scanner transitions. At `7-9`, the state changes from `00` to `242400`.
  At `9-12`, it remains `242400`. At `12-14`, it changes to `00`. At `14-15`,
  it remains `00`. The direct generated route emits an error tree with
  13/4/4 values. Correct production routes record 14/5/5. Compact admission
  records zero sidecars and zero incremental reuse. Reject the compact
  candidate.
  Keep SQL compact admission gated until compact sidecars and safe nonzero
  reuse have a generic proof.

- Screened generic compact-admission sidecars for checkpointed scanners in
  C26z. The diagnostic SQL route recorded 14 records, 5 leaves, and 5
  snapshots with the correct `7-9`, `9-12`, `12-14`, and `14-15` scanner
  transitions. Generated, locked-blob, and locked-C trees matched. Compact
  reuse was 1 subtree and 6 bytes. Production reuse was 1 subtree and 16
  bytes. The candidate was reverted after C26aa traced the gap to compact
  parse-state replay. Generated content replay state `180` made checkpoint
  scanning return error span `9-14`. Locked production state `16613` returned
  expected span `9-12`. A stale grammar identity reused zero subtrees and zero
  bytes. Keep SQL compact admission gated.

- Recorded the C26ad SQL compact replay state-provenance blocker at publication
  base `515df769b9b4e2f8e3ea715e78b75a44faa3b6d6`. The evidence base was
  `cf58fba517ed4fa6a8f5d1328ac2f850d48a8c75`. The pinned source uses commit
  `587f30d184b058450be2a2330878210c5f33b3f9`. Its grammar and scanner source
  hashes are `42f011860137175a5a0cb820d1a694e5ccca1d17f226729ff6a4e886910cde1c`
  and `d437ad9f517d7a1f4248ccd05abe58370b5040c0037c877dab1f0aefeaa04af6`.
  Generated and locked SQL tables assign different state and external-symbol
  identities. Generated state `180` is valid with generated symbol `287` and
  scans content `[9,12)`. Locked state `16613` is valid with locked symbol `286`
  and scans the same span. A numeric remap cannot prove equal parser
  transitions across tables. The clean Docker route still fails generated
  dollar-quoted parity with the generated scanner's reference symbol mapping;
  temporary target-symbol binding repaired that route but did not establish a
  generic replay contract. No parser, scanner, or test change ships. Keep SQL
  compact replay gated. See `docs/compact-route-real-corpus-matrix.md`.

- Added the C26ag generic table-identity guard at base
  `ae6e49448be249dd52dca5a95ba187fdd3000fe6`. The compact core captures the
  producer identity at construction. Loaded languages use the exact grammar
  blob SHA-256. In-memory languages use one process-local producer token.
  Replay now declines before state reconstruction when the producer identity
  changes or is absent. The guard preserves same-language replay and does not
  translate numeric parser states. Focused identity tests passed in Docker.
  SQL scanner unit tests passed. The generated SQL route still has the known
  dollar-quoted locked-C divergence. Keep SQL compact admission gated until
  that parity gap and the complete replay contract are resolved. See
  `docs/compact-route-real-corpus-matrix.md`.

- Recorded the C26ah generated SQL dollar-quote producer blocker at base
  `d72987b44b76cf39aa4ad0f5fff03860eed7cd0d`.
  The 16-byte witness `SELECT $$hey$$;\n` has source SHA-256
  `c65f30545110c37897fb7fe364af31ff572b35796963ec8fc59b37b76d319912`.
  The generated tree has three source-file children and an error.
  The checked-in and locked-C trees have two children and no error.
  Their deep digest is
  `f093882f4f27897036dd245c3e17f1dad2d7cd72e470e8594b5492150a2c451e`.
  The generated digest is
  `7ae91c65aebee3a10eeef68804af8b74bbf27620b200dfe842916898fc90dd46`.
  Compact admission recorded zero routes and one fallback.
  The fallback used the generic recovery no-table-action reason.
  Keep SQL compact admission gated. No parser, scanner, or grammar change
  ships. See `docs/compact-route-real-corpus-matrix.md`.

- Recorded the C26ai tagged SQL dollar-quote producer witness at base
  `7a14a701eb2a5d623ce128e792ee67820a734c8b`.
  The 22-byte witness `SELECT $tag$hey$tag$;\n` has source SHA-256
  `1279d93f715690fee6c8af53fa774d0108c19846d9418d86d53edec0d743bc88`.
  The generated tree has three source-file children and an error.
  The checked-in and locked-C trees have two children and no error.
  Their deep digest is
  `824c8bdf7107be3632bd0a43d89e0324ebc0802dcd8c4dca014130224f930ef6`.
  The generated digest is
  `ba05964c2f2c62e56a3ee9470c76dc55098f7c2ea4f656607da30c5f8af212d4`.
  The first divergence is the generated root child count.
  Keep SQL compact admission gated. No parser, scanner, or grammar change
  ships. See `docs/compact-route-real-corpus-matrix.md`.

- Recorded the C26aj generated SQL `CREATE DOMAIN` producer witness at base
  `83e0cfbc30ad82e2f327d58e35eea9f438a0ffda`.
  The 19-byte witness `CREATE DOMAIN test;` has source SHA-256
  `94c5d360b7205e2bd6e84fa28efc2cb3ee2cbc89aa6b759dd3349e578dd133c8`.
  Generated and checked-in trees are both clean with two root children.
  The generated `CREATE_DOMAIN` node has one child; locked C has none.
  The generated digest is
  `f08d628fa30d83cf92352dbfcab4885b7422ac0fadde9c756e747e6c116dc044`.
  The checked-in and locked-C digest is
  `e72fb9fb57180d5db5be9b649969c7e722d20e1ea4040075260258ee293ce630`.
  Keep SQL compact admission gated. No parser, scanner, or grammar change
  ships. See `docs/compact-route-real-corpus-matrix.md`.

- Recorded the C26ak generated SQL `CREATE DOMAIN AS` producer witness at base
  `83e0cfbc30ad82e2f327d58e35eea9f438a0ffda`.
  The 27-byte witness `CREATE DOMAIN test AS text;` has source SHA-256
  `0cad93f1b70ffa192008df866587c05b206ee404cedd5a0025f542c39c6a504b`.
  Generated and checked-in trees are both clean with two root children.
  The generated `CREATE_DOMAIN` node has one child; locked C has none.
  The generated digest is
  `67366d68529459613040eb60c5eef47b371fd3091dbe3283c82d7bcff287ea9c`.
  The checked-in and locked-C digest is
  `d0daa4279f00eb8c7278992cff6a870c98bf3deee2292b28f997adbe2f434916`.
  Keep SQL compact admission gated. No parser, scanner, or grammar change
  ships. See `docs/compact-route-real-corpus-matrix.md`.

- Added authenticated generated-SQL scanner identity to the grammargen C
  parity route. The route now reloads the generated blob through `LoadLanguage`
  before scanner adaptation. The scanner binds checkpoints to exact generated
  bytes. The focused edit reuses 1 subtree and 16 bytes after recording 13
  checkpoint records, 4 checkpoint leaves, and 4 snapshots. Fresh and
  incremental trees match. A stale
  reference grammar identity reuses zero subtrees and zero bytes. The four
  generated SQL locked-C divergences remain. Keep generated SQL compact parity
  gated until generated and locked-C trees match.

- Recorded the `dispatch.solidity` blocker at publication base
  `e24ccf5a87bbd7febc21f67f014c2d5301d229d0`. Keep the arm live. The A0
  manifest records three Solidity files, three checks, three runs, 26897
  visited nodes, and 666 rewrites. The source files use OpenZeppelin commit
  `48ab75f29abaa315fad7fa7b8338f92bb07376a7`. The grammar lock, Solidity
  blob, C grammar artifact, runtime, binding, and grammar repository identities
  are pinned. The receipt covers raw, production, compact, forest, incremental,
  and locked-C routes. Production forces admission off, and the Docker run sets
  `GTS_ADMISSION_CANDIDATE=0`. Compact records exact routed and fallback deltas
  for its accepted and fallback cases. The focused receipt reports locked-C
  divergences for Initializable, call aliases, malformed controls, and forest
  witnesses. The authenticated Solidity corpus lock is absent. No registry or
  production code changes are included. See
  `docs/root-normalization-retirement.md`.

- Added the C26q SQL scanner identity gate on publication base
  `a62b9db306bcb983852cbf0043852546e864e856`. Native SQL binds each
  checkpoint to its scanner and exact grammar blob. Generated overrides hash
  their exact bytes before scanner adaptation. Equal identities permit reuse;
  missing or changed identities fail closed. The scanner identity is
  `7e493677411a501e6d8592c6b9cc158e21a1bfed44c72ca914e2d81e4e34861d`.
  It includes local port hash
  `588328cd27eea49e88b704b9bd8e46958046564187a5db1a70f6622308a7fff8`.
  A test hashes the marked local source region. Production code does not read
  source files. The exact-byte loader owns grammar identity. The public
  language API cannot relabel a loaded language. Equal raw bytes with a
  changed scanner identity fail closed. Arena identity set and inherit paths
  use exact allocation deltas. Reset clears the identity. Native SQL passed
  the route and real-corpus gates. Generated SQL still has four locked-C
  divergences. A one-shot accounting screen is diagnostic only. It does not
  provide release performance evidence. Keep the SQL identity gate scoped.

- Recorded the C26i, C26j, and C26k Swift issue #576 scanner checkpoint
  blocker. C26i and C26j use evidence base
  `137860ebd80921094e5a8069007d49188dcb5e50`. C26k uses evidence base
  `5d39d9658f5071c5c0f476eaadc6ae067e6c77e1`. This receipt uses publication
  base `7b6f40fe089283674f5d0d19408d2380f77caf68`. Locked C retries its
  external and internal lexer in error mode, then emits `ERROR` at row 156.
  Go emits identifier symbol `160` for `MutableSpan` before recovery. No
  generic per-version scanner checkpoint contract exists. No parser, grammar,
  or test change ships. Keep issue #576 open. See
  `docs/compact-route-real-corpus-matrix.md` for identities, traces, routes,
  and reopening conditions.

- Accepted the C26l default-off external-scanner checkpoint foundation at
  evidence and publication base
  `929609ccde78b0c9f4e57cf2225e0ae1204149cb`. The opt-in API
  requires stable, non-empty scanner and grammar identities. It accepts only
  identities of at most 256 bytes and complete, non-empty serialized state.
  It owns source position, lexer state, token span, identity, and serialized
  bytes. It deep-copies state and fails closed on missing capability,
  incomplete state, inverted spans, or identity mismatch. The API has zero
  production call sites. It does not change parser, grammar,
  Swift, generalized LR (GLR), recovery, merge, or incremental behavior.
  Restore verifies the serialized payload after `Deserialize` and fails closed
  on any length or byte mismatch. Callers must discard a payload after failed
  verification.
  Synthetic lifecycle tests cover capture, fork, merge, recovery transfer,
  failed-scan restore, overlong-record rejection, restore verification
  mismatch, external-scanner use, and scanner-free off mode. The
  focused Docker run used
  one central processing unit (CPU), 4 GiB, `GOMEMLIMIT=3GiB`, `GOFLAGS=-p=1`,
  and `-parallel=1`.
  Metadata does not set `GOMAXPROCS`. The run passed without an out-of-memory
  kill or wall timeout. Its artifact is
  `/tmp/gts-c26l-checkpoint-foundation-rebase/harness_out/docker/20260823T102036Z-c26l-checkpoint-foundation-rebase`.
  Keep issue #576 open until a real scanner and parser lifecycle use this
  capability with locked-C parity.

- Recorded the N31e C and C++ dispatcher blocker at main commit
  `ab2010d74da5330d64dbddb0d9c58969da766d6d`. Keep `dispatch.c_cpp` live.
  The initial dispatcher census (A0) excludes both languages, and the
  declared corpus lock is absent. The C++ clean control matches locked C.
  The recovery witness still differs in the root error shape and field
  metadata. The focused parity test reports nine missing C++ field names.
  The C++ field-preservation repair is language-specific. It does not resolve
  the C recovery or token-source gaps. Ship no parser, registry, or test
  change. See `docs/root-normalization-retirement.md` for identities,
  artifacts, exclusions, and reopening conditions.
- Recorded the N31f Authzed dispatcher blocker at evidence base
  `ab2010d74da5330d64dbddb0d9c58969da766d6d` and publication base
  `5d39d9658f5071c5c0f476eaadc6ae067e6c77e1`. Keep `dispatch.authzed` live.
  A0 lists three Authzed files, three checked files, three run files, and
  18 recorded rewrites. The refreshed route probe reports 17 rewrites and a
  four-node receipt drift. The probe covers raw, production, compact, forest,
  incremental, and locked C routes. It includes clean controls and malformed
  recovery witnesses. The authenticated corpus and its source lock are
  unavailable. The focused guard pins each source and C digest, route mode,
  divergence path and category, rewrite count, and reuse state. No safe shared
  producer invariant was identified. Ship no parser or registry change. See
  `docs/root-normalization-retirement.md` for the route receipt, artifacts,
  and reopening condition.

- Recorded the N31h Dart dispatcher blocker at evidence base
  `7b6f40fe089283674f5d0d19408d2380f77caf68` and publication base
  `09cb5faa41af35a6bc84fefccbab1a17850d38cc`. Keep `dispatch.dart` live.
  The focused probe covers eight clean witnesses and one malformed witness
  on raw, production, compact, forest, incremental, and locked-C routes.
  Four generic-call witnesses differ from locked C on raw routes. The
  single-type and generic-return witnesses still differ on production and
  incremental routes. Forest repairs those witnesses with 10 and 44
  `dispatch.dart` rewrites. The authenticated Dart corpus is unavailable.
  The focused guard pins source and C digests, divergence paths, route mode,
  pass rewrites, and scanner reuse. No safe shared producer invariant was
  identified. Ship no parser, registry, or production change. See
  `docs/root-normalization-retirement.md` for the receipt and reopening
  condition.

- Recorded the AWK dispatcher blocker at main commit
  `5648911ecf509df8ec870a1214917d9e95cf54f1`. Keep `dispatch.awk` live.
  The focused receipt proves clean raw, production, compact, forest, and
  incremental parity. The tracked `T.gawk` fixture uses provenance commit
  `61a7c75e225e3035390be32d635545e40d8c5faf`. The authenticated corpus lock
  uses AWK revision `5739fd79bcfc75ba7526773d0cf634521f8aca3c`.
  The recovery witness still differs from locked C. Ship no parser or
  registry change. See `docs/root-normalization-retirement.md` for the
  route receipt, failed attempts, and reopening condition.

- Rechecked the AWK dispatcher blocker at current main commit
  `83e0cfbc30ad82e2f327d58e35eea9f438a0ffda`. The one-language Docker guard
  passed with one CPU. Clean raw, production, compact, forest, and
  incremental routes still match locked C. The recovery witness still differs
  in shape, and recovery incremental telemetry remains absent. Keep
  `dispatch.awk` live. Ship no parser or registry change. See
  `docs/root-normalization-retirement.md` for the artifact hashes and
  reopening conditions.

- Recorded the SQL dispatcher blocker at base
  `ac90e46ace3c4ac6fb6bbc9f0897e449c949cfad`.
  The focused Docker receipt covers raw, production, compact, forest,
  incremental, and locked-C routes for a trailing select-list recovery.
  Raw Go output differs from locked C at the source-file child count.
  Production, compact, and incremental routes match locked C after
  `dispatch.sql` runs. Compact falls back, forest declines, and incremental
  reuse records zero subtrees and zero bytes. Container inspection records
  `GOMAXPROCS=1`, one CPU, and a 4 GiB memory limit. The receipt does not cover
  the other two SQL helpers. Keep `dispatch.sql` live. No parser or registry
  change ships. See `docs/root-normalization-retirement.md`.

- Recorded the N31i Cooklang dispatcher blocker at evidence base
  `7498a678c52029a82f312e9637ecb66b15defa0b` and publication base
  `675697a1144fad306489c5142aedaae0825545d9`. Keep `dispatch.cooklang` live.
  A0 lists three Cooklang files, three checked files, three run files, and
  1,021 rewrites. The focused probe covers nine witnesses and six routes.
  Seven non-control witnesses differ from locked C on at least one route.
  Four witnesses differ from locked C on the production route.
  Compact fallback and forest decline remain active for those witnesses.
  Incremental parsing reports external-scanner fallback with zero reuse.
  The authenticated corpus and source lock are unavailable. The focused guard
  pins source, grammar, C, route, pass, forest, and counter identities. Ship no
  parser, registry, or production change. See
  `docs/root-normalization-retirement.md` for the receipt and reopening
  conditions.

- Recorded the N31j Go dispatcher blocker at evidence base
  `929609ccde78b0c9f4e57cf2225e0ae1204149cb` and publication base
  `af8a9a5bdb5bd1ac03762bc9a4f1a89f42463682`. Keep `dispatch.go` live.
  The focused receipt covers six standard witnesses and the included-ranges
  route. All standard routes match locked C except raw `new`/`make` input.
  Included ranges still differ in root range and child count. The three Go
  subpasses report exact checked, run, and rewrite counts. The authenticated
  Go corpus lock is unavailable. Ship no parser, registry, or production
  change. See `docs/root-normalization-retirement.md` for the route receipt,
  artifacts, and reopening condition.

- Recorded the N31k Doxygen dispatcher blocker at evidence and publication
  base `a62b9db306bcb983852cbf0043852546e864e856`. Keep `dispatch.doxygen`
  live. The focused probe covers six witnesses across raw, production,
  compact, forest, incremental, and locked-C routes. The A0 fixtures have
  zero rewrites. The compact counters record exact routed and fallback deltas.
  The probe uses a deterministic trailing-space deletion for every incremental
  witness. The historical childless and recovered witnesses require three and
  fourteen dispatcher rewrites, respectively. The childless and smoke C digests are pinned,
  and exact witnesses require Go/C digest equality. The A0 fixtures and the
  recovered historical witness still show locked-C divergence, and the
  authenticated Doxygen corpus is unavailable. Ship no
  parser, registry, or production change. See
  `docs/root-normalization-retirement.md` for identities, artifacts, and
  reopening conditions.

### Performance

- Rejected the P25ar lazy node-equivalence table allocation at base
  `e24ccf5a87bbd7febc21f67f014c2d5301d229d0`. The candidate kept the full
  `16384` entry table and deferred its allocation until the first store.
  Focused cache tests and authenticated recovery parity passed. Swift time
  improved `9.36%` and JavaScript time improved `5.38%`, but both lanes had
  zero bytes-per-operation change. Recovery time regressed `6.10%`, and the
  primary single-byte edit control regressed `2.29%`. Primary full-parse
  bytes per operation rose `0.55%`. The candidate failed the allocation and
  one-percent control gates. Reverted `glr.go` and `glr_test.go`. Retain the
  P25aq and P25ar evidence in `docs/perf-attribution.md`.

- Recorded the P25aq node-equivalence telemetry screen at base
  `e24ccf5a87bbd7febc21f67f014c2d5301d229d0`. Recovery deletion had 3,431
  lookups, 49 hits, and five depth-zero misses. Swift had 20,549 lookups,
  9,072 hits, and 91 depth-zero misses. The standalone P25aq telemetry log
  recorded zero JavaScript lookups and zero hits. A later focused-cache rerun
  recorded six lookups and two hits; this receipt uses that rerun value. The
  receipt does not infer a cause. The primary trio had zero probes. Depth-zero
  probes produced no hits and were not material. No bypass candidate was
  tested. The focused cache tests and authenticated recovery parity passed.
  The full canonical run stopped at the existing Python external-scanner
  fallback case. No code, test, or documentation change shipped. See
  `docs/perf-attribution.md` for artifact hashes.

- Rejected the P25an two-entry node-equivalence cache after collision
  hardening and two-language screening. The deterministic test covered full
  node keys, versions, depth, epoch, eviction, and parse-result stability.
  The Swift lane regressed time by `45.38%`, which exceeded the one-percent
  limit. The JavaScript lane improved time by `8.45%`, but it could not offset
  the Swift regression. Restored the `16384` entry cache. See
  `docs/perf-attribution.md` for artifacts and hashes.

- Recorded the P25ak-P25al node-equivalence cache screen at base
  `5eaa38e536e54530b3d795c6c0a56d927d3d0e0e`. P25ak traced the four fixed
  merge caches. The node cache used 512 KiB and had the lowest hit rate.
  The accepted candidate changed `glrNodeEquivCacheSize` from `16384` to
  `2`. Its recovery `recovery_deletion` drained screen reduced bytes per
  operation by `11.41%`. P25al passed focused Go, JavaScript, Python, and Rust
  Docker checks. The primary trio improved time by `6.64%` to `7.76%`. Only
  full parse reduced bytes per operation, by `7.56%`; other trio allocation
  metrics stayed unchanged. A known JavaScript control failed in both
  baseline controls; three focused JavaScript regressions passed in both
  trees. P25an later rejected the candidate on a Swift time regression. See
  `docs/perf-attribution.md` for artifacts, hashes, and limits.

- Recorded the P25ao adaptive node-equivalence cache screen at base
  `d54147516440a91b8eda6983251c7cd6c4be2707`. The candidate started with two
  entries and doubled after mixed misses and hit streaks. Focused collision
  and epoch tests passed, but Swift time rose `1.72%` and authenticated
  recovery deletion time rose `26.34%`. Recovery bytes rose `0.17%` and
  allocations rose `0.90%`. The candidate was reverted. Keep the fixed
  `16384` entry cache. See `docs/perf-attribution.md` for artifacts and
  hashes.

- Recorded the P25x-P25ab performance blocker at publication base
  `8c80a46e450d906fc9ce1665c189497b02483a3e`. P25x used evidence base
  `3d6cd2628f7a42c348f51dce0a0ed9b92b183c6a`. P25y and P25z used evidence
  base `675697a1144fad306489c5142aedaae0825545d9`. P25aa and P25ab used
  evidence base `2c533f5c19f5f7ab9b586cd8454f0cdc4ece014b`. P25x's
  condense guard passed focused correctness checks but lacked a proven generic
  invariant. P25y regressed the primary trio by geometric means of `+7.01%`,
  `+3.79%`, and `+2.23%`; recovery rose `+2.41%`. P25z found no safe
  reduction shortcut. P25aa's field-scan candidate rose `+1.70%` on the
  six-seed recovery screen. P25ab found material field-path execution, but no
  safe optimization. Node-arena growth used `74.98%` of allocated bytes.
  The retry bypass remains correctness-invalid. No 20-seed run was warranted.
  Earlier P25y figures `+1.40%`, `+2.95%`, `+0.44%`, and `+2.62%` are
  unsupported by this artifact set. Earlier P25aa figures `+1.00%` and
  `+0.86%` are also unsupported. The authenticated raw files supersede both
  sets of figures.
  No code ships. Keep issue #454 open. See `docs/perf-attribution.md` for
  artifacts and the reopening condition.

- Recorded the P25ac-P25ae issue #454 incremental arena retention screen at
  P25ac evidence base `8c80a46e450d906fc9ce1665c189497b02483a3e`, P25ad-P25ae
  evidence base `af8a9a5bdb5bd1ac03762bc9a4f1a89f42463682`, and publication
  base `6a22fcf82c4d84ab613c68084ad356eb52bb4eac`. P25ac used a same-length
  edit that took the token-invariant leaf fast path, so it recorded zero
  incremental arena acquisition and zero new nodes. P25ad traced that path
  and selected the authenticated Go `recovery_deletion` edit. P25ae's 2 MiB
  retention candidate improved the pooled lane, but the drained control
  improved bytes per operation by only 0.61% and increased maximum resident
  set size (RSS) by 7.39%. Keep issue #454 open. The candidate was fully
  reverted. Ship no
  production or test change. Reopen only when the drained lane meets the
  allocation target and the RSS limit. See `docs/perf-attribution.md` for
  artifacts, counters, limits, and the superseding receipt.

- Recorded the P25k-P25w performance blocker at publication base
  `3d6cd2628f7a42c348f51dce0a0ed9b92b183c6a`. P25k ranked the remaining
  source-owned full-parse costs but found no safe duplicate operation.
  P25l through P25n found no safe dispatch, token-source, lexer, or GLR
  ranking reduction. P25o could not use branch counters because Docker
  reported `No permission to enable branches event`. P25p found no new
  target. P25q separated incremental edit and no-edit costs: the edit path
  spent `88.8 ns` in `Tree.Edit`, `420.0 ns` in reuse, and zero time in
  reparse or rebuild; the no-edit path was a same-source identity check.
  All profile containers used one CPU and reported no timeout or out-of-memory
  event. P25r through P25t isolated the Go `recovery_deletion` forward path,
  but found no generic operation to remove. P25u audited that evidence and
  kept the performance lane open. P25v compared the accepted-error retry with
  a diagnostic bypass; all deep Go/C digests stayed equal, but single-run wall
  and RSS differences are diagnostic, not performance evidence. P25v's focused
  parity diagnostic passed, but no candidate passed the proof boundary. No
  production code ships, and issue #454 remains open. P25w superseded the
  P25v hypothesis: the independent exact route exposed an incremental digest
  mismatch when the retry was bypassed. No randomized performance gate ran.
  See
  `docs/perf-attribution.md` for artifacts and the
  reopening condition.

- Recorded the P25h-P25j parser-core dispatch blocker at evidence base
  `41d0b9de133de777aeba9c1dca091903da052a7f`. P25i used evidence base
  `137860ebd80921094e5a8069007d49188dcb5e50`. P25j used evidence base
  `5d39d9658f5071c5c0f476eaadc6ae067e6c77e1`. The publication base is
  `526815a853713ef8af114170f87e94eed6438e85`. A fresh quiet profile placed
  `3.31%` flat CPU time in `dispatchPassActive` and `13.25%` in
  `runtime.duffcopy`. A value projection copied `head`, `s3Region`,
  `shifted`, `accepted`, and `paused`. Its raw diff SHA-256 is
  `1a21f58236d65b6f2c91d74c6a9be322c4d0e095a929452218b60ebfcfeae776`.
  The primary trio geometric mean (geomean) improved `0.79%`, but the
  authenticated generalized LR (GLR) control regressed `11.03%`
  and bytes per operation
  regressed `16.61%`. Warm three-sample maximum resident set size (RSS)
  increased from `600000 KiB` to `610240 KiB`. Structural counters stayed
  equal. Focused tests and Go parity reproduced baseline results. No code
  ships. A P25i scalar follow-up removed the aggregate snapshot. Its six-seed
  diagnostic screen was neutral on authenticated generalized LR (GLR), and
  its warm RSS median increased `0.95%`. No P25i 20-seed publication occurred.
  Keep issue #454 open. See `docs/perf-attribution.md` for limits, artifacts,
  and the field-projection reopening condition.

  P25j screened one distinct 224-byte `linearGroup` copy outside the rejected
  dispatch header snapshots. Field-wise initialization removed that assembly
  copy while preserving the zero-value slot invariant. Its raw diff SHA-256 is
  `a055e19160f401b266c6afb43a4be8e24bd058434c05ba6b3050b3629b27404b`.
  The six-seed alternating screen was neutral. Its geomean changed by
  `-0.07%`, with no systematic
  bytes-per-operation, allocation, or parser-work change. The candidate was
  rejected before a 20-seed campaign or RSS measurement. Ship no code. See
  `docs/perf-attribution.md` for profile identities, artifacts, and reopening
  conditions.

- Recorded the P25g parser-core dispatch blocker at evidence base
  `1c30650814ec6e65cbf31184301bf4776f3e5f41` and publication base
  `54c7f521505e23b7a32c84c2a14d3bd3175c09dd`. A fresh quiet profile measured
  central processing unit (CPU) time. It placed `12.29%` flat time in
  `runtime.duffcopy` and `5.98%` in the generic dispatch pass. The rejected hypothesis replaced one 224-byte header value
  copy with indexed access. Its raw diff SHA-256 is
  `7c9b90937af20c0d5ffb5768e224fe718201a2592f2f4cf1469e50da40fbac65`.
  The candidate regressed the primary trio geomean by `+7.02%`, and the
  authenticated `grammargen_lr` control by `+54.28%`. Full-parse bytes rose
  `+9.49%`. The three-sample maximum resident set size (RSS) median rose
  `+1.92%`. No code ships.
  Keep issue #454 open. See `docs/perf-attribution.md` for the proof limits,
  artifacts, and field-level projection reopening condition.

- Removed duplicate dynamic-precedence dispatch in `gssEntryHash` while
  preserving semantics. The primary trio changed by `+0.16%` for full parsing,
  `+0.21%` for single-byte edits, and `-3.86%` for no-edit parsing. Its
  geometric mean (geomean) changed by `-1.18%`. Bytes per operation and
  allocations per operation stayed unchanged. The real `grammargen_lr` run
  improved by `-3.13%` (`p=0.004`, `n=20`). The three-sample maximum resident
  set size (RSS) medians were `615840 KiB` and `593760 KiB` (`-3.59%`). The
  candidate has two `157 allocs/op`
  outliers; other samples report `156 allocs/op`. Focused Go, locked-C, hash,
  merge, forest, raw-shape, and incremental gates passed. The P25e profile
  supplies attribution. Its SHA-256 is
  `96bead7a8c448a597e4986839b000b602a08bf72b5ffaa5685fa72dcc432715c`.
  Exclude the failed `20260823T061724Z` runtime probe. No accepted run timed
  out or exhausted memory. Keep issue #454 open. See
  `docs/perf-attribution.md` for the evidence base and validation artifacts.

- Recorded the P25e issue #454 fresh-profile investigation collected at
  evidence base `14f6692fac65eab817f65af8cc6072e423ca6563` and published
  from main commit `2b755f744aef8dd253a4415ca4a5816fa85b0dbb`. The workload
  used one Go
  grammar and four authenticated fixtures. It used 20 sequential seeds,
  `GOMAXPROCS=1`, `GOFLAGS=-p=1`, `-count=1`, `-benchtime=750ms`,
  `-benchmem`, and shuffle seeds 1 through 20. The receipt records every
  fixture identity, deep digest, metric mean, and metric range. One resident
  set size (RSS) sample measured `601600 KiB` on four Docker CPUs without
  CPU pinning. The CPU profile SHA-256 is
  `96bead7a8c448a597e4986839b000b602a08bf72b5ffaa5685fa72dcc432715c`.
  The profile includes untimed admission work. The broad frames do not
  identify a safe grammar-agnostic candidate. The evidence has no
  incremental or issue #454 recovery proof. Exclude the no-test
  `050742Z` run and the compile-failed `050817Z` run. Keep issue #454 live.
  Ship no candidate code. See `docs/perf-attribution.md` for the complete
  evidence receipt and reopening condition.

- Recorded the P25d issue #454 C# fresh-parse performance blocker at base
  commit `731f8a9d9440a006b2cc6b56ef5b31c0ff3b5ce7`. The synthetic source
  sweep used requested sizes from 2 KiB through 32 KiB. It has no direct
  locked-C parity proof and does not measure incremental parsing because the
  C# scanner does not support incremental reuse. Keep issue #454 live. Ship
  no candidate code. Three failed construction artifacts are quarantined;
  corrected replacements passed. See `docs/perf-attribution.md` for exact
  source hashes, controls, resource results, artifacts, and reopening
  conditions.

- Recorded the P25c issue #454 Objective-C transient-delete performance
  blocker at source commit `838aba943038248529429a572c4d6d98359bd87e`.
  The eight-size sweep found no discrete threshold between 512 KiB and
  1 MiB. Each delete used five attempt entries and four retry passes.
  Fresh and incremental trees matched by digest. The Objective-C stack-cap
  helper is grammar-specific. No safe grammar-agnostic candidate passed the
  proof boundary. Keep issue #454 and the performance arm live. No production
  or test change survives. See `docs/perf-attribution.md` for the receipt,
  artifacts, and reopening condition.

- Recorded the P25b issue #454 performance blocker at source commit
  `18d63b6f7802b28a0ddb889327fcd4ebebb99426`. The exact 137 KiB base source
  matched the locked C tree. The one-byte edited source did not. The Go fresh
  and incremental edited trees matched each other, but both differed from C
  at the first error node. The incremental run rejected reuse, allocated
  3,165,354 to 3,213,594 transient nodes, and replaced the discarded result
  with one default-budget full parse. The focused Docker correctness and
  locked-C ratchets passed. Keep issue #454 and the performance arm live. No
  production code changed. See `docs/perf-attribution.md` for the receipt,
  artifacts, and reopening condition.

- Recorded the P25a fresh-profile performance blocker at main commit
  `0448715e9a80305556b687b6ecaf041da42e9d9d`. The primary trio produced no
  defensible bounded candidate. The profile used one CPU, `GOMAXPROCS=1`,
  stable single-process settings. The recorded commands ran sequentially.
  Full parsing used 12,453 bytes per operation (B/op) and four allocations
  per operation (allocs/op). The incremental lanes used zero B/op and zero
  allocs/op. Maximum resident set size (RSS) ranged from 49,868 to 50,668
  KiB. No code changed. The receipt includes no Docker correctness run or
  20-seed publication. Keep the performance arm live. See
  `docs/perf-attribution.md` for the proof boundary, artifacts, and reopening
  condition.

- Recorded the P24i final performance blocker at main commit
  `603f64155651888d46937e6b5df461873283b9a1`. After P24a through P24h, no
  safe bounded candidate remained. P24i made no code change and ran no
  20-seed campaign. The focused Docker baseline passed at
  `/tmp/gotreesitter-p24i-investigation/harness_out/docker/20260822T234737Z`.
  Keep the performance arm live until a fresh quiet-host profile identifies a
  bounded candidate. See `docs/perf-attribution.md` for the proof obligations.

- Recorded the P24h transient-parent dispatch predicate rejection. The
  candidate changed only `parser_reduce.go` at base commit
  `30f470f5c2bf18540f7a18b2b22a7e33b88d4e10`. The candidate diff SHA-256 is
  `2a57aef7c0eac33b802439506ac01b92e29d3286ee5a78fc482f26d4b7630c8c`.
  Focused Docker tests and Go and C parity matched the baseline. The accepted
  20-seed, 40-process publication found no significant timing improvement.
  Full-parse bytes increased in the raw means, while allocations stayed
  neutral. The candidate code does not ship. See `docs/perf-attribution.md`
  for the full receipt and reopening condition.

- Recorded the P24g conditional recovery-scratch reset rejection. The
  candidate changed only `parser.go` at base commit
  `30f470f5c2bf18540f7a18b2b22a7e33b88d4e10`. The candidate diff SHA-256 is
  `f1bf93c698c41d06c77a123ee6ab255e7caae61f6406d7171cbeee4355bdaa01`.
  Focused Docker tests passed. Go real-corpus and Go-to-C parity matched the
  baseline known divergences. The 20-seed, 40-process publication found
  significant regressions in full parsing and no-edit incremental parsing.
  The candidate code does not ship. See `docs/perf-attribution.md` for the
  full receipt and reopening condition.

- Recorded the P24f stack-entry state extraction rejection. The candidate
  changed exactly one file, `no_tree_node.go`, from experiment base commit
  `48e844d9a73863cb92367c4db10f02bc5c09375d`. This receipt uses main commit
  `f42b88ac9014537d20d3edd76e2c9caa4330a579`. The candidate diff SHA-256 is
  `3f930b8109c3a2be5b8aabfa4161c71148aa9a15277e2407dab32976b8c8e7d1`.
  Focused Docker tests and Go and C parity passed. The 20-seed publication
  used 40 isolated processes, alternating order, `GOMAXPROCS=1`, `-count=1`,
  750 milliseconds, and `-benchmem` on the primary trio. Benchstat found a
  +0.04% geomean change with no significant lane improvement. The paired
  geomean result was −0.236%, with a 95% interval of [−0.772%, +0.300%].
  Allocations stayed neutral. An auxiliary run measured 591,840 KiB baseline
  resident set size (RSS) and 608,000 KiB candidate RSS. The candidate code
  does not ship. See
  `docs/perf-attribution.md` for the proof boundary and reopening condition.

- Recorded the P24e raw-shape hashing rejection. The candidate changed only
  `raw_shape.go` at base commit
  `098620ad5e39d7b69b258239d1059a1e33bea892`. The candidate diff SHA-256 is
  `e92471c690c7d6fed16d593044a449b0557b8b78380718173731a70a62842996`.
  This receipt is based on main commit
  `56b97e092d0fb034bddb9e65cc617ebb933cc718`.
  Focused Docker tests and Go and C parity passed. The accepted 20-seed,
  40-process publication found a +0.16% geometric mean (geomean) change, with
  no significant lane improvement. The parity receipt records two tree matches
  and three known baseline divergences; see
  `/tmp/gotreesitter-p24e-candidate/harness_out/grammargen_cparity/20260822_143121-p24e-raw-shape-go/container.log`.
  Full parsing used 54.10 KiB and four allocations per operation in both
  variants. The candidate code does not ship. See `docs/perf-attribution.md`
  for the full receipt and reopening condition.

- Recorded the P24d authenticated single-head shift rejection. The candidate
  changed exactly two files in the generic parser-core driver and its tests.
  The combined candidate diff SHA-256 is
  `5181912ec91f0bc1ecd504d06db488d3dd9145fdc5d3d5486300756661a4fc59`.
  The accepted 20-seed publication found a +0.72% geomean regression, a
  significant no-edit regression, and a significant full-parse byte increase.
  The candidate code does not ship. See docs/perf-attribution.md for the
  correctness, parity, and performance receipt.

- Recorded the P24c exact-single-pop direct-append rejection. The direct-append
  path itself already shipped in ancestor `b9106e78635244b59dc9c9b75aa4863b89c99630`.
  P24c tested only helper inlining inside `condenseWithOutcomeAtomic`. The
  candidate changed exactly these two files:
  `internal/parsercorephase0/core.go` and
  `internal/parsercorephase0/condense_direct_append_test.go`.
  The audit patch hashes are `2dbcf54b185214e609d0cade7bf53ea6408150e6b0857ac104f24c3fee759438`
  for the core patch, `418f60f9d20948d161adfe510fc068cc622ca4660f95aeef7476cde6ff05b0af`
  for the focused test patch, and
  `48a5ab605ff49373017aa5a5a31b423692619a3cecf71d9be9fd9f46a37190c3` for
  the combined two-file patch. Focused Docker correctness passed after the
  final fix. The stale pre-final package attempt is excluded. Generic driver
  failures reproduced on baseline. JSON and CSS parity each passed 5/5.
  The accepted 20-seed alternating publication found a +1.72% geomean
  regression. The candidate code does not ship. See docs/perf-attribution.md
  for the full receipt.

- Recorded the P24b owner-plus-lineage scheduler transaction as a performance
  no-go. The candidate changed three files and had diff SHA-256
  c064480db960885558cce4eff8b22679a3dffed996d908f938fa5e480f92dee.
  Focused correctness gates passed. The publication used 20 seeds, 40
  isolated processes, and 120 rows. Benchstat found no significant target
  improvement. Paired means rose in all three lanes. The candidate code does
  not ship. The corrected unit receipt is
  `/tmp/gts-p24b-owner-lineage-20260822/harness_out/docker/20260822T184141Z-p24b-owner-lineage-unit-corrected-20260822`.
  It runs all seven combined owner-lineage tests and the existing owner-only
  rollback control. The earlier `20260822T180959Z-p24b-owner-lineage-unit-final2`
  receipt is superseded and excluded: its anchored expression matched no
  combined test. See docs/perf-attribution.md for the full receipt.

### Correctness

- Record the C26h Swift issue #576 producer-boundary blocker at main commit
  `41d0b9de133de777aeba9c1dca091903da052a7f`. The six prefixes from
  `FloatingPointToString.swift` retain different Go and locked-C digests.
  Go emits deterministic finite automaton (DFA) identifier token 160 for
  `MutableSpan` at bytes `6828..6839`. Locked C emits `ERROR`, detects the
  error, resumes, and skips it. The divergence occurs before recovery
  election and tree materialization. Compact and forest routes decline.
  Incremental reuse reports `external_scanner_unsupported`. The explicit
  controls were one CPU, 4 GiB, `-parallel=1`, `GOFLAGS=-p=1`, and
  `GOMEMLIMIT=3GiB`. The wrapper does not record `GOMAXPROCS=1`. A timed
  run observed 232,640 KiB maximum resident set size (RSS). No safe
  grammar-agnostic correction is proven. Ship no parser, grammar, or test
  change. Keep issue #576 open. See
  `docs/compact-route-real-corpus-matrix.md` for digests, traces, artifacts,
  and the scanner-aware reopening contract.

- Record the C26f Swift issue #576 `FloatingPointToString.swift` recovery
  blocker at evidence base `5648911ecf509df8ec870a1214917d9e95cf54f1`.
  The 104,681-byte source and its complete 7,316-byte prefix have raw,
  production, and incremental Go trees that differ from locked C. Compact
  and forest routes decline before a certified comparison. The Go Swift blob is
  `be4575bc0acc3c60324aab635d067f940ac5f0557b80a8e3565d1e7d02d53582`.
  The Swift grammar commit is
  `41d6e5fe811ec94229ee71771174a8cce558dfee`.
  C26f artifacts contain incorrect tree-sitter-Go identity fields.
  Treat those fields as artifact defects, not evidence. No production or
  test change survives. Keep issue #576 open. See
  `docs/compact-route-real-corpus-matrix.md` for digests, route telemetry,
  artifact exclusions, Canopy reachability, and reopening conditions.

- Record the C26e Swift issue #576 CollectionAlgorithms recovery blocker at
  current main commit `f0904533b6398775d5df5e01bc34d32feee34900`. Evidence
  comes from `14f6692fac65eab817f65af8cc6072e423ca6563`. The exact 16,871-byte
  prefix and the 24,056-byte tracked source differ from locked C on the raw,
  production, compact, and incremental routes. Compact fallback declines at
  recovery. Forest declines at `dead_end`. Incremental reuse is unsupported
  because of `external_scanner_unsupported`. The authenticated corpus and
  source lock are unavailable. No production or test change survives. Keep
  issue #576 open. See `docs/compact-route-real-corpus-matrix.md` for the
  20-byte unsafe control, evidence, artifacts, and reopening conditions.

- Record the C26d Swift optional-binding recovery blocker at main commit
  `11d9aec70eaef0c0d65c3cd14b8f594d64869c7b`. The `issue-590` artifacts show
  a 118-byte witness and a 27,814-byte corpus witness that differ from locked
  C. Forest reports a `user_type` versus `simple_identifier` mismatch for the
  minimal witness, and the corpus forest route declines. Incremental routes
  report `external_scanner_unsupported` with zero reuse. No production or test
  change survives. Keep issue #576 open. See
  `docs/compact-route-real-corpus-matrix.md` for digests and controls.

- Record the C26c Swift masking-shift blocker under open issue #576.
  The main commit is `77ec4288a115e4ddb1969d2945e8507dad92f1af`.
  This item originated as closed issue #574. The canonical 14-byte
  newline witness has Go and locked-C tree digests
  `0a080f094102d27305084a234d22396a1c4b64cad5be9ab55a9969249f2a67aa` and
  `14b99aace77ea88a972e0d1bbefcdef9f226bb764aeba12bb41c2cf1509610e9`.
  Go absorbs `7` into the infix expression. Locked C emits a sibling error.
  The known-failing `stdlib_ASCII.swift` ratchet passes; it does not establish
  Go/C parity. The audit found no safe grammar-agnostic fix.
  No production or test change survives. Keep issue #576 open. See
  `docs/compact-route-real-corpus-matrix.md` for the control, traces, and
  reopening condition.

- Record the N31b TypeScript dispatcher blocker at main commit
  `731f8a9d9440a006b2cc6b56ef5b31c0ff3b5ce7`. The tracked fixture has source
  SHA-256 `40b4a7a06fde353d8c2b726acb16f59aab44d49d1b6257c37345c2a1f56b9fb7`.
  It records 1,462 visited nodes and 15 rewritten nodes. The available
  positive, typed-arrow, generic-call, and issue-544 controls match locked C
  on the checked routes. Compact fallback remains fail closed. Incremental
  scanner reuse remains enabled. The cap-one diagnostic exposes a typed-arrow
  root-error divergence. The A0 manifest and authenticated corpus do not
  include TypeScript. The generic-call selection test remains skipped. The
  held-out webworker receipt was not rerun because its source is unavailable.
  Keep `dispatch.typescript` live. No production code changed. See
  `docs/root-normalization-retirement.md` for the receipt, artifacts, and
  reopening condition.

- Record the N31c Python dispatcher blocker at main commit
  `14f6692fac65eab817f65af8cc6072e423ca6563`. The A0 manifest excludes
  Python, and the authenticated Python corpus and lock are unavailable. The
  tracked Python fixture records zero rewrites. The positive witness differs
  from locked C only before normalization; production, compact, forest, and
  incremental routes match. Two f-string witnesses differ from locked C on
  every route. Incremental parsing reports
  `external_scanner_unsupported` with zero reuse. Keep `dispatch.python` live.
  No production or registry change survives. See
  `docs/root-normalization-retirement.md` for the receipt, artifacts, and
  reopening condition.

- Record the C26b Swift issue #576 conformance-list recovery blocker at main
  commit `838aba943038248529429a572c4d6d98359bd87e`. The 66-byte
  `associatedtype` witness still differs from locked C. Go emits
  `ERROR[51:64]` with the comma only. Locked C emits `ERROR[51:63]` with a
  nested `Comparable` error. The Go trace first pauses on the comma in parser
  state `2811`. A zero-width `_implicit_semi` then extends the Go span. The
  `stdlib_Stride.swift` corpus ratchet passes, but the audit found no
  grammar-agnostic fix. No production or test change survives. Keep issue #576
  open. See
  `docs/compact-route-real-corpus-matrix.md` for the receipt.

- Record the C26a Swift issue #576 token-production blocker at main commit
  `18d63b6f7802b28a0ddb889327fcd4ebebb99426`. The 20-byte witness still
  differs from the locked C reference parser at the first error node. The
  isolated grammar-agnostic predicate did not change the output. No
  production or test change survives. Keep issue #576 open. See
  `docs/compact-route-real-corpus-matrix.md` for the digests, trace artifact,
  and reopening condition.

### Added

- Add the default-off authenticated D6a drop-cohort frontier producer. It
  binds the scheduler owner and epoch, the election token and scanner
  checkpoints, the ordered participants, the action identity, the derivation
  bytes, digest, and checkpoint, and a seal. D6a does not enable admission,
  history, or verification.

- Add default-off authenticated D6b consumption. Prove common survivor action
  and full derivation. Roll back consumed-state journals. Leave driver and
  admission paths inactive.

- Add default-off D6b driver verification before no-action drops. Keep route
  admission and production drops disabled.

- Keep D6b fail-closed for malformed frontier records. Require every dropped
  participant to share one cohort with the survivor candidate before returning
  a typed decline for a missing common action or exact derivation. Treat a
  mixed-cohort frontier as a fatal error. Continue with the existing
  alternative-set proof. The `grammargen_lr` witness uses production fallback
  because that proof also declines. Keep direct D6b admission ungraduated.

- Record the D6c `grammargen_lr` blocker on receipt branch base `ed0568d9`.
  The original probe ran at `0c34a681`. The survivor derivation digest is
  `9b1c3a249bec15d4b74a7462f701c491e022be80f7a51a5590f1520a76fd2c06`
  with continuation state `1141`. The dropped derivation digest is
  `d72a6fe90ca3aec9883bd00494eb8ca7110ede90d5f09fb5000fdc6441a79e8f` with
  continuation state `680`. At path `[0,4]`, span `1030..1037` (`prodIdx`),
  the survivor is `identifier` symbol `86`, production `0`; the dropped node
  is `parameter_declaration` symbol `113`, production `36`, with one `type`
  child. The D6c admission is a NO-GO. Any continuation-state or public-shape
  mismatch must decline and preserve the existing locked-C production fallback.
  The focused Docker receipt passes the typed D6b decline and the existing
  fallback gate; both trees retain locked-C digest
  `1472cfd9a014d4034dbc1456afd12c282630ef787c3543cf0cecb73619883ad2`.
  The labeled wrapper artifacts are
  `/tmp/gts-d6c-nogo-receipt-20260822/harness_out/docker/20260822T202359Z-d6c-frontier-state-public-shape`
  and
  `/tmp/gts-d6c-nogo-receipt-20260822/harness_out/docker/20260822T202427Z-d6c-grammargen-lr-fallback`.

- Record the Swift #576 unsafe minimal and corpus divergences as open. Keep
  the focused locked-C receipt without changing parser behavior. The locked
  grammar uses commit `41d6e5fe811ec94229ee71771174a8cce558dfee`, version
  `0.7.2`. Current upstream main uses commit
  `172ada1cc4117d0260d9340680b4134adba2bc2c`, version `0.7.3`. Regeneration
  changes the blob size and hash, but it keeps the minimal Go digest and the
  first `bar` mismatch. The corpus target region remains an `ERROR` span from
  `6828` to `6984`, with `MutableSpan` at `6828..6839`. No parser or grammar
  code ships. Keep issue #576 open. See the
  [Swift compact-parser blocker receipt](https://github.com/odvcencio/gotreesitter/blob/6b6d49341699df9314b77d52ea92dc950e7364e4/docs/swift-576-compact-correctness-blocker.md)
  for the full provenance probe and reopening condition.

### Removed

- Swift ternary expressions now come directly from the regenerated grammar
  blob. Parsing no longer runs the source-reparse compatibility pass.

- JavaScript dynamic imports now retain their keyword child during parsing.
  Parsing no longer runs the leaf-repair compatibility path.

- Kotlin interpolated calls now retain their call-expression wrapper during
  reduction. Parsing no longer runs the wrapper-repair compatibility path.

- Bash generated-command assignments now come directly from native scheduling.
  The `zipname=npm-$(node ../cli.js -v).zip` witness matches the raw,
  production, compact, forest, incremental, and locked C trees. The route
  receipt also records direct compact admission or a bounded fallback, plus
  incremental fresh or reuse behavior. Parsing no longer runs the
  generated-command assignment compatibility path.

- Ninja recovery trees now come directly from native reduction. The two A0
  (initial dispatcher census) witnesses
  match raw, production, compact, forest, incremental, and locked C
  receipts. Parsing no longer runs the Ninja compatibility path.

- Ledger recovery trees now come directly from native reduction. The two
  parser-trigger witnesses and the A0 witness match raw, production, compact,
  forest, incremental, and locked C receipts. Parsing no longer runs the
  Ledger compatibility path.

- JSDoc recovery trees now come directly from native lexer and reduction
  behavior. Both producer witnesses match raw, production, compact, forest,
  incremental, and locked C receipts with zero rewrites. Parsing no longer
  runs the JSDoc compatibility path.

### Fixed

- Record the `dispatch.c_sharp` blocker at main commit
  `ef57c9d1b73bac046ef40f2a111bb76db643ebfd`. The A0 manifest excludes C#;
  the tracked census records one C# fixture with 2,085 rewrites. The focused
  probe keeps one exact positive control, but the A0 and recovery witnesses
  still differ from locked C. Forest declines the recovery witnesses, and
  incremental reuse remains unsupported because the grammar has an external
  scanner. Keep the arm live. No parser or registry code changes ship. See
  `docs/root-normalization-retirement.md` for the digests, artifacts, and
  reopening condition.

- Rechecked the `dispatch.c_sharp` blocker at current main commit
  `83e0cfbc30ad82e2f327d58e35eea9f438a0ffda`. The one-language Docker guard
  passed with one CPU. The positive control matches locked C on every route.
  The A0, issue #454, and malformed witnesses still differ from locked C.
  Forest declines those witnesses, and incremental reuse remains unsupported.
  Keep the arm live. Ship no parser or registry code changes. See
  `docs/root-normalization-retirement.md` for current artifact hashes and
  reopening conditions.

- Corrected the PHP issue #454 recovery-leaf flags at base commit
  `55681868d3a23971d042f9f79083fd6d39c7e33b`. A recovery region now needs a
  source-bearing parsed prefix. Each cleared leaf also needs positive internal
  deterministic finite automaton (DFA) provenance.
  The prefix proof rejects pending, missing, error, dirty, and invalid payloads.
  It also rejects payloads that end after the current token starts.
  Recovery rejects end-of-input, zero-width, generated, external, missing,
  no-lookahead, and error-mode tokens. The raw, production, compact fallback,
  and locked-C `gts-deep-tree-v1` digests now equal
  `1516308c38163089778464ad171875308c559af11af7c8c03ee17ae4eacd23c6`.
  Compact still records `routed=0` and `fallback=1` on recovery. This change
  does not graduate PHP compact admission. The incremental memory budget,
  resident set size, and remaining issue #454 performance work stay open. See
  `docs/issue-454-compact-correctness-blocker.md`.

- Reject the issue #454 generic recovery candidate from PR #793. The candidate
  code and test hash is
  `71fdb2ab00f8f31e74b7e165f381c0856bd3720abdeb4d1556454d0cc75c50fa`.
  The rejected parser diff hash is
  `60a2252eca3f65cf427d709c96729eb41572f2388b1fad64c946d390c3a94db1`.
  Continuous integration (CI) run `32609724840` exposed deterministic Cobol,
  WGSL, and Cooklang changes. The field splice passes focused tests and
  preserves the audited Cobol, WGSL, and Cooklang baselines. No
  grammar-agnostic predicate supports the leaf change. Reject the C-name guard.
  No parser code ships. Keep issue #454 open. See
  `docs/issue-454-compact-correctness-blocker.md` (retired).

- Record the issue #454 compact-parser correctness blocker. A 1 KiB fresh Go
  tree differs from locked C at
  `/translation_unit/function_definition[0]/compound_statement[2]/ERROR[2]/number_literal[0]`.
  Issue #454 reports C latency with correctness marked OK. This repository uses
  an internal deterministic C witness. Go marks the `number_literal` as an
  error, and C does not. The original source has 140,288 bytes. The edited
  source has 140,287 bytes. The same difference persists at 4, 16, 64, and
  137 KiB. Incremental Go equals fresh Go at 137 KiB, and the memory-budget fallback reports
  `incremental_parse_memory_budget_full_retry`. The fresh-parse mismatch makes
  retry selection unable to fix C parity. Status: NO-GO. Keep issue #454 open.
  See `docs/issue-454-compact-correctness-blocker.md` (retired).

- Record the `dispatch.rust` blocker receipt at base
  `97a7bde26bac9b1a110bbf9216cc681ca59cc5aa`. Keep the arm live. The receipt
  covers 23 zero-rewrite Rust witnesses and exact locked-C production, compact,
  forest, and incremental output for the registered smoke and tracked
  witnesses. The full authenticated Rust census is unavailable. The Rust
  real-corpus run still reports two structural mismatches in `weird-exprs.rs`.
  Keep the registry unchanged. See `docs/root-normalization-retirement.md`.
- Record the `dispatch.apex` blocker receipt at base
  `f42b88ac9014537d20d3edd76e2c9caa4330a579`. Keep the arm live. The receipt
  covers four registered witness families, five clean route witnesses, and
  three malformed recovery witnesses. The forest route still diverges from
  locked C. See `docs/root-normalization-retirement.md`.

- Record the `dispatch.hlsl` blocker receipt at base
  `0b4470b0156afb1e3492f7f5f6a618c9e50f7c33`. Keep the arm live. The A0
  manifest records three HLSL files, three checks, three runs, and zero
  rewrites. The clean negative-number cast rewrites on production, compact,
  forest, and incremental routes, but normalized output misses the C `left`
  field. The malformed cast and unorm witnesses still diverge from locked C.
  The authenticated HLSL corpus is unavailable. No registry or production
  code changes are included. See `docs/root-normalization-retirement.md`.

- Reconfirm the DTD locked-C blocker at base
  `30f470f5c2bf18540f7a18b2b22a7e33b88d4e10`. Keep `dispatch.dtd` live. The
  raw route matches the production route by deep digest for all four
  witnesses. Production, compact, forest, and incremental routes record zero
  dispatcher rewrites. Two recovery witnesses still differ from locked C at
  exact error flags. The full authenticated corpus remains unavailable. See
  `docs/root-normalization-retirement.md`.

- Record the `dispatch.corn` blocker receipt at base
  `613a0775a329998a0af0c6f24251c8008c6783aa`. Keep the arm live. The A0
  manifest records three Corn files, three checks, three runs, and zero
  rewrites. The quoted-path trigger rewrites four nodes and still differs from
  locked C. The malformed quoted-path witness differs in one error flag. The
  full Corn corpus is unavailable. No registry or production code changes are
  included. See `docs/root-normalization-retirement.md`.

- Record the `dispatch.ada` blocker receipt at base
  `30f470f5c2bf18540f7a18b2b22a7e33b88d4e10`. Keep the arm live. The receipt
  covers nine clean and two malformed witnesses across raw, production,
  compact, forest, and incremental routes. The raw route elects the wrong
  derivation for seven clean witnesses. The production pass rewrites seven
  witnesses and still differs on two. Both malformed witnesses differ from
  locked C. The full real-corpus census is unavailable. See
  `docs/root-normalization-retirement.md`.

- Record the `dispatch.bitbake` blocker receipt at base
  `9f6380a8a0795b631a0b5e3a573253977f673bf4`. Keep the arm live. A0 covers
  three files, 40358 visited nodes, two error roots, and zero rewrites. The
  focused receipt covers eight witnesses across raw, production, compact,
  forest, incremental, and locked-C routes. The medium and large A0 witnesses
  differ at `/recipe`. Three constructed producer witnesses also differ. The
  full authenticated corpus is unavailable. Do not change registry or
  production state. See `docs/root-normalization-retirement.md`.

- Record a durable Doxygen locked-C blocker receipt. Keep `dispatch.doxygen`
  live. The three A0 witnesses report zero raw and production rewrites. The
  historical childless and recovered routes report 3 and 14 named rewrites
  across production, compact, forest, and incremental routes. The real corpus
  has no Doxygen directory, so its census remains uncovered. The current
  denominator is 31 dispatcher arms, 33 dispatcher languages, 32 live entries,
  and 56 retired entries. The focused artifacts are
  `harness_out/docker/20260822T202538Z-doxygen-blocker-routes-final` and
  `harness_out/docker/20260822T202308Z-doxygen-blocker-locked-c`, with the
  registry and census gates at
  `harness_out/docker/20260822T202324Z-doxygen-blocker-registry-a0` and
  `harness_out/docker/20260822T202335Z-doxygen-blocker-census`. Locked C
  differs at `/document` for CMakeLists and example, and at `/ERROR` with
  `children=0` versus `children=279` for metrics. Status: `NO-GO`;
  `KEEP LIVE`.

- Make the explicit forest route fail closed on an `ERROR` root. Reuse the
  existing forest decline decision. Keep Ledger recovery triggers on the
  production fallback until their forest trees match the locked C tree.

- Preserve lexer skip-transition provenance for JSDoc padding. The producer
  checkpoint records zero rewrites and equal raw and production digests on
  every covered route. Preserve the root span for an authenticated leading DFA
  skip. Keep unproven non-trivia gaps fail-closed.

- Align the Bash skipped-escape and Erlang leading-skip witnesses with locked
  C. Keep Bash `e \\ cho hi` clean. Keep Erlang `\x010` and `\x100` clean with
  root span `1..2`.

- Correct the Markdown scanner documentation for [issue #454](https://github.com/odvcencio/gotreesitter/issues/454).
  Mark Markdown as `certified reuse`. Changed-token and shape-changing edits
  can still use the production full-parse fallback when reuse gates reject the
  edit. Keep Markdown Inline as `fallback (uncertified)`.

- End recovery convergence after a clean condense. Pending forks no longer
  keep clean C initializer suffixes on the recovery merge path.

### Performance

- Record the P24a memo-probe benchmark as a NO-GO. The single-byte edit lane is
  0.93% slower with p<0.001. Do not ship the two-file candidate. See
  `docs/perf-attribution.md` for the receipt.

## Older releases

Entries before v0.52.0 moved to the changelog archive to keep this file
focused on current releases:

- [v0.44.1 – v0.51.0](docs/changelog/archive-1.md)
- [v0.24.1 – v0.44.0](docs/changelog/archive-2.md)
- [v0.1.0 – v0.24.0](docs/changelog/archive-3.md)

[Unreleased]: https://github.com/odvcencio/gotreesitter/compare/v1.0.0-rc.4...HEAD
[1.0.0-rc.4]: https://github.com/odvcencio/gotreesitter/compare/v1.0.0-rc.3...v1.0.0-rc.4
[1.0.0-rc.3]: https://github.com/odvcencio/gotreesitter/compare/v1.0.0-rc.2...v1.0.0-rc.3
[1.0.0-rc.2]: https://github.com/odvcencio/gotreesitter/compare/v1.0.0-rc.1...v1.0.0-rc.2
[1.0.0-rc.1]: https://github.com/odvcencio/gotreesitter/compare/v0.59.0...v1.0.0-rc.1
[0.59.0]: https://github.com/odvcencio/gotreesitter/compare/v0.58.0...v0.59.0
[0.58.0]: https://github.com/odvcencio/gotreesitter/compare/v0.57.0...v0.58.0
[0.57.0]: https://github.com/odvcencio/gotreesitter/compare/v0.56.0...v0.57.0
[0.56.0]: https://github.com/odvcencio/gotreesitter/compare/v0.55.1...v0.56.0
[0.55.1]: https://github.com/odvcencio/gotreesitter/compare/v0.55.0...v0.55.1
[0.55.0]: https://github.com/odvcencio/gotreesitter/compare/v0.54.0...v0.55.0
[0.54.0]: https://github.com/odvcencio/gotreesitter/compare/v0.53.0...v0.54.0
