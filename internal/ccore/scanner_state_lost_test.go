package ccore_test

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// TestScannerStateLost: a scanner that cannot save all of its state does not stop the parse.
// But no local reparse starts from the tree, and none makes such a tree: the parser does not
// claim that the new tree is the one of a parse without an old tree. Vue's scanner saves a tag
// name of 255 bytes whole, and three of them fit into its 1,024 bytes.
func TestScannerStateLost(t *testing.T) {
	p, err := bind.New(grammars.DetectLanguageByName("vue").Language())
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocal(true)
	tag := "wc-" + strings.Repeat("a", 252)
	nested := func(n int) string {
		return "<div>" + strings.Repeat("<"+tag+">", n) + "x" + strings.Repeat("</"+tag+">", n) + "</div>\n"
	}
	parse := func(what, src string, old *ccore.Tree, notes, exact bool) *ccore.Tree {
		t.Helper()
		tree, stop := p.ParseWith([]byte(src), old)
		if tree == nil || stop != "" {
			t.Fatalf("%s: the parse stopped: %q", what, stop)
		}
		if got := ccore.HasNotes(tree); got != notes {
			t.Errorf("%s: the tree has notes: %t, want %t", what, got, notes)
		}
		if got := p.Exact(); got != exact {
			t.Errorf("%s: Exact() = %t, want %t", what, got, exact)
		}
		return tree
	}
	edit := func(tree *ccore.Tree, src, before, with string) string {
		at := uint32(strings.Index(src, before))
		row, col := uint32(strings.Count(src[:at], "\n")), at-uint32(strings.LastIndex(src[:at], "\n")+1)
		n := uint32(len(with))
		tree.Edit(ccore.Edit{
			StartByte: at, OldEndByte: at, NewEndByte: at + n,
			StartRow: row, StartCol: col, OldEndRow: row, OldEndCol: col, NewEndRow: row, NewEndCol: col + n,
		})
		return src[:at] + with + src[at:]
	}

	src := nested(3) + "<p>y</p>\n"
	three := parse("three open tags", src, nil, true, true)
	next := edit(three, src, "y", "z")
	parse("an edit behind three tags", next, three, true, true).Release()

	src = nested(4) + "<p>y</p>\n"
	four := parse("four open tags", src, nil, false, true)
	copied := four.Copy()
	next = edit(copied, src, "y", "z")
	parse("an edit behind four tags", next, copied, false, false).Release()

	src = strings.Replace(nested(3), "x", "<b>x</b>", 1)
	small := parse("three open tags and a small one", src, nil, true, true)
	next = edit(small, src, "b>x", tag[:254]) // a new name for the small one
	next = edit(small, next, "b></", tag[:254])
	parse("an edit that makes a fourth tag", next, small, false, false).Release()

	small.Release()
	copied.Release()
	four.Release()
	three.Release()
}

// TestScannerStateLostWithoutToken: templ's scanner notes in a scan that finds no token that it
// has seen an "@". That note is never saved, so no local reparse starts from the tree although
// its text has not a single token of the scanner.
func TestScannerStateLostWithoutToken(t *testing.T) {
	p, err := bind.New(grammars.DetectLanguageByName("templ").Language())
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocal(true)
	for _, tc := range []struct {
		body string
		want bool
	}{{"<p>text</p>", true}, {"<p>@b(c)</p>", false}, {"<p></p>", true}} {
		tree, stop := p.ParseWith([]byte("package p\n\ntempl a() {\n\t"+tc.body+"\n}\n"), nil)
		if tree == nil || stop != "" {
			t.Fatalf("%s: the parse stopped: %q", tc.body, stop)
		}
		if got := ccore.HasNotes(tree); got != tc.want {
			t.Errorf("%s: the tree has notes: %t, want %t", tc.body, got, tc.want)
		}
		tree.Release()
	}
}
