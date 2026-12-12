package engine_test

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestDiffChangedRangesIndependentJSONArrayNoHeaders checks that
// DiffChangedRanges on two independent, unedited JSON parses compares
// core records without interning a public Node for every node of both
// trees. The differing element keeps its byte length and changes symbol
// ("22" against `""` at element 500), so the only reported range is
// that element.
func TestDiffChangedRangesIndependentJSONArrayNoHeaders(t *testing.T) {
	lang := grammars.JsonLanguage()
	parser := gts.NewParser(lang)
	makeSrc := func(diff string) string {
		var b strings.Builder
		b.WriteByte('[')
		for i := 0; i < 1000; i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			if i == 500 {
				b.WriteString(diff)
			} else {
				b.WriteByte('1')
			}
		}
		b.WriteByte(']')
		return b.String()
	}
	oldSrc := makeSrc("22")
	newSrc := makeSrc(`""`)
	wantStart := strings.Index(oldSrc, "22")
	if wantStart < 0 {
		t.Fatalf("setup: differing element not found in %q", oldSrc[:40])
	}

	oldTree, err := parser.Parse([]byte(oldSrc))
	if err != nil {
		t.Fatalf("old parse: %v", err)
	}
	defer oldTree.Release()
	newTree, err := parser.Parse([]byte(newSrc))
	if err != nil {
		t.Fatalf("new parse: %v", err)
	}
	defer newTree.Release()
	if oldTree.RootNode().HasError() || newTree.RootNode().HasError() {
		t.Fatalf("setup: unexpected error tree: old=%v new=%v",
			oldTree.RootNode().SExpr(lang), newTree.RootNode().SExpr(lang))
	}
	oldHeaders, ok := CcoreTestViewHeaders(oldTree)
	if !ok {
		t.Fatal("setup: old tree is not a core view")
	}
	newHeaders, ok := CcoreTestViewHeaders(newTree)
	if !ok {
		t.Fatal("setup: new tree is not a core view")
	}
	if oldHeaders != 1 || newHeaders != 1 {
		t.Fatalf("setup: header counts = %d, %d; want 1, 1", oldHeaders, newHeaders)
	}

	ranges := gts.DiffChangedRanges(oldTree, newTree)
	if len(ranges) != 1 {
		t.Fatalf("DiffChangedRanges = %+v, want exactly one range", ranges)
	}
	wantEnd := wantStart + 2
	if ranges[0].StartByte != uint32(wantStart) || ranges[0].EndByte != uint32(wantEnd) ||
		ranges[0].StartPoint.Column != uint32(wantStart) || ranges[0].EndPoint.Column != uint32(wantEnd) {
		t.Fatalf("range = %+v, want [%d,%d) columns %d..%d", ranges[0], wantStart, wantEnd, wantStart, wantEnd)
	}
	if got, ok := CcoreTestViewHeaders(oldTree); !ok || got != 1 {
		t.Fatalf("old tree headers after DiffChangedRanges = %d, %t; want 1, true", got, ok)
	}
	if got, ok := CcoreTestViewHeaders(newTree); !ok || got != 1 {
		t.Fatalf("new tree headers after DiffChangedRanges = %d, %t; want 1, true", got, ok)
	}
}
