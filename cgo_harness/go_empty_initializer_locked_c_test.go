//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestGoEmptyInitializersLockedCParity(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{"if", "if y := x; x", "if ; x"},
		{"switch", "switch", "switch ;"},
		{"expression", "switch x", "switch ; x"},
		{"type", "switch v.(type)", "switch ; v.(type)"},
		{"alias", "switch x = true; y := v.(type)", "switch ; y := v.(type)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prefix = "package main\n\nfunc f(x bool, v interface{}) {\n\t"
			const suffix = " {\n\t}\n}\n"
			checkGoStatementEdit(t, []byte(prefix+tc.before+suffix), []byte(prefix+tc.after+suffix))
		})
	}
}

func checkGoStatementEdit(t *testing.T, before, after []byte) {
	t.Helper()
	lang, oracle := ccoreLanguages(t, "go")
	parser := gts.NewParser(lang)
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(oracle); err != nil {
		t.Fatal(err)
	}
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
}
