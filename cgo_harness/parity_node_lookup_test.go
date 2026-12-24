//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"math/rand"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// The samples of the first four languages have a hidden node that begins with an empty one or
// ends with one. C goes into the hidden node, so an empty range there finds another node than
// a search through the visible children does. The next three have an empty child behind another
// child, or a node that ends with a hidden one. There some of C's own lookups miss a child: see
// internal/engine/node_lookups.go.
var descendantLookupLanguages = []string{
	"haskell", "just", "r", "typst",
	"asm", "csv", "requirements",
	"c", "go", "html", "javascript", "json", "lua", "markdown", "python", "ruby", "yaml",
}

// TestParityDescendantLookups compares the lookups that start at a node with C, on a tree, on
// a tree of damaged text and on a tree that was edited but not parsed again.
func TestParityDescendantLookups(t *testing.T) {
	for _, name := range descendantLookupLanguages {
		t.Run(name, func(t *testing.T) {
			cLang, err := ParityCLanguage(name)
			if err != nil {
				t.Fatal(err)
			}
			random := rand.New(rand.NewSource(1))
			for _, kind := range []string{"sample", "damaged", "edited", "edited"} {
				src := []byte(grammars.ParseSmokeSample(name))
				if kind == "damaged" {
					at := random.Intn(len(src) - 1)
					src = append(src[:at:at], src[at+1:]...)
				}
				compareDescendantLookups(t, name, kind, cLang, src, random)
			}
		})
	}
}

func compareDescendantLookups(t *testing.T, name, kind string, cLang *sitter.Language, src []byte, random *rand.Rand) {
	goTree, goLang, cTree := parseWithBoth(t, name, cLang, src)
	defer releaseGoTree(goTree)
	defer cTree.Close()
	if kind == "edited" {
		editBoth(goTree, cTree, src, random)
	}

	g := func(n *gotreesitter.Node) string { return nodeKey(n, goLang) }
	c := cNodeKey
	// child is the first of C's list of children from one on, in steps of 1 or -1, for which ok holds.
	child := func(of *sitter.Node, from, step int, ok func(*sitter.Node) bool) *sitter.Node {
		for i := from; i >= 0 && i < int(of.ChildCount()); i += step {
			if n := of.Child(uint(i)); ok(n) {
				return n
			}
		}
		return nil
	}

	for round := 0; round < 1000; round++ {
		goFrom, cFrom := goTree.RootNode(), cTree.RootNode()
		for goFrom.ChildCount() > 0 && random.Intn(4) == 0 {
			i := random.Intn(goFrom.ChildCount())
			goFrom, cFrom = goFrom.Child(i), cFrom.Child(uint(i))
		}
		start := uint32(random.Intn(len(src) + 3))
		end := start + uint32(random.Intn(4))
		from, to := pointAt(src, int(start)), pointAt(src, int(end))
		to.Column += uint32(random.Intn(2))
		behind := func(n *sitter.Node) bool { return uint32(n.EndByte()) > start }
		field := random.Intn(int(goLang.FieldCount) + 1)
		named := random.Intn(goFrom.NamedChildCount() + 1)
		type lookup struct{ name, got, want string }
		lookups := []lookup{
			{"DescendantForByteRange", g(goFrom.DescendantForByteRange(start, end)), c(cFrom.DescendantForByteRange(uint(start), uint(end)))},
			{"NamedDescendantForByteRange", g(goFrom.NamedDescendantForByteRange(start, end)), c(cFrom.NamedDescendantForByteRange(uint(start), uint(end)))},
			{"DescendantForPointRange", g(goFrom.DescendantForPointRange(from, to)), c(cFrom.DescendantForPointRange(cPoint(from), cPoint(to)))},
			{"NamedDescendantForPointRange", g(goFrom.NamedDescendantForPointRange(from, to)), c(cFrom.NamedDescendantForPointRange(cPoint(from), cPoint(to)))},
			{"FirstChildForByte", g(goFrom.FirstChildForByte(start)), c(child(cFrom, 0, 1, behind))},
			{"FirstNamedChildForByte", g(goFrom.FirstNamedChildForByte(start)), c(child(cFrom, 0, 1, func(n *sitter.Node) bool { return n.IsNamed() && behind(n) }))},
			{"DescendantCount", fmt.Sprint(goFrom.DescendantCount()), fmt.Sprint(cFrom.DescendantCount())},
			{fmt.Sprint("ChildByFieldID ", field), g(goFrom.ChildByFieldID(gotreesitter.FieldID(field))), c(cFrom.ChildByFieldId(uint16(field)))},
			{fmt.Sprint("FieldNameForNamedChild ", named), goFrom.FieldNameForNamedChild(named, goLang), cFrom.FieldNameForNamedChild(uint32(named))},
		}
		if goFrom.ChildCount() > 0 {
			i := random.Intn(goFrom.ChildCount())
			goBelow, cBelow := goFrom.Child(i), cFrom.Child(uint(i))
			lookups = append(lookups,
				lookup{fmt.Sprint("NextNamedSibling of child ", i), g(goBelow.NextNamedSibling()), c(child(cFrom, i+1, 1, (*sitter.Node).IsNamed))},
				lookup{fmt.Sprint("PrevNamedSibling of child ", i), g(goBelow.PrevNamedSibling()), c(child(cFrom, i-1, -1, (*sitter.Node).IsNamed))})
			for goBelow.ChildCount() > 0 && random.Intn(3) > 0 {
				i := random.Intn(goBelow.ChildCount())
				goBelow, cBelow = goBelow.Child(i), cBelow.Child(uint(i))
			}
			lookups = append(lookups, lookup{"ChildWithDescendant " + g(goBelow), g(goFrom.ChildWithDescendant(goBelow)), c(cFrom.ChildWithDescendant(cBelow))})
		}
		for _, l := range lookups {
			if l.got != l.want {
				t.Fatalf("%s, %s from %s, bytes %d-%d, points %v-%v:\ngot  %s\nwant %s", kind, l.name, g(goFrom), start, end, from, to, l.got, l.want)
			}
		}
	}
}

// nodeKey says which node this is. cNodeKey says the same of the same node in C.
func nodeKey(n *gotreesitter.Node, lang *gotreesitter.Language) string {
	if n == nil {
		return "none"
	}
	return fmt.Sprint(n.Type(lang), n.Range(), n.IsNamed(), n.IsMissing(), n.IsExtra())
}

func cNodeKey(n *sitter.Node) string {
	if n == nil {
		return "none"
	}
	return fmt.Sprint(n.Kind(), goRange(n.Range()), n.IsNamed(), n.IsMissing(), n.IsExtra())
}

func goRange(r sitter.Range) gotreesitter.Range {
	return gotreesitter.Range{StartByte: uint32(r.StartByte), EndByte: uint32(r.EndByte),
		StartPoint: gotreesitter.Point{Row: uint32(r.StartPoint.Row), Column: uint32(r.StartPoint.Column)},
		EndPoint:   gotreesitter.Point{Row: uint32(r.EndPoint.Row), Column: uint32(r.EndPoint.Column)}}
}

func parseWithBoth(t *testing.T, name string, cLang *sitter.Language, src []byte) (*gotreesitter.Tree, *gotreesitter.Language, *sitter.Tree) {
	t.Helper()
	goTree, goLang, err := parseWithGo(parityCase{name: name, source: string(src)}, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	return goTree, goLang, parser.Parse(src, nil)
}

// pointAt is the row and column of a place in the text, or of its end.
func pointAt(src []byte, offset int) (p gotreesitter.Point) {
	for _, c := range src[:min(offset, len(src))] {
		if p.Column++; c == '\n' {
			p.Row, p.Column = p.Row+1, 0
		}
	}
	return p
}

func cPoint(p gotreesitter.Point) sitter.Point {
	return sitter.Point{Row: uint(p.Row), Column: uint(p.Column)}
}

// editBoth makes the same small edit at a random place in both trees, without a new parse.
func editBoth(goTree *gotreesitter.Tree, cTree *sitter.Tree, src []byte, random *rand.Rand) {
	start := random.Intn(len(src))
	replaceInBoth(goTree, cTree, src, start, start+random.Intn(5), random.Intn(4))
}

// replaceInBoth tells both trees that size bytes took the place of src[start:end].
func replaceInBoth(goTree *gotreesitter.Tree, cTree *sitter.Tree, src []byte, start, end, size int) {
	end = min(end, len(src))
	from, to := pointAt(src, start), pointAt(src, end)
	next := gotreesitter.Point{Row: from.Row, Column: from.Column + uint32(size)}
	goTree.Edit(gotreesitter.InputEdit{StartByte: uint32(start), OldEndByte: uint32(end), NewEndByte: uint32(start + size),
		StartPoint: from, OldEndPoint: to, NewEndPoint: next})
	cTree.Edit(&sitter.InputEdit{StartByte: uint(start), OldEndByte: uint(end), NewEndByte: uint(start + size),
		StartPosition: cPoint(from), OldEndPosition: cPoint(to), NewEndPosition: cPoint(next)})
}
