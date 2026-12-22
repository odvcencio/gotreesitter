package grammars

import (
	"testing"

	ts "github.com/odvcencio/gotreesitter"
)

// A reuse parse that ends in trailing-EOF recovery leaves its ERROR wrappers
// beside the root. The root must report them; a clean, childless root hides
// the error from the incremental fallback, and the published tree differs from
// a fresh parse of the same bytes.
func TestCppIncrementalErrorExtrasKeepRootError(t *testing.T) {
	lang := CppLanguage()
	cases := []struct {
		old, new string
		at       uint32
	}{
		{"l((l", "l()l", 2},
		{"<&&", "<&{", 2},
		{")&", "a&", 0},
		{"(x((", "lx((", 0},
		{";&;", ";&&", 2},
		{"{a<", "{}<", 1},
	}
	parse := func(src []byte, old *ts.Tree) *ts.Tree {
		t.Helper()
		parser := ts.NewParser(lang)
		parser.SetTimeoutMicros(2_000_000)
		var tree *ts.Tree
		var err error
		if old != nil {
			tree, err = parser.ParseIncremental(src, old)
		} else {
			tree, err = parser.Parse(src)
		}
		if err != nil {
			t.Fatalf("parse %q: %v", src, err)
		}
		return tree
	}
	for _, tc := range cases {
		oldTree := parse([]byte(tc.old), nil)
		oldTree.Edit(ts.InputEdit{
			StartByte: tc.at, OldEndByte: tc.at + 1, NewEndByte: tc.at + 1,
			StartPoint: ts.Point{Column: tc.at}, OldEndPoint: ts.Point{Column: tc.at + 1}, NewEndPoint: ts.Point{Column: tc.at + 1},
		})
		inc := parse([]byte(tc.new), oldTree).RootNode()
		fresh := parse([]byte(tc.new), nil).RootNode()
		if got, want := inc.SExpr(lang), fresh.SExpr(lang); got != want || inc.HasError() != fresh.HasError() {
			t.Errorf("%q -> %q:\n incremental: %s has_error=%v\n fresh:       %s has_error=%v",
				tc.old, tc.new, got, inc.HasError(), want, fresh.HasError())
		}
	}
}
