//go:build !grammar_subset

package grammars

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// Four open tags with names of 255 bytes do not fit into the 1,024 bytes that C gives a
// scanner. The scanner then saves only the first three of them, and C goes on with those.
// The tree has no error, so a reparse has to give the tree of a fresh parse (rule D8).
func TestComponentScannerCheckpointFallsBackWhenIncomplete(t *testing.T) {
	name := "wc-" + strings.Repeat("a", 252)
	fourth := "wc-" + strings.Repeat("b", 252)
	open := "<div>" + strings.Repeat("<"+name+">", 3)
	close := strings.Repeat("</"+name+">", 3) + "</div>"
	const content = "body"
	baseSource := []byte(open + content + close)
	replacement := "<" + fourth + ">" + content + "</" + fourth + ">"
	expanded := []byte(open + replacement + close)
	start, oldEnd, newEnd := uint32(len(open)), uint32(len(open+content)), uint32(len(open+replacement))
	edit := gts.InputEdit{
		StartByte: start, OldEndByte: oldEnd, NewEndByte: newEnd,
		StartPoint: gts.Point{Column: start}, OldEndPoint: gts.Point{Column: oldEnd}, NewEndPoint: gts.Point{Column: newEnd},
	}
	for _, lang := range []*gts.Language{HtmlLanguage(), SvelteLanguage(), VueLanguage()} {
		t.Run(lang.Name, func(t *testing.T) {
			digest := func(tree *gts.Tree, err error, size int) string {
				t.Helper()
				if err != nil || tree == nil {
					t.Fatalf("parse failed: %v", err)
				}
				root := tree.RootNode()
				if root.HasError() || root.StartByte() != 0 || root.EndByte() != uint32(size) {
					t.Fatalf("want a clean tree covering %d bytes, got %s", size, root.SExpr(lang))
				}
				inspection, err := benchfixtures.InspectGoTree(root, lang)
				if err != nil {
					t.Fatal(err)
				}
				return inspection.SHA256
			}
			parser := gts.NewParser(lang)
			base, err := parser.Parse(baseSource)
			digest(base, err, len(baseSource))
			defer base.Release()
			fresh, err := parser.Parse(expanded)
			want := digest(fresh, err, len(expanded))
			fresh.Release()

			const reason = "scanner_checkpoint_incomplete"
			fallbacks := bind.IncrFallbacks()[reason]
			_, freshBefore, incrBefore := bind.RouteCounters()
			base.Edit(edit)
			incr, err := parser.ParseIncremental(expanded, base)
			if digest(incr, err, len(expanded)) != want {
				t.Fatal("the reparsed tree is not the fresh one")
			}
			incr.Release()
			_, freshAfter, incrAfter := bind.RouteCounters()
			if bind.IncrFallbacks()[reason] != fallbacks+1 || freshAfter != freshBefore+1 || incrAfter != incrBefore {
				t.Fatal("the reparse did not fall back to a fresh parse")
			}
		})
	}
}
