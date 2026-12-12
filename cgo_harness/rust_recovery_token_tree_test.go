//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"bytes"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestRustRecoveryPreservesTokenTreeErrors(t *testing.T) {
	// The locked grammar rejects metavariable expressions inside these token
	// trees. Compatibility must preserve its recovery, including error spans.
	for _, tc := range []struct {
		name   string
		source string
	}{
		{"count", "macro_rules! a { () => { (${count($foo, 0)},) }; }"},
		{"ignore_and_index", "macro_rules! a { () => { (${ignore($foo)} ${index(10)},) }; }"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := []byte(tc.source)
			runParityCaseRequired(t, parityCase{name: "rust", source: tc.source}, "fresh", source)
			lang := grammars.RustLanguage()
			parser := gotreesitter.NewParser(lang)
			tree, err := parser.Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if !root.HasError() || root.StartByte() != 0 || root.EndByte() != uint32(len(source)) {
				t.Fatalf("recovery root must report an error and cover the input: %s", root.SExpr(lang))
			}
			goOldHasError := root.HasError()
			next, err := parser.ParseIncremental(source, tree)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Release()
			if got, want := next.RootNode().SExpr(lang), root.SExpr(lang); got != want {
				t.Fatalf("no-edit recovery tree changed: got %s, want %s", got, want)
			}
			if allocations := testing.AllocsPerRun(5, func() {
				next, err := parser.ParseIncremental(source, tree)
				if err != nil {
					panic(err)
				}
				next.Release()
			}); allocations != 0 {
				t.Fatalf("no-edit recovery reparse allocated %g times", allocations)
			}
			// Editing a rejected metavariable expression: D8 error half.
			// The pre-edit tree has an error, so Go incremental must match
			// C incremental and Go fresh must match C fresh separately,
			// with C's old tree built from the same initial bytes and the
			// same edit applied (C/parser.c:2157).
			at := uint32(bytes.IndexByte(source, '0'))
			edited := bytes.Clone(source)
			edited[at] = '1'
			edit := gotreesitter.InputEdit{
				StartByte: at, OldEndByte: at + 1, NewEndByte: at + 1,
				StartPoint:  gotreesitter.Point{Column: at},
				OldEndPoint: gotreesitter.Point{Column: at + 1},
				NewEndPoint: gotreesitter.Point{Column: at + 1},
			}

			cLang, err := ParityCLanguage("rust")
			if err != nil {
				t.Fatalf("load C rust reference: %v", err)
			}
			cParser := sitter.NewParser()
			defer cParser.Close()
			if err := cParser.SetLanguage(cLang); err != nil {
				t.Fatalf("C SetLanguage: %v", err)
			}
			cOldTree := cParser.Parse(source, nil)
			if cOldTree == nil || cOldTree.RootNode() == nil {
				t.Fatal("C reference parser returned nil tree for pre-edit rust source")
			}
			defer cOldTree.Close()
			cOldHasError := cOldTree.RootNode().HasError()

			tree.Edit(edit)
			cOldTree.Edit(gradSitterEdit(edit))

			incremental, err := parser.ParseIncremental(edited, tree)
			if err != nil {
				t.Fatal(err)
			}
			defer incremental.Release()
			fresh, err := parser.Parse(edited)
			if err != nil {
				t.Fatal(err)
			}
			defer fresh.Release()
			cIncremental := cParser.Parse(edited, cOldTree)
			if cIncremental != nil {
				defer cIncremental.Close()
			}
			cFresh := cParser.Parse(edited, nil)
			if cFresh != nil {
				defer cFresh.Close()
			}

			inputs := parityD8Inputs{
				Witness:       "rust/recovery-token-tree/" + tc.name,
				OldHasError:   goOldHasError || cOldHasError,
				GoIncremental: parityD8RecordGo(incremental, lang),
				GoFresh:       parityD8RecordGo(fresh, lang),
				CIncremental:  parityD8RecordC(cIncremental),
				CFresh:        parityD8RecordC(cFresh),
			}
			if diffs := parityD8Differences(inputs); len(diffs) != 0 {
				t.Fatalf("edited recovery D8 divergence: %s", strings.Join(diffs, "\n  "))
			}
		})
	}
}
