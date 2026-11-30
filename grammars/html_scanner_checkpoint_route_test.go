//go:build !grammar_subset

package grammars

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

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
	for _, lang := range []*gts.Language{SvelteLanguage(), VueLanguage()} {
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
			legacy := gts.NewParser(lang)
			legacy.SetAdmissionCandidateRoute(false)
			want, err := legacy.Parse(expanded)
			wantDigest := digest(want, err, len(expanded))
			defer want.Release()

			parser := gts.NewParser(lang)
			_, freshBefore, _ := bind.RouteCounters()
			base, err := parser.Parse(baseSource)
			digest(base, err, len(baseSource))
			defer base.Release()
			_, freshAfter, _ := bind.RouteCounters()
			if freshAfter != freshBefore+1 {
				t.Fatal("the certified route did not serve the complete checkpoint control")
			}

			before, freshBefore, incrBefore := bind.RouteCounters()
			fresh, err := parser.Parse(expanded)
			if got := digest(fresh, err, len(expanded)); got != wantDigest {
				t.Fatal("fresh fallback tree differs from legacy")
			}
			defer fresh.Release()
			after, freshAfter, incrAfter := bind.RouteCounters()
			if after["scanner_checkpoint_incomplete"] <= before["scanner_checkpoint_incomplete"] || freshAfter != freshBefore || incrAfter != incrBefore {
				t.Fatal("the certified route did not decline the incomplete fresh checkpoint")
			}

			base.Edit(edit)
			incr, err := parser.ParseIncremental(expanded, base)
			if got := digest(incr, err, len(expanded)); got != wantDigest {
				t.Fatal("incremental fallback tree differs from fresh legacy")
			}
			if incr != base {
				defer incr.Release()
			}
			incrDeclines, freshAfterEdit, incrAfterEdit := bind.RouteCounters()
			if incrDeclines["scanner_checkpoint_incomplete"] <= after["scanner_checkpoint_incomplete"] || freshAfterEdit != freshAfter || incrAfterEdit != incrAfter {
				t.Fatal("the certified route did not decline the incomplete edited checkpoint")
			}
		})
	}
}
