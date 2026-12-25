//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"bytes"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestParityTreeCursor makes random moves with our tree cursor and checks where it stands
// against C's tree, which it reads with C's cursor from the first child forward.
//
// C's other moves are no reference. After a move to the previous sibling C can name the wrong
// field: ts_tree_cursor_child_iterator_previous counts the children only if the rule has an
// alias. Its move to a byte or point finds no child when the place is in a hidden node behind
// the last child of that node. Ours do what the C header says.
func TestParityTreeCursor(t *testing.T) {
	for _, name := range descendantLookupLanguages {
		t.Run(name, func(t *testing.T) {
			cLang, err := ParityCLanguage(name)
			if err != nil {
				t.Fatal(err)
			}
			random := rand.New(rand.NewSource(1))
			for _, kind := range []string{"sample", "damaged", "edited", "edited", "long", "long and edited"} {
				src := []byte(grammars.ParseSmokeSample(name))
				if strings.HasPrefix(kind, "long") {
					src = bytes.Repeat(src, 300)
				}
				if kind == "damaged" {
					at := random.Intn(len(src) - 1)
					src = append(src[:at:at], src[at+1:]...)
				}
				compareCursor(t, name, kind, cLang, src, random)
			}
		})
	}
}

// cursorPlace is a node of C's tree with its field.
type cursorPlace struct {
	node   *sitter.Node
	field  uint16
	up     *cursorPlace
	index  int            // among the children of up
	depth  int            // below the node that the cursor started at
	number int            // among the nodes from there down
	kids   []*cursorPlace // see children
	read   bool
}

func (p *cursorPlace) children() []*cursorPlace {
	if !p.read {
		p.read = true
		c := p.node.Walk()
		defer c.Close()
		for ok := c.GotoFirstChild(); ok; ok = c.GotoNextSibling() {
			p.kids = append(p.kids, &cursorPlace{node: c.Node(), field: c.FieldId(), up: p,
				index: len(p.kids), depth: p.depth + 1, number: p.number + int(c.DescendantIndex())})
		}
	}
	return p.kids
}

// descendant returns the place with a number at or below p, or nil.
func (p *cursorPlace) descendant(number int) *cursorPlace {
	for p.number != number {
		kids := p.children()
		after := sort.Search(len(kids), func(i int) bool { return kids[i].number > number })
		if after == 0 {
			return nil
		}
		p = kids[after-1]
	}
	return p
}

func compareCursor(t *testing.T, name, kind string, cLang *sitter.Language, src []byte, random *rand.Rand) {
	goTree, goLang, cTree := parseWithBoth(t, name, cLang, src)
	defer releaseGoTree(goTree)
	defer cTree.Close()
	if strings.HasSuffix(kind, "edited") {
		editBoth(goTree, cTree, src, random)
	}
	first := func(list []*cursorPlace, ok func(*cursorPlace) bool) *cursorPlace {
		for _, p := range list {
			if ok(p) {
				return p
			}
		}
		return nil
	}
	last := func(list []*cursorPlace, ok func(*cursorPlace) bool) *cursorPlace {
		for i := len(list) - 1; i >= 0; i-- {
			if ok(list[i]) {
				return list[i]
			}
		}
		return nil
	}
	always := func(*cursorPlace) bool { return true }
	named := func(p *cursorPlace) bool { return p.node.IsNamed() }

	for walk := 0; walk < 20; walk++ {
		// The node that a cursor starts at is its root, also inside a tree.
		goFrom, cFrom := goTree.RootNode(), cTree.RootNode()
		if random.Intn(4) == 0 {
			by := gotreesitter.Point{Row: 2, Column: 3}
			goFrom, cFrom = goTree.RootNodeWithOffset(7, by), cTree.RootNodeWithOffset(7, cPoint(by))
		}
		for goFrom.ChildCount() > 0 && random.Intn(4) == 0 {
			i := random.Intn(goFrom.ChildCount())
			goFrom, cFrom = goFrom.Child(i), cFrom.Child(uint(i))
		}
		c := gotreesitter.NewTreeCursor(goFrom, goTree)
		start, moves := &cursorPlace{node: cFrom}, ""
		at := start
		for step := 0; step < 200; step++ {
			var before, after []*cursorPlace
			if at.up != nil {
				before, after = at.up.children()[:at.index], at.up.children()[at.index+1:]
			}
			var (
				move  string
				moved bool
				to    *cursorPlace // where the move must lead, nil for nowhere
				index = int64(-2)  // what a move to a byte or point returns
			)
			// The place that a move to a byte or point looks for: any, or where a child ends.
			offset := uint32(random.Intn(len(src) + 2))
			point := pointAt(src, int(offset))
			if kids := at.children(); len(kids) > 0 && random.Intn(2) == 0 {
				kid := kids[random.Intn(len(kids))].node
				end := kid.EndPosition()
				offset, point = uint32(kid.EndByte()), gotreesitter.Point{Row: uint32(end.Row), Column: uint32(end.Column)}
			}
			switch random.Intn(18) {
			case 0, 1, 2:
				move, moved, to = "GotoFirstChild", c.GotoFirstChild(), first(at.children(), always)
			case 3:
				move, moved, to = "GotoLastChild", c.GotoLastChild(), last(at.children(), always)
			case 4, 5:
				move, moved, to = "GotoNextSibling", c.GotoNextSibling(), first(after, always)
			case 6, 7:
				move, moved, to = "GotoPrevSibling", c.GotoPrevSibling(), last(before, always)
			case 8:
				move, moved, to = "GotoParent", c.GotoParent(), at.up
			case 9:
				move, index = fmt.Sprint("GotoFirstChildForByte ", offset), c.GotoFirstChildForByte(offset)
				to = first(at.children(), func(p *cursorPlace) bool { return uint32(p.node.EndByte()) > offset })
			case 10:
				move, index = fmt.Sprint("GotoFirstChildForPoint ", point), c.GotoFirstChildForPoint(point)
				to = first(at.children(), func(p *cursorPlace) bool {
					end := p.node.EndPosition()
					return uint32(end.Row) > point.Row || uint32(end.Row) == point.Row && uint32(end.Column) > point.Column
				})
			case 11:
				move, moved, to = "GotoFirstNamedChild", c.GotoFirstNamedChild(), first(at.children(), named)
			case 12:
				move, moved, to = "GotoLastNamedChild", c.GotoLastNamedChild(), last(at.children(), named)
			case 13:
				move, moved, to = "GotoNextNamedSibling", c.GotoNextNamedSibling(), first(after, named)
			case 14:
				move, moved, to = "GotoPrevNamedSibling", c.GotoPrevNamedSibling(), last(before, named)
			case 15:
				field := uint16(1 + random.Intn(max(int(goLang.FieldCount), 1)))
				if kids := at.children(); len(kids) > 0 && random.Intn(4) > 0 {
					field = max(kids[random.Intn(len(kids))].field, 1)
				}
				move, moved = fmt.Sprint("GotoChildByFieldID ", field), c.GotoChildByFieldID(gotreesitter.FieldID(field))
				to = first(at.children(), func(p *cursorPlace) bool { return p.field == field })
			case 16, 17: // to any node, or to one near by; some numbers belong to no node
				number := random.Intn(int(cFrom.DescendantCount())+2) - 1
				if random.Intn(2) == 0 {
					number = at.number + random.Intn(20) - 10
				}
				move, moved, to = fmt.Sprint("GotoDescendant ", number), c.GotoDescendant(number), start.descendant(number)
			}
			moves += move + "; "
			wantIndex := index
			if index != -2 {
				if moved, wantIndex = index >= 0, -1; to != nil {
					wantIndex = int64(to.index)
				}
			}
			if to != nil {
				at = to
			}
			fieldName := ""
			if at.field != 0 {
				fieldName = goLang.FieldNames[at.field]
			}
			got := fmt.Sprintf("%t %d at %s field %d %q depth %d number %d", moved, index, nodeKey(c.CurrentNode(), goLang), c.CurrentFieldID(), c.CurrentFieldName(), c.Depth(), c.CurrentDescendantIndex())
			want := fmt.Sprintf("%t %d at %s field %d %q depth %d number %d", to != nil, wantIndex, cNodeKey(at.node), at.field, fieldName, at.depth, at.number)
			if got != want {
				t.Fatalf("%s, from %s, after %s\ngot  %s\nwant %s", kind, nodeKey(goFrom, goLang), moves[max(0, len(moves)-300):], got, want)
			}
		}
	}
}
