//lint:file-ignore SA1019 the test needs the deprecated gotreesitter.NewTree wrapper to reach the overlay route of Tree.Edit

package engine_test

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// The overlay (treeEditOverlay) padding rule pins C/subtree.c:793-796:
// a child whose padded start equals the edit's old end is only reached
// when it is the parent's first child (or its total size including
// padding is zero), while a padded start before the old end is always
// reached regardless of where the edit starts. These tests exercise that
// rule through the borrowed-NewTree Tree.Edit route, which calls
// applyOverlayEdit with includePadding=true; Node.Edit (includePadding=
// false) would never consult the predicate.

func overlayPaddingPointAt(src []byte, off int) gts.Point {
	p := gts.Point{}
	for i := 0; i < off && i < len(src); i++ {
		if src[i] == '\n' {
			p.Row++
			p.Column = 0
		} else {
			p.Column++
		}
	}
	return p
}

func overlayPaddingEdit(src []byte, start, oldEnd int, repl string) (gts.InputEdit, []byte) {
	newSrc := make([]byte, 0, len(src)-(oldEnd-start)+len(repl))
	newSrc = append(newSrc, src[:start]...)
	newSrc = append(newSrc, repl...)
	newSrc = append(newSrc, src[oldEnd:]...)
	newEnd := start + len(repl)
	return gts.InputEdit{
		StartByte:   uint32(start),
		OldEndByte:  uint32(oldEnd),
		NewEndByte:  uint32(newEnd),
		StartPoint:  overlayPaddingPointAt(src, start),
		OldEndPoint: overlayPaddingPointAt(src, oldEnd),
		NewEndPoint: overlayPaddingPointAt(newSrc, newEnd),
	}, newSrc
}

// overlayPaddingSetup parses src and wraps its root with NewTree, returning
// the parsed tree, the wrapping tree, and the pre-edit root. The caller
// defers Release on both trees (overlay first, by defer order).
func overlayPaddingSetup(t *testing.T, lang *gts.Language, src []byte) (*gts.Tree, *gts.Tree, *gts.Node) {
	t.Helper()
	tree, err := gts.NewParser(lang).Parse(src)
	if err != nil || tree == nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	root := tree.RootNode()
	if root == nil || root.HasError() {
		tree.Release()
		t.Fatalf("setup: parse of %q has a nil/error root", src)
	}
	return tree, gts.NewTree(root, src, lang), root
}

func overlayPaddingFindTwo(t *testing.T, root *gts.Node, lang *gts.Language, src []byte) *gts.Node {
	t.Helper()
	var found *gts.Node
	var walk func(n *gts.Node)
	walk = func(n *gts.Node) {
		if n == nil || found != nil {
			return
		}
		if n.StartByte() == 6 && n.Type(lang) == "number" && n.Text(src) == "2" {
			found = n
			return
		}
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(root)
	if found == nil {
		t.Fatalf("setup: no number node \"2\" at byte 6 in %q", src)
	}
	return found
}

func TestTreeEditOverlayPaddingHasChanges(t *testing.T) {
	lang := grammars.JsonLanguage()
	if lang == nil {
		t.Fatal("JsonLanguage() returned nil")
	}
	src := []byte("[1,   2,  3]")
	const padStart = 3 // first padding byte before "2" (after the ",")
	const tokStart = 6 // first byte of "2"
	if src[padStart-1] != ',' || src[tokStart] != '2' {
		t.Fatalf("setup: padStart/tokStart do not bracket the padding before \"2\" in %q", src)
	}
	for i := padStart; i < tokStart; i++ {
		if src[i] != ' ' {
			t.Fatalf("setup: byte %d of supposed padding is %q, want space in %q", i, src[i], src)
		}
	}
	cases := []struct {
		name   string
		start  int
		oldEnd int
		repl   string
		want   bool
	}{
		{name: "starts_in_prev_token_ends_in_padding_same_length", start: padStart - 1, oldEnd: padStart + 1, repl: ",\t", want: true},
		{name: "starts_in_prev_token_ends_in_padding_growing", start: padStart - 1, oldEnd: padStart + 1, repl: ",\t\t", want: true},
		{name: "starts_in_prev_token_ends_in_padding_shrinking", start: padStart - 1, oldEnd: padStart + 1, repl: ",", want: true},
		{name: "inside_padding", start: padStart, oldEnd: padStart + 2, repl: "\t ", want: true},
		{name: "padding_replaced_by_tabs", start: padStart, oldEnd: tokStart, repl: "\t\t\t", want: true},
		{name: "pure_insertion_at_padding_start", start: padStart, oldEnd: padStart, repl: " ", want: false},
		{name: "pure_insertion_at_token_start", start: tokStart, oldEnd: tokStart, repl: " ", want: true},
		{name: "deletion_of_whole_padding", start: padStart, oldEnd: tokStart, repl: "", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			edit, newSrc := overlayPaddingEdit(src, tc.start, tc.oldEnd, tc.repl)
			gt, overlayTree, root := overlayPaddingSetup(t, lang, src)
			defer gt.Release()
			defer overlayTree.Release()
			target := overlayPaddingFindTwo(t, root, lang, src)
			if target.HasChanges() {
				t.Fatalf("setup: \"2\" node already HasChanges before the edit")
			}
			overlayTree.Edit(edit)
			if got := target.HasChanges(); got != tc.want {
				t.Errorf("edit [%d,%d)->%q newSrc=%q: \"2\" HasChanges=%t, want %t", tc.start, tc.oldEnd, tc.repl, newSrc, got, tc.want)
			}
		})
	}
}

func TestTreeEditOverlayPaddingFirstChildHasChanges(t *testing.T) {
	lang := grammars.JsonLanguage()
	if lang == nil {
		t.Fatal("JsonLanguage() returned nil")
	}
	src := []byte("  [1, 2]")
	if src[0] != ' ' || src[1] != ' ' || src[2] != '[' {
		t.Fatalf("setup: %q does not start with two spaces then '['", src)
	}
	edit, newSrc := overlayPaddingEdit(src, 0, 0, " ")
	gt, overlayTree, root := overlayPaddingSetup(t, lang, src)
	defer gt.Release()
	defer overlayTree.Release()
	rootFirst := root.Child(0)
	if rootFirst == nil || rootFirst.Type(lang) != "array" {
		t.Fatalf("setup: root's first child is %v, want the array node in %q", rootFirst, src)
	}
	firstFirst := rootFirst.Child(0)
	if firstFirst == nil || firstFirst.Text(src) != "[" {
		t.Fatalf("setup: array's first child is %v, want \"[\" in %q", firstFirst, src)
	}
	if rootFirst.HasChanges() || firstFirst.HasChanges() {
		t.Fatalf("setup: first-child nodes already HasChanges before the edit")
	}
	overlayTree.Edit(edit)
	if !rootFirst.HasChanges() {
		t.Errorf("pure insertion at byte 0 newSrc=%q: root's first child HasChanges=false, want true", newSrc)
	}
	if !firstFirst.HasChanges() {
		t.Errorf("pure insertion at byte 0 newSrc=%q: first child's first child HasChanges=false, want true", newSrc)
	}
}
