package parse_test

import (
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestIncrementalScannerState tries small edits at every place of a text, for the two scanners
// that need state in a text without an error that C's scanners never save. templ's notes that it
// has seen an "@", and Agda's keeps the second of two tokens that it has found at once. A parse
// does not call the scanner for what it takes from the old tree, so it would go on without them.
// The parser gives such a reparse up and parses the text again; the numbers of the tree tell of both.
func TestIncrementalScannerState(t *testing.T) {
	for _, tc := range []struct{ language, source string }{
		{"templ", "package p\n\ntempl a(b string) {\n\t<p>\n\t\t@c(b)\n\t</p>\n\t@d.e(b, \"f\")\n\tg (h).\n}\n"},
		{"agda", "module a where\n\nrecord B : c where\n  field\n    d : e\n    f : g\n\nh i -> j\nh = k\n"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			source := []byte(tc.source)
			lang := grammars.DetectLanguageByName(tc.language).Language()
			parser := gotreesitter.NewParser(lang)
			parse := func(source []byte, old *gotreesitter.Tree) *gotreesitter.Tree {
				t.Helper()
				tree, err := parser.ParseIncremental(source, old)
				if err != nil {
					t.Fatal(err)
				}
				return tree
			}
			old := parse(source, nil)
			if old.RootNode().HasError() {
				t.Fatalf("the text has an error: %s", old.RootNode().SExpr(lang))
			}
			compared, different, twice := 0, 0, 0
			try := func(at, to int, text string) {
				next := slices.Concat(source[:at], []byte(text), source[to:])
				edited := old.Copy()
				defer edited.Release()
				edited.Edit(gotreesitter.InputEdit{
					StartByte: uint32(at), OldEndByte: uint32(to), NewEndByte: uint32(at + len(text)),
					StartPoint: pointAtOffset(source, at), OldEndPoint: pointAtOffset(source, to), NewEndPoint: pointAtOffset(next, at+len(text)),
				})
				tree, fresh := parse(next, edited), parse(next, nil)
				defer tree.Release()
				defer fresh.Release()
				if tree.RootNode().HasError() {
					return // then the tree is the one that C makes from the old tree
				}
				compared++
				if got, all := tree.ParseRuntime().TokensConsumed, fresh.ParseRuntime().TokensConsumed; got > all {
					twice++
				} else if got == all {
					t.Errorf("%q in place of %q at byte %d: %d tokens, as many as a fresh parse alone", text, source[at:to], at, got)
				}
				if d := incrGateFirstDivergence(lang, fresh.RootNode(), tree.RootNode(), nil); d != nil {
					if different++; different <= 3 {
						t.Errorf("%q with %q in place of %q at byte %d: a fresh parse gives another tree: %+v", tc.source, text, source[at:to], at, *d)
					}
				}
			}
			for at := range source {
				try(at, at+1, "")
				for _, text := range []string{"x", " ", "\n", "(", ")", ".", "@", "-", "\"", "<"} {
					try(at, at, text)
				}
			}
			if compared < 100 {
				t.Errorf("compared %d trees without an error, want at least 100", compared)
			}
			if twice == 0 {
				t.Error("no reparse was given up")
			}
			t.Logf("compared %d trees without an error, %d different, %d parsed twice", compared, different, twice)
		})
	}
}
