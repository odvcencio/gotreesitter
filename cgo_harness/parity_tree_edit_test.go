//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Hidden nodes stand before a visible one in the samples of vhdl, markdown_inline and
// haskell. The scanners of haskell and python ask for the column.
var treeEditLanguages = []string{"json", "javascript", "typescript", "python", "bash", "haskell", "markdown_inline", "vhdl"}

// TestParityTreeEdit makes the same edits in a tree of Go and in one of C, without a new
// parse, and compares every node: its place, its number of children and whether it has
// changes. C/tree.c:97 ts_tree_edit takes any edit whose ends do not come before its start,
// also one that reaches past the end of the text or starts there.
func TestParityTreeEdit(t *testing.T) {
	// A tree for local reparses marks more nodes than C on a line whose columns moved.
	for _, exact := range []bool{true, false} {
		for _, name := range treeEditLanguages {
			t.Run(fmt.Sprintf("%s/whole_text=%t", name, exact), func(t *testing.T) {
				defer bind.WholeText(bind.WholeText(exact))
				compareTreeEdits(t, name, exact)
			})
		}
	}
}

func compareTreeEdits(t *testing.T, name string, exact bool) {
	cLang, err := ParityCLanguage(name)
	if err != nil {
		t.Fatal(err)
	}
	lang := grammars.DetectLanguageByName(name).Language()
	sample := []byte(grammars.ParseSmokeSample(name))
	random := rand.New(rand.NewSource(1))
	for range 2000 {
		goParser, cParser := gotreesitter.NewParser(lang), sitter.NewParser()
		if err := cParser.SetLanguage(cLang); err != nil {
			t.Fatal(err)
		}
		if random.Intn(3) == 0 { // parse a part of the text only
			from := random.Intn(len(sample))
			to := from + 1 + random.Intn(len(sample)-from)
			a, b := editPoint(sample, from), editPoint(sample, to)
			goParser.SetIncludedRanges([]gotreesitter.Range{{StartByte: uint32(from), EndByte: uint32(to), StartPoint: a, EndPoint: b}})
			if err := cParser.SetIncludedRanges([]sitter.Range{{StartByte: uint(from), EndByte: uint(to), StartPoint: editPointOfC(a), EndPoint: editPointOfC(b)}}); err != nil {
				t.Fatal(err)
			}
		}
		goTree, err := goParser.Parse(sample)
		if err != nil {
			t.Fatal(err)
		}
		cTree := cParser.Parse(sample, nil)
		cParser.Close()

		text, edits := slices.Clone(sample), ""
		for range 1 + random.Intn(3) {
			start := random.Intn(len(text) + 4)
			if random.Intn(2) == 0 { // at the start or the end of a node
				node := goTree.RootNode()
				for node.ChildCount() > 0 && random.Intn(6) > 0 {
					node = node.Child(random.Intn(node.ChildCount()))
				}
				start = int([]uint32{node.StartByte(), node.EndByte()}[random.Intn(2)])
			}
			oldEnd := start + random.Intn(5)*random.Intn(2)
			written := []byte("a\nb ")[:random.Intn(5)]
			next := slices.Concat(text[:min(start, len(text))], written, text[min(oldEnd, len(text)):])
			a, b, c := editPoint(text, start), editPoint(text, oldEnd), editPoint(next, start+len(written))
			goTree.Edit(gotreesitter.InputEdit{StartByte: uint32(start), OldEndByte: uint32(oldEnd), NewEndByte: uint32(start + len(written)), StartPoint: a, OldEndPoint: b, NewEndPoint: c})
			cTree.Edit(&sitter.InputEdit{StartByte: uint(start), OldEndByte: uint(oldEnd), NewEndByte: uint(start + len(written)), StartPosition: editPointOfC(a), OldEndPosition: editPointOfC(b), NewEndPosition: editPointOfC(c)})
			edits += fmt.Sprintf(" %d-%d->%d", start, oldEnd, start+len(written))
			text = next
			if d := differentAfterEdit(goTree.RootNode(), cTree.RootNode(), exact); d != "" {
				t.Fatalf("%d bytes, included ranges %v, edits%s: %s", len(sample), goParser.IncludedRanges(), edits, d)
			}
		}
		releaseGoTree(goTree)
		cTree.Close()
	}
}

// differentAfterEdit describes the first node of two trees that is not the same. Unless
// exact is set, the first tree may have changes in more nodes.
func differentAfterEdit(n *gotreesitter.Node, c *sitter.Node, exact bool) string {
	r := c.Range()
	want := gotreesitter.Range{StartByte: uint32(r.StartByte), EndByte: uint32(r.EndByte),
		StartPoint: gotreesitter.Point{Row: uint32(r.StartPoint.Row), Column: uint32(r.StartPoint.Column)},
		EndPoint:   gotreesitter.Point{Row: uint32(r.EndPoint.Row), Column: uint32(r.EndPoint.Column)}}
	if n.Range() != want || n.ChildCount() != int(c.ChildCount()) || n.HasChanges() != c.HasChanges() && (exact || c.HasChanges()) {
		return fmt.Sprintf("%s: got %v, %d children, changes %t, want %v, %d, %t", c.Kind(),
			n.Range(), n.ChildCount(), n.HasChanges(), want, c.ChildCount(), c.HasChanges())
	}
	for i := range n.ChildCount() {
		if d := differentAfterEdit(n.Child(i), c.Child(uint(i)), exact); d != "" {
			return d
		}
	}
	return ""
}

// editPoint is the row and column of a place in the text. The last line goes on after the end.
func editPoint(text []byte, offset int) (p gotreesitter.Point) {
	for i := range offset {
		if p.Column++; i < len(text) && text[i] == '\n' {
			p.Row, p.Column = p.Row+1, 0
		}
	}
	return p
}

func editPointOfC(p gotreesitter.Point) sitter.Point {
	return sitter.Point{Row: uint(p.Row), Column: uint(p.Column)}
}
