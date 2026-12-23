package ccore_test

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// TestScannerStateLost: a scanner that cannot save all of its state does not stop the parse.
// The tree says so, and so do its copy and a tree that a reparse makes from it, even when the
// reparse does not call the scanner there. Vue's scanner saves a tag name of 255 bytes whole,
// and three of them fit into its 1,024 bytes.
func TestScannerStateLost(t *testing.T) {
	p, err := bind.New(grammars.DetectLanguageByName("vue").Language())
	if err != nil {
		t.Fatal(err)
	}
	tag := "wc-" + strings.Repeat("a", 252)
	nested := func(n int) string {
		return "<div>" + strings.Repeat("<"+tag+">", n) + "x" + strings.Repeat("</"+tag+">", n) + "</div>\n"
	}
	check := func(what string, tree *ccore.Tree, want bool) {
		t.Helper()
		if got := tree.ScannerStateLost(); got != want {
			t.Errorf("%s: ScannerStateLost() = %t, want %t", what, got, want)
		}
	}
	parse := func(what, src string, old *ccore.Tree, want bool) *ccore.Tree {
		t.Helper()
		tree, stop := p.ParseWith([]byte(src), old)
		if tree == nil || stop != "" {
			t.Fatalf("%s: the parse stopped: %q", what, stop)
		}
		check(what, tree, want)
		return tree
	}

	parse("three open tags", nested(3), nil, false).Release()

	before := nested(4) + "<p>y</p>\n"
	old := parse("four open tags", before, nil, true)
	copied := old.Copy()
	check("the copy", copied, true)
	at := uint32(strings.Index(before, "y"))
	copied.Edit(ccore.Edit{
		StartByte: at, OldEndByte: at, NewEndByte: at + 1,
		StartRow: 1, StartCol: 3, OldEndRow: 1, OldEndCol: 3, NewEndRow: 1, NewEndCol: 4,
	})
	reparsed := parse("the reparse after an edit behind the tags", before[:at]+"z"+before[at:], copied, true)

	parse("three open tags with the same parser", nested(3), nil, false).Release()
	reparsed.Release()
	copied.Release()
	old.Release()
}
