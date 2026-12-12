package parse_test

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestDiffChangedRangesIndependentJSONParses checks DiffChangedRanges on two
// fresh parses of equal-length sources that differ in one token's structure
// (a number at [4,6) becomes a string). The trees share no edit history, so
// the core comparator's trust in clean, equal-size ancestors (the
// ts_tree_get_changed_ranges contract, C/tree.c:114) must not hide the leaf
// change. The edited-and-reparsed control keeps that core route and must
// report the same range.
func TestDiffChangedRangesIndependentJSONParses(t *testing.T) {
	lang := grammars.JsonLanguage()
	parser := gts.NewParser(lang)
	oldSrc := []byte(`[1, 22, 3]`)
	newSrc := []byte(`[1, "", 3]`)

	requireOneRange46 := func(t *testing.T, label string, ranges []gts.Range) {
		t.Helper()
		if len(ranges) != 1 || ranges[0].StartByte != 4 || ranges[0].EndByte != 6 {
			t.Fatalf("%s: got %+v, want exactly one range [4,6)", label, ranges)
		}
		if ranges[0].StartPoint.Column != 4 || ranges[0].EndPoint.Column != 6 {
			t.Fatalf("%s: got %+v, want points columns 4..6", label, ranges[0])
		}
	}

	t.Run("independent fresh parses", func(t *testing.T) {
		oldTree, err := parser.Parse(oldSrc)
		if err != nil {
			t.Fatalf("old parse: %v", err)
		}
		defer oldTree.Release()
		newTree, err := parser.Parse(newSrc)
		if err != nil {
			t.Fatalf("new parse: %v", err)
		}
		defer newTree.Release()
		if oldTree.RootNode().HasError() || newTree.RootNode().HasError() {
			t.Fatalf("setup: unexpected error tree: old=%v new=%v",
				oldTree.RootNode().SExpr(lang), newTree.RootNode().SExpr(lang))
		}
		requireOneRange46(t, "independent parses", gts.DiffChangedRanges(oldTree, newTree))
	})

	t.Run("edited and reparsed control", func(t *testing.T) {
		oldTree, err := parser.Parse(oldSrc)
		if err != nil {
			t.Fatalf("old parse: %v", err)
		}
		defer oldTree.Release()
		oldTree.Edit(gts.InputEdit{
			StartByte:   4,
			OldEndByte:  6,
			NewEndByte:  6,
			StartPoint:  pointAtOffset(oldSrc, 4),
			OldEndPoint: pointAtOffset(oldSrc, 6),
			NewEndPoint: pointAtOffset(newSrc, 6),
		})
		newTree, err := parser.ParseIncremental(newSrc, oldTree)
		if err != nil {
			t.Fatalf("incremental parse: %v", err)
		}
		defer newTree.Release()
		if oldTree.RootNode().HasError() || newTree.RootNode().HasError() {
			t.Fatalf("setup: unexpected error tree: old=%v new=%v",
				oldTree.RootNode().SExpr(lang), newTree.RootNode().SExpr(lang))
		}
		requireOneRange46(t, "edited and reparsed", gts.DiffChangedRanges(oldTree, newTree))
	})
}
