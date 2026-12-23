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
// a search through the visible children does.
var descendantLookupLanguages = []string{
	"haskell", "just", "r", "typst",
	"c", "go", "html", "javascript", "json", "lua", "markdown", "python", "ruby", "yaml",
}

// TestParityDescendantLookups compares the lookups of the smallest node at a range of bytes
// or points with C, on a tree, on a tree of damaged text and on a tree that was edited but
// not parsed again.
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
		for _, lookup := range []struct {
			name string
			got  *gotreesitter.Node
			want *sitter.Node
		}{
			{"DescendantForByteRange", goFrom.DescendantForByteRange(start, end), cFrom.DescendantForByteRange(uint(start), uint(end))},
			{"NamedDescendantForByteRange", goFrom.NamedDescendantForByteRange(start, end), cFrom.NamedDescendantForByteRange(uint(start), uint(end))},
			{"DescendantForPointRange", goFrom.DescendantForPointRange(from, to), cFrom.DescendantForPointRange(cPoint(from), cPoint(to))},
			{"NamedDescendantForPointRange", goFrom.NamedDescendantForPointRange(from, to), cFrom.NamedDescendantForPointRange(cPoint(from), cPoint(to))},
		} {
			got := fmt.Sprint(lookup.got.Type(goLang), lookup.got.Range(), lookup.got.IsNamed(), lookup.got.IsMissing())
			r := lookup.want.Range()
			want := fmt.Sprint(lookup.want.Kind(), gotreesitter.Range{StartByte: uint32(r.StartByte), EndByte: uint32(r.EndByte),
				StartPoint: gotreesitter.Point{Row: uint32(r.StartPoint.Row), Column: uint32(r.StartPoint.Column)},
				EndPoint:   gotreesitter.Point{Row: uint32(r.EndPoint.Row), Column: uint32(r.EndPoint.Column)}}, lookup.want.IsNamed(), lookup.want.IsMissing())
			if got != want {
				t.Fatalf("%s, %s from %s %d-%d, bytes %d-%d, points %v-%v:\ngot  %s\nwant %s", kind, lookup.name,
					goFrom.Type(goLang), goFrom.StartByte(), goFrom.EndByte(), start, end, from, to, got, want)
			}
		}
	}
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
	end := min(start+random.Intn(5), len(src))
	size := random.Intn(4)
	from, to := pointAt(src, start), pointAt(src, end)
	next := gotreesitter.Point{Row: from.Row, Column: from.Column + uint32(size)}
	goTree.Edit(gotreesitter.InputEdit{StartByte: uint32(start), OldEndByte: uint32(end), NewEndByte: uint32(start + size),
		StartPoint: from, OldEndPoint: to, NewEndPoint: next})
	cTree.Edit(&sitter.InputEdit{StartByte: uint(start), OldEndByte: uint(end), NewEndByte: uint(start + size),
		StartPosition: cPoint(from), OldEndPosition: cPoint(to), NewEndPosition: cPoint(next)})
}
