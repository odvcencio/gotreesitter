package ccore

import "testing"

// walkLine is what a test compares of one visible node: what the walk reports
// about it and the node that Keep gives for it.
type walkLine struct {
	depth                     int
	view                      View
	laterSiblings, laterNamed bool
	field                     uint16
	laterWithField            bool
	node                      Node
	parentStart               uint32
	parentIsError, atStart    bool
}

// walkAll goes through the tree the way a query cursor does.
func walkAll(t *testing.T, w *Walk, start Node) []walkLine {
	t.Helper()
	var out []walkLine
	var v View
	w.Start(&v)
	step, depth := WalkVisible, 0
	entered := 0
	var path []Node // [depth] -> the visible node there, down to the current one
	for {
		if entered++; entered > 1_000_000 {
			t.Fatal("the walk does not end")
		}
		down := v.Children
		if step == WalkVisible {
			later, named := w.LaterSiblings()
			field, again := w.Field()
			kept := w.Keep()
			node := start
			if kept != 0 {
				node = w.Kept(kept).Node
			}
			line := walkLine{
				depth: depth, view: v, laterSiblings: later, laterNamed: named,
				field: field, laterWithField: again, node: node,
				parentIsError: w.ParentIsError(), atStart: w.AtStart(),
			}
			if l, n := w.scanLaterSiblings(); l != later || n != named {
				t.Fatalf("%+v: C's scan gives later siblings %v, named %v", line, l, n)
			}
			if parent, _, ok := w.ParentRange(); ok {
				line.parentStart = parent.Bytes()
			}
			path = append(path[:depth], node)
			checkWalkLevels(t, w, path)
			out = append(out, line)
		} else if !down {
			t.Fatalf("a hidden node without a visible node below it: %+v", v)
		}
		if down {
			if step == WalkVisible {
				depth++
			}
			if step = w.Down(&v); step == WalkNone {
				t.Fatalf("nothing below a node that reports children: %+v", v)
			}
			continue
		}
		for {
			step = w.Next(&v)
			if step != WalkParent {
				break
			}
			depth--
		}
		if step == WalkNone {
			return out
		}
	}
}

// checkWalkLevels checks what the walk says of the current node, the last of path, and of
// the visible nodes above it.
func checkWalkLevels(t *testing.T, w *Walk, path []Node) {
	t.Helper()
	node, level := path[len(path)-1], w.Level()
	for i := len(path) - 2; i >= 0; i-- {
		var above Node
		if above, level = w.Above(level); above.H != path[i].H || above.Alias != path[i].Alias {
			t.Fatalf("%+v: the visible node above is %+v, want %+v", node, above, path[i])
		}
	}
	if level != 0 {
		t.Fatalf("%+v: level %d after all %d nodes above", node, level, len(path)-1)
	}
	if len(path) == 1 {
		return
	}
	parent := path[len(path)-2]
	if kept := w.Kept(w.Keep()); kept.Parent != parent.Index {
		t.Fatalf("%+v: kept with the parent %d, want %d", node, kept.Parent, parent.Index)
	}
	var read Node
	if up := w.Read(w.Level(), &read); read != node || up != parent.Index {
		t.Fatalf("read %+v below %d, want %+v below %d", read, up, node, parent.Index)
	}
	if id := w.Keep(); !w.SameSlot(id, id) || w.SameSlot(id, w.KeepParent()) {
		t.Fatalf("%+v: SameSlot does not tell the node from its parent", node)
	}
	// The list that holds the node: all of them are children of its parent.
	found := false
	kids := map[uint32]Node{}
	for _, kid := range w.r.Children(parent, nil) {
		kids[kid.Index] = kid
	}
	w.Siblings(func(index uint32, h Handle, start Length) {
		if kid, ok := kids[index]; !ok || kid.H != h || kid.Start != start {
			t.Fatalf("%+v: the list has a node %d, %#x at %v; the parent has %+v", node, index, h, start, kid)
		}
		delete(kids, index)
		found = found || index == node.Index
	})
	if !found || w.Index() != node.Index {
		t.Fatalf("%+v: in its list: %v; then the walk is on %d", node, found, w.Index())
	}
}

// checkWalk compares a walk below start with the node readers of this package,
// which find every child from its parent alone.
func checkWalk(t *testing.T, r NodeReader, start Node) int {
	t.Helper()
	var w Walk
	w.Reset(r, start)
	got := walkAll(t, &w, start)
	i := 0
	var visit func(n, parent Node, depth int, last, lastNamed bool)
	visit = func(n, parent Node, depth int, last, lastNamed bool) {
		if i >= len(got) {
			t.Fatalf("the walk ends after %d nodes, before %+v", len(got), n)
		}
		g := got[i]
		i++
		if g.depth != depth || g.node != n {
			t.Fatalf("node %d: walk gives depth %d %+v, the reader depth %d %+v", i-1, g.depth, g.node, depth, n)
		}
		want := View{StartByte: r.StartByte(n), EndByte: r.EndByte(n), Symbol: r.Symbol(n), Named: r.Named(n), Missing: r.S.Missing(n.H), Children: r.ChildCount(n) > 0}
		if g.view != want {
			t.Fatalf("node %d %+v: view %+v, want %+v", i-1, n, g.view, want)
		}
		if g.atStart != (depth == 0) {
			t.Fatalf("node %d: AtStart %v at depth %d", i-1, g.atStart, depth)
		}
		if depth > 0 {
			later, ok := r.CanHaveLaterSiblingsWithThisField(parent, n.Ordinal)
			// The status of C's cursor gives an extra the field of the hidden node above
			// it (C/tree_cursor.c:600); the cursor's own field, which CField holds, does
			// not (C/tree_cursor.c:664).
			if !ok || g.field != n.CField && !r.S.extra(n.H) || g.laterWithField != later {
				t.Fatalf("node %d %+v: field %d later %v, want %d %v", i-1, n, g.field, g.laterWithField, n.CField, later)
			}
			if g.laterSiblings == last || g.laterNamed == lastNamed {
				t.Fatalf("node %d %+v: later siblings %v, named %v; last %v, last named %v", i-1, n, g.laterSiblings, g.laterNamed, last, lastNamed)
			}
			if g.parentStart != r.StartByte(parent) || g.parentIsError != r.IsError(parent) {
				t.Fatalf("node %d %+v: parent start %d error %v, want %+v", i-1, n, g.parentStart, g.parentIsError, parent)
			}
		} else if g.laterSiblings || g.laterNamed || g.field != 0 || g.laterWithField {
			t.Fatalf("the start node has siblings or a field: %+v", g)
		}
		kids := r.Children(n, nil)
		for k, kid := range kids {
			lastNamed := true
			for _, later := range kids[k+1:] {
				lastNamed = lastNamed && !r.Named(later)
			}
			visit(kid, n, depth+1, k == len(kids)-1, lastNamed)
		}
	}
	visit(start, Node{}, 0, true, true)
	if i != len(got) {
		t.Fatalf("the walk gives %d nodes, the reader %d", len(got), i)
	}
	return i
}

// walkTestTree has hidden nodes in hidden nodes, an alias on a hidden leaf, extras,
// a field that a hidden node passes down and one that repeats.
func walkTestTree(t *testing.T) (NodeReader, Handle) {
	meta := make([]SymbolMeta, 16)
	for _, s := range []int{1, 4, 5} {
		meta[s] = SymbolMeta{Visible: true, Named: true}
	}
	meta[2] = SymbolMeta{Visible: true} // an anonymous token
	meta[6] = SymbolMeta{Named: true}   // a hidden rule; 7 is a hidden repeat
	p := nodeTestParser(t, meta, [][]Symbol{{}, {}, {0, 4}, {}, {}})
	extra := p.newLeaf(1, Length{bytes: 2, row: 1, col: 1}, Length{bytes: 3, col: 3}, 0, 0, false, false, false)
	extra = p.setExtra(extra, true)
	repeat := p.newNode(7, []Handle{nodeLeaf(p, 1), nodeLeaf(p, 2)}, 0)
	repeat2 := p.newNode(7, []Handle{repeat, extra, nodeLeaf(p, 1)}, 0)
	hidden := p.newNode(6, []Handle{nodeLeaf(p, 2), nodeLeaf(p, 3), repeat2, nodeLeaf(p, 3)}, 2) // the second child is aliased to 4
	root := p.newNode(5, []Handle{nodeLeaf(p, 3), nodeLeaf(p, 1), hidden, nodeLeaf(p, 2), nodeLeaf(p, 3)}, 1)
	nt := &NodeTables{
		Base:         p.t,
		FieldSlices:  [][2]uint16{{}, {0, 2}, {2, 2}, {}, {}},
		FieldEntries: []FieldEntry{{FieldID: 3, ChildIndex: 1}, {FieldID: 3, ChildIndex: 3}, {FieldID: 4, ChildIndex: 0}, {FieldID: 4, ChildIndex: 2}},
		SuperBit:     make([]uint32, 16),
	}
	nt.SuperBit[6] = 1
	return NewNodeReader(&p.Store, nt), root
}

func TestWalkGivesWhatTheReadersGive(t *testing.T) {
	r, root := walkTestTree(t)
	start := r.RootNode(root)
	if n := checkWalk(t, r, start); n != 9 {
		t.Fatalf("%d nodes, want 9", n)
	}
	var w Walk
	w.Reset(r, start)
	if extra := walkAll(t, &w, start)[6]; !r.S.extra(extra.node.H) || extra.node.CField != 0 || extra.field != 4 {
		t.Fatalf("the extra below the hidden node with field 4 is %+v", extra)
	}
	for _, kid := range r.Children(start, nil) { // a walk can start anywhere
		checkWalk(t, r, kid)
	}
}

// TestWalkForget: Forget drops the kept nodes that nobody marked, and leaves the others as
// they were.
func TestWalkForget(t *testing.T) {
	r, root := walkTestTree(t)
	start := r.RootNode(root)
	for held := 0; held < 9; held++ { // hold the node kept at this step
		var w Walk
		w.Reset(r, start)
		var v View
		w.Start(&v)
		step := w.Down(&v)
		var id uint32
		var want Kept // the held node
		for i := 0; step != WalkNone; i++ {
			if step == WalkVisible {
				now := w.Keep()
				if again := w.Keep(); again != now {
					t.Fatalf("step %d: the current node was kept as %d and as %d", i, now, again)
				}
				if i == held {
					id, want = now, *w.Kept(now)
				}
			}
			w.MarkNone()
			w.Mark(id)
			w.Forget()
			id = w.Moved(id)
			if n := w.KeptCount(); n != 1 && (n != 2 || id == 0) {
				t.Fatalf("held %d, step %d: %d nodes kept", held, i, n)
			}
			if id != 0 && *w.Kept(id) != want || *w.Kept(0) != (Kept{Node: start}) {
				t.Fatalf("held %d, step %d: kept %+v and %+v, want %+v", held, i, w.Kept(0), w.Kept(id), want)
			}
			if step == WalkVisible {
				node := w.Kept(w.Keep()).Node
				if w.KeptCount() > 3 || node.Index != w.Index() {
					t.Fatalf("held %d, step %d: %d nodes kept; the current node %d as %+v", held, i, w.KeptCount(), w.Index(), node)
				}
			}
			if v.Children && step != WalkParent {
				step = w.Down(&v)
			} else {
				step = w.Next(&v)
			}
		}
	}
}

// TestWalkHiddenAlias: C counts a child with an alias as visible, and asks the
// metadata of the alias whether a sibling is. Only an alias that is a hidden symbol
// shows the difference.
func TestWalkHiddenAlias(t *testing.T) {
	meta := make([]SymbolMeta, 16)
	meta[1] = SymbolMeta{Visible: true, Named: true}
	meta[5] = SymbolMeta{Visible: true, Named: true}
	p := nodeTestParser(t, meta, [][]Symbol{{}, {0, 9}}) // 9 is hidden
	p.t.prepareActions()
	root := p.newNode(5, []Handle{nodeLeaf(p, 1), nodeLeaf(p, 3)}, 1)
	r := NewNodeReader(&p.Store, &NodeTables{Base: p.t})
	var w Walk
	w.Reset(r, r.RootNode(root))
	var v View
	w.Start(&v)
	if step := w.Down(&v); step != WalkVisible {
		t.Fatalf("step %d", step)
	}
	if later, named := w.LaterSiblings(); later || named {
		t.Fatalf("later siblings %v, named %v; C finds none", later, named)
	}
	if step := w.Next(&v); step != WalkVisible || v.Symbol != 9 {
		t.Fatalf("step %d to %+v, want the aliased child", step, v)
	}
}

// TestWalkOdd: an edit can give a node an end that no text has; the walk says so,
// and a query then compares ranges in full.
func TestWalkOdd(t *testing.T) {
	p := nodeTestParser(t, []SymbolMeta{{}, {Visible: true, Named: true}, {}, {}, {}, {Visible: true, Named: true}}, nil)
	bad := p.newLeaf(1, Length{}, Length{bytes: 300}, 0, 0, false, false, false) // bytes and no columns; too long for an inline leaf
	good := nodeLeaf(p, 1)
	empty := p.newLeaf(1, Length{}, Length{}, 0, 0, false, false, false)
	r := NewNodeReader(&p.Store, &NodeTables{Base: p.t})
	for _, c := range []struct {
		h    Handle
		want bool
	}{{bad, true}, {good, false}, {empty, false}} {
		root := p.newNode(5, []Handle{c.h}, 0)
		var w Walk
		w.Reset(r, r.RootNode(root))
		var v View
		w.Start(&v)
		w.Down(&v)
		if v.Odd != c.want {
			t.Errorf("Odd = %v for %+v, want %v", v.Odd, v, c.want)
		}
	}
}

// TestWalkClear: Clear drops the tree, and the buffers that grew beyond the limit.
func TestWalkClear(t *testing.T) {
	r, root := walkTestTree(t)
	var w Walk
	w.Reset(r, r.RootNode(root))
	var v View
	w.Start(&v)
	for step := w.Down(&v); step == WalkVisible || step == WalkHidden; step = w.Down(&v) {
		if step == WalkVisible {
			w.Keep()
		}
	}
	levels, kept := cap(w.levels), cap(w.kept)
	if len(w.levels) < 2 || len(w.kept) < 2 {
		t.Fatalf("%d levels and %d kept nodes: nothing to clear", len(w.levels), len(w.kept))
	}
	w.Clear(levels, kept)
	if len(w.levels) != 0 || cap(w.levels) != levels || len(w.kept) != 0 || cap(w.kept) != kept || w.r != (NodeReader{}) {
		t.Fatalf("levels %d/%d, kept %d/%d, reader %v; want empty buffers of the same size", len(w.levels), cap(w.levels), len(w.kept), cap(w.kept), w.r)
	}
	for _, l := range w.levels[:levels] {
		if l.kids != nil || l.seq != nil {
			t.Fatal("a level still holds a child list")
		}
	}
	w.Clear(levels-1, kept-1)
	if w.levels != nil || w.kept != nil {
		t.Fatalf("buffers of %d and %d stayed above the limit", cap(w.levels), cap(w.kept))
	}
}

// TestWalkSameSlot: a node of C is the slot that holds it. So one record in two slots is
// two nodes, even if it is empty and both start at the same byte. The children of a parent
// that is there twice have the same slots both times.
func TestWalkSameSlot(t *testing.T) {
	p := nodeTestParser(t, []SymbolMeta{{}, {Visible: true, Named: true}, {}, {}, {}, {Visible: true, Named: true}}, nil)
	empty := p.newLeaf(1, Length{}, Length{}, 0, 0, false, false, false)
	pair := p.newNode(4, []Handle{empty, empty}, 0) // hidden
	r := NewNodeReader(&p.Store, &NodeTables{Base: p.t})
	var w Walk
	w.Reset(r, r.RootNode(p.newNode(5, []Handle{pair, pair}, 0)))
	var ids []uint32
	var v View
	w.Start(&v)
	for step := w.Down(&v); step != WalkNone; {
		if step == WalkVisible {
			ids = append(ids, w.Keep())
		}
		if step == WalkHidden && v.Children {
			step = w.Down(&v)
		} else {
			step = w.Next(&v)
		}
	}
	if len(ids) != 4 {
		t.Fatalf("setup: %d nodes, want 4", len(ids))
	}
	for i, a := range ids {
		for j, b := range ids {
			if got, want := w.SameSlot(a, b), i%2 == j%2; got != want {
				t.Errorf("SameSlot(%d, %d) = %v, want %v", i, j, got, want)
			}
		}
	}
}
