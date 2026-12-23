package query_test

import (
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// TestWalkMatchesNodeReader goes through a sample of every grammar, whole and damaged,
// with the walk that queries use. Each node must be the one that NodeReader finds from
// its parent alone, with the same field and siblings.
func TestWalkMatchesNodeReader(t *testing.T) {
	for _, entry := range grammars.AllLanguages() {
		t.Run(entry.Name, func(t *testing.T) {
			b, err := loadQueryLangBundle(entry.Name)
			if err != nil {
				t.Fatal(err)
			}
			src := []byte(grammars.ParseSmokeSample(entry.Name))
			third := len(src) / 3
			damaged := append(append(append([]byte{}, src[:third]...), ")(}{\"'"...), src[len(src)-third:]...)
			for _, text := range [][]byte{src, damaged} {
				tree, reader, err := parseCcoreTree(b, text)
				if err != nil {
					t.Fatal(err)
				}
				checkWalkAgainstReader(t, reader, reader.RootNode(tree.Root()))
				tree.Release()
			}
		})
	}
}

// walkedNode is one node that the reader found, in the order of the walk.
type walkedNode struct {
	node, parent        ccore.Node
	depth               int
	lastKid, lastNamed  bool // no sibling, or no named sibling, follows
	fieldAgain, inError bool
}

func checkWalkAgainstReader(t *testing.T, r ccore.NodeReader, root ccore.Node) {
	t.Helper()
	var want []walkedNode
	var visit func(n walkedNode)
	visit = func(n walkedNode) {
		want = append(want, n)
		kids := r.Children(n.node, nil)
		lastNamed := make([]bool, len(kids))
		for i, last := len(kids)-1, true; i >= 0; i-- {
			lastNamed[i] = last
			last = last && !r.Named(kids[i])
		}
		for i, kid := range kids {
			again, ok := r.CanHaveLaterSiblingsWithThisField(n.node, kid.Ordinal)
			if !ok {
				t.Fatalf("no child %d below %+v", kid.Ordinal, n.node)
			}
			visit(walkedNode{kid, n.node, n.depth + 1, i == len(kids)-1, lastNamed[i], again, r.IsError(n.node)})
		}
	}
	visit(walkedNode{node: root, lastKid: true, lastNamed: true})

	var walk ccore.Walk
	walk.Reset(r, root)
	var view ccore.View
	walk.Start(&view)
	step, depth, seen := ccore.WalkVisible, 0, 0
	for step != ccore.WalkNone {
		if step == ccore.WalkVisible {
			if seen == len(want) {
				t.Fatalf("the walk goes on after %d nodes: %+v", seen, view)
			}
			w := want[seen]
			seen++
			n := w.node
			wantView := ccore.View{
				StartByte: r.StartByte(n), EndByte: r.EndByte(n), Symbol: r.Symbol(n),
				Named: r.Named(n), Missing: r.Missing(n), Children: r.ChildCount(n) != 0,
			}
			if view != wantView || depth != w.depth {
				t.Fatalf("node %d: the walk gives %+v at depth %d, the reader %+v at depth %d", seen, view, depth, wantView, w.depth)
			}
			if later, named := walk.LaterSiblings(); later == w.lastKid || named == w.lastNamed {
				t.Fatalf("node %d %+v: later siblings %v, named %v", seen, view, later, named)
			}
			// C's cursor status, unlike the node's own field, gives an extra the field of
			// the hidden node above it (C/tree_cursor.c:600).
			field, again := walk.Field()
			if field != n.CField && !r.Extra(n) || again != w.fieldAgain {
				t.Fatalf("node %d %+v: field %d, again %v; want %d, %v", seen, view, field, again, n.CField, w.fieldAgain)
			}
			if got := walk.Kept(walk.Keep()).Node; got != n || n.Index != uint32(seen-1) {
				t.Fatalf("node %d: the walk keeps %+v, the reader gives %+v", seen, got, n)
			}
			if start, end, ok := walk.ParentRange(); ok != (depth > 0) ||
				ok && (start.Bytes() != r.StartByte(w.parent) || end.Bytes() != r.EndByte(w.parent) || walk.ParentIsError() != w.inError) {
				t.Fatalf("node %d %+v: parent %d-%d, error %v; want %+v", seen, view, start.Bytes(), end.Bytes(), walk.ParentIsError(), w.parent)
			}
		}
		if view.Children {
			if step == ccore.WalkVisible {
				depth++
			}
			step = walk.Down(&view)
			continue
		}
		for step = walk.Next(&view); step == ccore.WalkParent; step = walk.Next(&view) {
			depth--
		}
	}
	if seen != len(want) {
		t.Fatalf("the walk ends after %d of %d nodes", seen, len(want))
	}
	// Forwards and backwards, near and far.
	for i := range want {
		for _, k := range []int{i, len(want) - 1 - i, i * 7919 % len(want)} {
			if ok := walk.Goto(uint32(k)); !ok || walk.Kept(walk.Keep()).Node != want[k].node {
				t.Fatalf("Goto(%d) is on %+v, want %+v", k, walk.Kept(walk.Keep()).Node, want[k].node)
			}
		}
	}
}
