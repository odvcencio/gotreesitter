package grammars_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	golang "github.com/odvcencio/gotreesitter/grammars/go"
)

// Example_parse parses one language with its standalone grammar package,
// checks the failure modes, and releases the tree.
func Example_parse() {
	lang := golang.Language()
	parser := gotreesitter.NewParser(lang) // one Parser per goroutine
	src := []byte("package main\n\nfunc main() { x := }\n")

	tree, err := parser.Parse(src)
	if tree != nil {
		defer tree.Release() // nodes from this tree are invalid after Release
	}
	if err != nil { // setup failure: tree is nil
		panic(err)
	}
	if tree.ParseStoppedEarly() { // timeout, cancel, memory or work limit
		panic(fmt.Sprintf("stopped early: %s (root is an empty ERROR node)", tree.ParseStopReason()))
	}
	root := tree.RootNode()
	fmt.Println(root.SExpr(lang)) // fmt.Println(root) prints a struct, not the tree
	fmt.Println("syntax errors:", root.HasError())

	// Output:
	// (source_file (package_clause (package_identifier)) (function_declaration (identifier) (parameter_list) (block (statement_list (short_var_declaration (expression_list (identifier)) (expression_list (identifier)))))))
	// syntax errors: true
}

// Example_incrementalEdit shows the incremental edit protocol: describe the
// edit, record it on the old tree, then reparse.
func Example_incrementalEdit() {
	// pointAt returns the row and byte column of off in src.
	pointAt := func(src []byte, off uint32) gotreesitter.Point {
		row := uint32(bytes.Count(src[:off], []byte("\n")))
		col := off
		if i := bytes.LastIndexByte(src[:off], '\n'); i >= 0 {
			col = off - uint32(i) - 1
		}
		return gotreesitter.Point{Row: row, Column: col}
	}
	// replace edits oldSrc[start:end] to text and returns the new source and edit.
	replace := func(oldSrc []byte, start, end uint32, text string) ([]byte, gotreesitter.InputEdit) {
		newSrc := append(append(append([]byte{}, oldSrc[:start]...), text...), oldSrc[end:]...)
		newEnd := start + uint32(len(text))
		return newSrc, gotreesitter.InputEdit{
			StartByte: start, OldEndByte: end, NewEndByte: newEnd,
			StartPoint: pointAt(oldSrc, start), OldEndPoint: pointAt(oldSrc, end), NewEndPoint: pointAt(newSrc, newEnd),
		}
	}

	lang := golang.Language()
	parser := gotreesitter.NewParser(lang)
	src := []byte("package main\n\nfunc f() { g(1) }\n")
	oldTree, err := parser.Parse(src)
	if oldTree != nil {
		defer oldTree.Release()
	}
	if err != nil {
		panic(err)
	}

	start := uint32(bytes.Index(src, []byte("f()")))
	newSrc, edit := replace(src, start, start+1, "renamed")
	oldTree.Edit(edit) // edit the old tree before reparsing

	newTree, prof, err := parser.ParseIncrementalProfiled(newSrc, oldTree)
	if newTree != nil {
		defer newTree.Release() // release both trees once each
	}
	if err != nil {
		panic(err)
	}
	if prof.ReuseUnsupported {
		fmt.Println("fresh reparse:", prof.ReuseUnsupportedReason)
	} else {
		fmt.Println("reused subtrees:", prof.ReusedSubtrees > 0)
	}
	// Syntax changes plus text changes (a rename keeps the tree shape).
	fmt.Println("syntax changes:", gotreesitter.DiffChangedRanges(oldTree, newTree))
	fmt.Println("text changes:", oldTree.ChangedRanges())
	fmt.Println(newTree.RootNode().SExpr(lang))

	// Output:
	// reused subtrees: true
	// syntax changes: []
	// text changes: [{19 26 {2 5} {2 12}}]
	// (source_file (package_clause (package_identifier)) (function_declaration (identifier) (parameter_list) (block (statement_list (expression_statement (call_expression (identifier) (argument_list (int_literal))))))))
}

// Example_concurrentQueries shows what may be shared between goroutines: a
// ParserPool and a compiled Query, with one cursor per goroutine. Results
// are stored by file index, so the output order is the input order.
func Example_concurrentQueries() {
	lang := golang.Language()
	pool := gotreesitter.NewParserPool(lang) // safe to share; a Parser is not
	query, err := gotreesitter.NewQuery(`(function_declaration name: (identifier) @fn)`, lang)
	if err != nil { // compile once, share for execution
		panic(err)
	}
	files := [][]byte{
		[]byte("package a\n\nfunc A() {}\nfunc B() {}\n"),
		[]byte("package b\n\nfunc C() {}\n"),
	}
	var wg sync.WaitGroup
	out := make([][]string, len(files))
	for i, src := range files {
		wg.Add(1)
		go func(i int, src []byte) {
			defer wg.Done()
			tree, err := pool.Parse(src)
			if tree != nil {
				defer tree.Release()
			}
			if err != nil {
				return
			}
			cur := query.Exec(tree.RootNode(), lang, src) // one cursor per goroutine
			for {
				m, ok := cur.NextMatch()
				if !ok {
					break
				}
				for _, c := range m.Captures {
					out[i] = append(out[i], c.Text(src)) // Text honors #strip!/#offset!
				}
			}
			// A Highlighter or Tagger owns one Parser: make one per goroutine.
			hl, err := gotreesitter.NewHighlighter(lang, golang.HighlightQuery())
			if err == nil {
				_ = hl.Highlight(src)
			}
		}(i, src)
	}
	wg.Wait()
	fmt.Println(out)

	// Output:
	// [[A B] [C]]
}

// Example_tagsAndOutline shows language detection, tags, and an outline from
// the registry. Use ResolveTagsQuery, not entry.TagsQuery: the field is
// empty for every built-in grammar.
func Example_tagsAndOutline() {
	entry := grammars.DetectLanguage("server.go")
	if entry == nil {
		panic("unsupported file type")
	}
	lang := entry.Language()
	tagsQuery := grammars.ResolveTagsQuery(*entry)
	if tagsQuery == "" {
		panic(fmt.Sprintf("%s has no tags query", entry.Name))
	}
	src := []byte("package demo\n\ntype Registry struct{}\n\nfunc (r *Registry) Add(name string) { helper() }\n")
	tree, err := entry.Parse(src)
	if tree != nil {
		defer tree.Release()
	}
	if err != nil {
		panic(err)
	}

	tagger, err := gotreesitter.NewTagger(lang, tagsQuery)
	if err != nil {
		panic(err)
	}
	for _, t := range tagger.TagTree(tree) { // reuse the parsed tree
		fmt.Println(t.Kind, t.Name)
	}

	outliner, err := gotreesitter.NewOutliner(lang, tagsQuery,
		gotreesitter.WithOutlineOwnerRules(grammars.OutlineOwnerRules(*entry)))
	if err != nil {
		panic(err)
	}
	symbols, report := outliner.OutlineTree(tree)
	for _, s := range symbols {
		fmt.Printf("%s %s owner=%q\n", s.Kind, s.Name, s.Owner)
	}
	fmt.Printf("kinds: %v omitted: %d declined: %q\n", outliner.DefinitionKinds(), report.Omitted(), report.DeclineReason)

	// Output:
	// definition.struct Registry
	// definition.method Add
	// reference.call helper
	// struct Registry owner=""
	// method Add owner="Registry"
	// kinds: [function interface method struct type] omitted: 0 declined: ""
}

// Example_parseLimits shows how to bound a parse and tell an early stop
// from syntax errors inside a complete tree.
func Example_parseLimits() {
	big := []byte("package main\n\n" + strings.Repeat("func f() { a := 1; _ = a }\n", 2000))
	lang := grammars.GoLanguage()

	p := gotreesitter.NewParser(lang)
	p.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: 1000})
	tree, err := p.ParseStrict(big)
	var stop *gotreesitter.ParseStoppedEarlyError
	if tree != nil && errors.Is(err, gotreesitter.ErrParseStoppedEarly) && errors.As(err, &stop) {
		fmt.Println("stopped:", stop.Reason, "root bytes:", tree.RootNode().EndByte())
	}
	if tree != nil {
		tree.Release() // release even when an error comes with the tree
	}

	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		panic("go registry entry not found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	t2, err := entry.ParseContext(ctx, big) // ctx must be non-nil
	fmt.Println("context:", t2 != nil, err)
	if t2 != nil {
		t2.Release()
	}

	// Output:
	// stopped: iteration_limit root bytes: 0
	// context: false context deadline exceeded
}
