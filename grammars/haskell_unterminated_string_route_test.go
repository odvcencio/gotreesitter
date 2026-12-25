package grammars_test

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// The Haskell scanner saves nothing when its state does not fit into the 1,024 bytes that C
// gives it (C scanner.c:3417-3432). C goes on without the state and returns a tree with an
// error, and so does the core. When the text is valid again, the core goes on from the last
// valid tree, whose states were all saved. If no tree before was valid, it reads the whole
// text again.
func TestHaskellLayoutAboveScannerStateLimit(t *testing.T) {
	lang := grammars.HaskellLanguage()
	source := func(levels int, tail string) []byte {
		return []byte("module M where\nf = " + strings.Repeat("let { x = ", levels) + "1" + strings.Repeat(" } in x", levels) + tail)
	}
	check := func(tree *gotreesitter.Tree, err error, size int, wantError bool) {
		t.Helper()
		if err != nil || tree == nil {
			t.Fatalf("parse failed: %v", err)
		}
		root := tree.RootNode()
		if root.HasError() != wantError || root.StartByte() != 0 || root.EndByte() != uint32(size) {
			t.Fatalf("got hasError=%t span=%d..%d, want hasError=%t span=0..%d", root.HasError(), root.StartByte(), root.EndByte(), wantError, size)
		}
	}

	parser := gotreesitter.NewParser(lang)
	above := source(132, "")
	fresh, err := parser.Parse(above)
	check(fresh, err, len(above), true)
	fresh.Release()

	type step struct {
		name      string
		next      []byte
		wantError bool
		wantFresh int64
		wantReuse int64
	}
	for _, history := range []struct {
		text   []byte
		broken bool
		steps  []step
	}{
		{source(120, ""), false, []step{
			{"above the limit", above, true, 0, 1},
			{"back below it", source(120, ""), false, 0, 1},
			{"after that", source(120, " "), false, 0, 1},
		}},
		{above, true, []step{
			{"below the limit for the first time", source(120, ""), false, 1, 0},
			{"after the fresh parse", source(120, " "), false, 0, 1},
		}},
	} {
		text := history.text
		tree, err := parser.Parse(text)
		check(tree, err, len(text), history.broken)
		for _, step := range history.steps {
			_, freshBefore, reuseBefore := bind.RouteCounters()
			tree.Edit(spliceTestEdit(text, step.next))
			reparsed, err := parser.ParseIncremental(step.next, tree)
			check(reparsed, err, len(step.next), step.wantError)
			_, freshAfter, reuseAfter := bind.RouteCounters()
			if freshAfter-freshBefore != step.wantFresh || reuseAfter-reuseBefore != step.wantReuse {
				t.Errorf("%s: %d fresh parses and %d results of reuse, want %d and %d", step.name,
					freshAfter-freshBefore, reuseAfter-reuseBefore, step.wantFresh, step.wantReuse)
			}
			tree.Release()
			text, tree = step.next, reparsed
		}
		tree.Release()
	}
}
