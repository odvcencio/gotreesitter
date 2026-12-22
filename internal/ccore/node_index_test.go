package ccore

import (
	"math/rand"
	"testing"
)

// indexTestTree makes a random tree with all that changes how many visible nodes come
// before a node: hidden nodes at any depth, aliases, extras, anonymous nodes with named
// children, and nodes without children.
func indexTestTree(p *Parser, rng *rand.Rand, depth int) Handle {
	leaf := func() Handle {
		if rng.Intn(8) == 0 {
			return p.newNode(Symbol(4+rng.Intn(4)), nil, 0) // a reduction of no children
		}
		size := Length{bytes: uint32(rng.Intn(3)), col: 1}
		if rng.Intn(4) == 0 {
			size = Length{bytes: 300, col: 300} // too long for an inline leaf
		}
		h := p.newLeaf(Symbol(1+rng.Intn(3)), Length{bytes: uint32(rng.Intn(2)), col: 1}, size, 0, 0, false, false, false)
		if rng.Intn(6) == 0 {
			h = p.setExtra(h, true)
		}
		return h
	}
	kids := make([]Handle, 1+rng.Intn(5))
	for i := range kids {
		if depth > 0 && rng.Intn(3) != 0 {
			kids[i] = indexTestTree(p, rng, depth-1)
		} else {
			kids[i] = leaf()
		}
	}
	return p.newNode(Symbol(2+3*rng.Intn(2)+rng.Intn(3)), kids, uint16(rng.Intn(4)))
}

func indexTestReader(t *testing.T) (*Parser, NodeReader) {
	meta := make([]SymbolMeta, 16)
	for _, s := range []int{1, 3, 5} {
		meta[s] = SymbolMeta{Visible: true, Named: true}
	}
	meta[2], meta[4] = SymbolMeta{Visible: true}, SymbolMeta{Visible: true} // anonymous
	meta[6] = SymbolMeta{Named: true}                                       // a hidden rule; 7 is a hidden repeat
	p := nodeTestParser(t, meta, [][]Symbol{{}, {0, 5}, {4, 0, 9}, {}})     // 9 is hidden
	p.t.prepareActions()
	return p, NewNodeReader(&p.Store, &NodeTables{
		Base:         p.t,
		FieldSlices:  [][2]uint16{{}, {0, 2}, {2, 2}, {4, 1}},
		FieldEntries: []FieldEntry{{FieldID: 3, ChildIndex: 1}, {FieldID: 3, ChildIndex: 3}, {FieldID: 4, ChildIndex: 0, Inherited: true}, {FieldID: 4, ChildIndex: 2}, {FieldID: 3, ChildIndex: 0}},
		SuperBit:     make([]uint32, 16),
	})
}

// checkIndexes checks that each reader gives a node below start the index that it has in
// document order: that of start plus the number of visible nodes from start on before it.
func checkIndexes(t *testing.T, r NodeReader, start Node, rng *rand.Rand) int {
	t.Helper()
	var all, parents []Node
	var collect func(n, parent Node)
	collect = func(n, parent Node) {
		if want := start.Index + uint32(len(all)); n.Index != want {
			t.Fatalf("Children gives %+v the index %d, want %d", n, n.Index, want)
		}
		all, parents = append(all, n), append(parents, parent)
		for _, kid := range r.Children(n, nil) {
			collect(kid, n)
		}
	}
	collect(start, Node{})
	check := func(what string, n Node) {
		t.Helper()
		k := n.Index - start.Index
		if int(k) >= len(all) {
			t.Fatalf("%s gives the index %d; the last is %d", what, n.Index, start.Index+uint32(len(all)-1))
		}
		if want := all[k]; n.H != want.H || n.Start != want.Start || n.Alias != want.Alias {
			t.Fatalf("%s gives %+v, but %+v has that index", what, n, want)
		}
	}
	for _, n := range all {
		for i := uint32(0); i < r.ChildCount(n); i++ {
			kid, ok := r.Child(n, i)
			if !ok {
				t.Fatalf("no child %d of %+v", i, n)
			}
			check("Child", kid)
		}
		for i := uint32(0); i < r.NamedChildCount(n); i++ {
			if kid, ok := r.NamedChild(n, i); ok {
				check("NamedChild", kid)
			}
		}
		for f := uint16(3); f < 5; f++ {
			if kid, ok := r.ChildByFieldID(n, f); ok {
				check("ChildByFieldID", kid)
			}
		}
		at := n.Start.bytes + uint32(rng.Intn(3))
		for _, kid := range r.Descend(start, rng.Intn(2) == 0, func(from, to Length) int {
			if to.bytes < at || to.bytes == at && from != to {
				return -1
			}
			if from.bytes > at {
				return 1
			}
			return 0
		}, nil) {
			check("Descend", kid)
		}
	}
	seen := 0
	r.WalkVisible(start, func(n Node, _ int) bool {
		check("WalkVisible", n)
		seen++
		return rng.Intn(4) != 0 // a skipped node counts with all that is below it
	})
	if seen == 0 {
		t.Fatal("WalkVisible visits nothing")
	}
	// The walk finds each node by its index, from wherever it is.
	var w Walk
	w.Reset(r, start)
	for _, k := range append(rng.Perm(len(all)), rng.Perm(len(all))...) {
		n := all[k]
		if !w.Goto(n.Index) {
			t.Fatalf("Goto(%d) finds nothing", n.Index)
		}
		if got := w.Index(); got != n.Index {
			t.Fatalf("Goto(%d) ends on %d", n.Index, got)
		}
		if k == 0 {
			if !w.AtStart() {
				t.Fatal("Goto does not go back to the start node")
			}
			continue
		}
		var got Node
		up := w.Read(w.Level(), &got)
		if got != n || up != parents[k].Index {
			t.Fatalf("Goto(%d) is on %+v below %d, want %+v below %d", n.Index, got, up, n, parents[k].Index)
		}
		if w.Named() != r.Named(n) || w.ParentIndex() != up {
			t.Fatalf("on %+v: named %v, parent %d; want %v, %d", n, w.Named(), w.ParentIndex(), r.Named(n), up)
		}
		// The walk can go on from there.
		next, last := n.Index+1+r.S.visibleDescendants(n.H), n.Ordinal+1 == r.ChildCount(parents[k])
		if w.NextSibling() == last {
			t.Fatalf("NextSibling of %+v, child %d of %d: %v", n, n.Ordinal, r.ChildCount(parents[k]), !last)
		}
		if last {
			next = up
		}
		if w.Index() != next {
			t.Fatalf("after NextSibling of %+v the walk is on %d, want %d", n, w.Index(), next)
		}
	}
	for _, n := range all {
		w.Goto(n.Index)
		want := n.Index
		if r.ChildCount(n) != 0 {
			want++
		}
		if w.FirstChild() != (want != n.Index) || w.Index() != want {
			t.Fatalf("after FirstChild of %+v, which has %d, the walk is on %d", n, r.ChildCount(n), w.Index())
		}
	}
	for _, none := range []uint32{start.Index - 1, start.Index + uint32(len(all)), 1 << 31} {
		if w.Goto(all[len(all)-1].Index); w.Goto(none) {
			t.Fatalf("Goto(%d) finds a node; the indexes are %d to %d", none, start.Index, start.Index+uint32(len(all)-1))
		}
	}
	return len(all)
}

// TestIndexIsThePlaceInDocumentOrder: Node.Index is C's descendant index.
func TestIndexIsThePlaceInDocumentOrder(t *testing.T) {
	r, root := walkTestTree(t)
	checkIndexes(t, r, r.RootNode(root), rand.New(rand.NewSource(1)))
	nodes := 0
	for seed := int64(0); seed < 400; seed++ {
		rng := rand.New(rand.NewSource(seed))
		p, r := indexTestReader(t)
		start := r.RootNode(indexTestTree(p, rng, 1+int(seed%5)))
		if seed%3 == 0 {
			start.Index = 1000 // a walk can start below the root
		}
		nodes += checkIndexes(t, r, start, rng)
	}
	if nodes < 10_000 {
		t.Fatalf("%d nodes: the test compares too little", nodes)
	}
}
