//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestGoConstGroupLockedCParity(t *testing.T) {
	lang, oracle := ccoreLanguages(t, "go")
	parser := gts.NewParser(lang)
	parser.SetTimeoutMicros(5_000_000)
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(oracle); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, before, after string }{
		{"single", "const ( F = 1; )", "const ( F = 1 )"},
		{"multiple", "const ( G = 1; H = 2; )", "const ( G = 1; H = 2 )"},
		{"implicit_value", "const ( I int = 1; J; )", "const ( I int = 1; J )"},
		{"empty", "const ( )", "const ( F = 1 )"},
		{"multiline", "const (\n\tA = iota\n\tB\n)", "const (\n\tA = iota\n\tB)"},
		{"local", "func f() { const ( K = 3; ) }", "func f() { const ( K = 3 ) }"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := []byte("package main\n\n" + tc.before + "\n")
			after := []byte("package main\n\n" + tc.after + "\n")
			initial, err := parser.Parse(before)
			if err != nil {
				t.Fatal(err)
			}
			defer initial.Release()
			cInitial := compactT3ParseC(t, oracle, before)
			defer cInitial.Close()
			assertLockedCTreeExact(t, "before", initial, lang, cInitial)

			fresh, err := parser.Parse(after)
			if err != nil {
				t.Fatal(err)
			}
			defer fresh.Release()
			cFresh := compactT3ParseC(t, oracle, after)
			defer cFresh.Close()
			assertLockedCTreeExact(t, "fresh", fresh, lang, cFresh)

			edit := ccoreDiffEdit(before, after)
			initial.Edit(b7GoEdit(edit))
			cInitial.Edit(ccoreSitterEdit(edit))
			next, err := parser.ParseIncremental(after, initial)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Release()
			cNext := cp.Parse(after, cInitial)
			if cNext == nil {
				t.Fatal("locked C incremental parse returned no tree")
			}
			defer cNext.Close()
			assertLockedCTreeExact(t, "incremental", next, lang, cNext)
		})
	}

	// Sources that end without a newline, and empty input, compared fresh
	// with locked C.
	for _, tc := range []struct{ name, src string }{
		{"no_final_newline_single", "package main\n\nconst ( F = 1 )"},
		{"no_final_newline_multiple", "package main\n\nconst ( G = 1; H = 2 )"},
		{"empty_input", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			tree, err := parser.Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			cTree := compactT3ParseC(t, oracle, src)
			defer cTree.Close()
			// The raw parsers report a missing terminator at EOF without a
			// newline; Go must match C exactly, errors included.
			assertLockedCTreeExactWithErrors(t, tc.name, tree, lang, cTree)
		})
	}

	t.Run("missing_inner_separator", func(t *testing.T) {
		src := []byte("package main\n\nconst ( G = 1 H = 2 )\n")
		tree, err := parser.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		cTree := compactT3ParseC(t, oracle, src)
		defer cTree.Close()
		if !cTree.RootNode().HasError() {
			t.Fatal("locked C accepted adjacent specs without a separator")
		}
		assertLockedCTreeExactWithErrors(t, "missing inner separator", tree, lang, cTree)
	})
}
