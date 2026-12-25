package ccore

import "testing"

// Trees built by hand: symbols 1 to 7, the productions named in each test.

func nodeTestParser(t *testing.T, meta []SymbolMeta, alias [][]Symbol) *Parser {
	t.Helper()
	p := &Parser{t: &Tables{Meta: meta, Alias: alias, TokenCount: 4}}
	p.Store = newStoreCore().view()
	p.beginParse(true)
	return p
}

func nodeLeaf(p *Parser, sym Symbol) Handle {
	return p.newLeaf(sym, Length{}, Length{bytes: 1, col: 1}, 0, 0, false, false, false)
}

// P1: ProductionID is 0 for a record with no children, as C's
// ts_subtree_production_id (C/subtree.h:343) is.
func TestProductionIDOfAChildlessRecordIsZero(t *testing.T) {
	p := nodeTestParser(t, make([]SymbolMeta, 16), nil)
	h := p.add(rec{symbol: 5}) // a reduction of no children
	p.recMeta(h).productionID = 7
	if got := p.recMeta(h).productionID; got != 7 {
		t.Fatalf("setup: the record keeps production %d, want 7", got)
	}
	if got := p.ProductionID(h); got != 0 {
		t.Fatalf("ProductionID of a childless record = %d, want 0", got)
	}
	parent := p.newNode(5, []Handle{nodeLeaf(p, 1)}, 3)
	if got := p.ProductionID(parent); got != 3 {
		t.Fatalf("ProductionID of a parent = %d, want 3", got)
	}
}

// P1: an alias to the built-in error symbol is named (C/language.c:215).
func TestAliasToTheErrorSymbolIsNamed(t *testing.T) {
	meta := make([]SymbolMeta, 16)
	meta[5] = SymbolMeta{Visible: true, Named: true}
	alias := make([][]Symbol, 4)
	alias[1] = []Symbol{errorSymbol}
	p := nodeTestParser(t, meta, alias)
	root := p.newNode(5, []Handle{nodeLeaf(p, 3)}, 1) // symbol 3 is hidden; the production aliases it to ERROR
	r := NewNodeReader(&p.Store, &NodeTables{Base: p.t})
	rn := r.RootNode(root)
	if got := r.NamedChildCount(rn); got != 1 {
		t.Fatalf("setup: named child count %d, want 1", got)
	}
	c, ok := r.NamedChild(rn, 0)
	if !ok {
		t.Fatal("NamedChild(0) found nothing, though the alias is named")
	}
	if !r.Named(c) || !r.IsError(c) {
		t.Fatalf("aliased child: named %v, error %v", r.Named(c), r.IsError(c))
	}
}

// P1: the named walk enters an anonymous visible node that holds a named child
// (X named, A anonymous with field F, Z named; A holds B). C returns B for
// named_child(root, 1); B's visible parent is A, so its cursor field, mask and
// ordinal are those of a first child of A.
func TestNamedChildBelowAnonymousVisibleNodeStartsANewParent(t *testing.T) {
	meta := make([]SymbolMeta, 16)
	for _, s := range []int{1, 3, 4, 5} {
		meta[s] = SymbolMeta{Visible: true, Named: true}
	}
	meta[2] = SymbolMeta{Visible: true} // A
	p := nodeTestParser(t, meta, nil)
	b := p.newNode(2, []Handle{nodeLeaf(p, 3)}, 0) // A holds B
	root := p.newNode(5, []Handle{nodeLeaf(p, 1), b, nodeLeaf(p, 4)}, 1)
	nt := &NodeTables{
		Base:         p.t,
		FieldSlices:  [][2]uint16{{}, {0, 1}},
		FieldEntries: []FieldEntry{{FieldID: 9, ChildIndex: 1}}, // A fills field 9
		SuperBit:     make([]uint32, 16),
	}
	nt.SuperBit[2] = 1 // A's symbol has a supertype bit
	r := NewNodeReader(&p.Store, nt)
	rn := r.RootNode(root)
	if got := r.NamedChildCount(rn); got != 2 {
		t.Fatalf("setup: named child count %d, want 2 (X and Z)", got)
	}
	c, ok := r.NamedChild(rn, 1)
	if !ok || r.Symbol(c) != 3 {
		t.Fatalf("NamedChild(1) = %v (symbol %d), want B (symbol 3)", ok, r.Symbol(c))
	}
	if c.CField != 0 || c.Mask != 0 || c.Ordinal != 0 {
		t.Fatalf("B read below A: cursor field %d, mask %d, ordinal %d; want 0, 0, 0", c.CField, c.Mask, c.Ordinal)
	}
	// the node-field answer keeps A's field, as ts_node_field_name_for_named_child does
	if c.Field != 9 {
		t.Fatalf("B's field = %d, want 9 (inherited from A)", c.Field)
	}
	// A is a direct child of the root and keeps its own field and ordinal
	a, ok := r.Child(rn, 1)
	if !ok || a.CField != 9 || a.Ordinal != 1 {
		t.Fatalf("A as the root's child: found %v, cursor field %d, ordinal %d; want 9 and 1", ok, a.CField, a.Ordinal)
	}
}

// The indexed and scalar readers allocate nothing.
func TestIndexedAndScalarReadersAllocateNothing(t *testing.T) {
	meta := make([]SymbolMeta, 16)
	for _, s := range []int{1, 3, 4, 5} {
		meta[s] = SymbolMeta{Visible: true, Named: true}
	}
	meta[2] = SymbolMeta{Visible: true}
	p := nodeTestParser(t, meta, nil)
	b := p.newNode(2, []Handle{nodeLeaf(p, 3)}, 0)
	root := p.newNode(5, []Handle{nodeLeaf(p, 1), b, nodeLeaf(p, 4)}, 0)
	r := NewNodeReader(&p.Store, &NodeTables{Base: p.t, SuperBit: make([]uint32, 16)})
	rn := r.RootNode(root)
	dst := make([]Node, 0, 8)
	var sink uint32
	cases := map[string]func(){
		"RootNode":        func() { sink += r.RootNode(root).Ordinal },
		"Child":           func() { c, _ := r.Child(rn, 1); sink += c.Ordinal },
		"NamedChild":      func() { c, _ := r.NamedChild(rn, 1); sink += c.Ordinal },
		"ChildCount":      func() { sink += r.ChildCount(rn) },
		"NamedChildCount": func() { sink += r.NamedChildCount(rn) },
		"scalars": func() {
			if r.Named(rn) || r.Extra(rn) || r.Missing(rn) || r.HasChanges(rn) || r.HasError(rn) || r.IsError(rn) {
				sink++
			}
			sink += r.EndByte(rn) + uint32(r.Symbol(rn)) + uint32(r.ParseState(rn))
		},
		"Children with room, shallow": func() { dst, _ = r.ChildrenHidden(rn, dst[:0]); sink += uint32(len(dst)) },
	}
	for name, f := range cases {
		if n := testing.AllocsPerRun(100, f); n != 0 {
			t.Errorf("%s allocates %v times per call", name, n)
		}
	}
	_ = sink
}

// Children allocates when the hidden nesting is deeper than its local stack.
func TestChildrenAllocatesBeyondSixteenHiddenLevels(t *testing.T) {
	meta := make([]SymbolMeta, 16)
	meta[5] = SymbolMeta{Visible: true, Named: true}
	meta[1] = SymbolMeta{Visible: true, Named: true}
	p := nodeTestParser(t, meta, nil)
	h := nodeLeaf(p, 1)
	for i := 0; i < 16; i++ {
		h = p.newNode(6, []Handle{h}, 0) // hidden wrapper
	}
	root := p.newNode(5, []Handle{h}, 0)
	r := NewNodeReader(&p.Store, &NodeTables{Base: p.t, SuperBit: make([]uint32, 16)})
	rn := r.RootNode(root)
	dst := make([]Node, 0, 8)
	got, _ := r.ChildrenHidden(rn, dst)
	if len(got) != 1 || r.Symbol(got[0]) != 1 {
		t.Fatalf("Children found %d nodes", len(got))
	}
	if n := testing.AllocsPerRun(20, func() { dst, _ = r.ChildrenHidden(rn, dst[:0]) }); n == 0 {
		t.Fatal("expected Children to allocate with 16 hidden wrappers; the documented limit is wrong")
	}
	if c, ok := r.Child(rn, 0); !ok || r.Symbol(c) != 1 {
		t.Fatal("Child(0) did not find the leaf")
	}
	if n := testing.AllocsPerRun(20, func() { r.Child(rn, 0) }); n != 0 {
		t.Fatalf("Child allocates %v times at depth 16", n)
	}
}

func namedTestMeta() []SymbolMeta {
	meta := make([]SymbolMeta, 16)
	for _, s := range []int{1, 3, 4, 5} {
		meta[s] = SymbolMeta{Visible: true, Named: true}
	}
	meta[2] = SymbolMeta{Visible: true} // anonymous visible
	return meta                         // symbol 6 stays hidden
}

// A named walk that enters an anonymous visible node and then a hidden supertype below
// it: the visible boundary starts the ordinal, cursor field and mask again, and the hidden
// node's bit is then added (the node is read below A, through H). Two visible anonymous
// levels cannot be reached this way: an anonymous visible node does not pass its named
// children up in the count, so C's descent never enters an anonymous node inside another.
func TestNamedChildBelowAnonymousVisibleThenHiddenKeepsTheHiddenBit(t *testing.T) {
	p := nodeTestParser(t, namedTestMeta(), nil)
	h := p.newNode(6, []Handle{nodeLeaf(p, 3)}, 0)
	a := p.newNode(2, []Handle{h}, 0)
	root := p.newNode(5, []Handle{nodeLeaf(p, 1), a, nodeLeaf(p, 4)}, 1)
	nt := &NodeTables{Base: p.t, FieldSlices: [][2]uint16{{}, {0, 1}}, FieldEntries: []FieldEntry{{FieldID: 9, ChildIndex: 1}}, SuperBit: make([]uint32, 16)}
	nt.SuperBit[6] = 2
	r := NewNodeReader(&p.Store, nt)
	c, ok := r.NamedChild(r.RootNode(root), 1)
	if !ok || r.Symbol(c) != 3 {
		t.Fatalf("NamedChild(1) = %v, symbol %d; want B", ok, r.Symbol(c))
	}
	if c.Mask != 2 || c.Ordinal != 0 || c.CField != 0 || c.Field != 9 {
		t.Fatalf("mask %d ordinal %d cursor field %d field %d; want 2, 0, 0, 9", c.Mask, c.Ordinal, c.CField, c.Field)
	}
}

// A descent through hidden nodes only keeps the mask, the ordinal among the visible
// children of the same parent and the cursor field.
func TestNamedChildThroughHiddenOnlyKeepsMaskOrdinalAndFields(t *testing.T) {
	p := nodeTestParser(t, namedTestMeta(), nil)
	h := p.newNode(6, []Handle{nodeLeaf(p, 3)}, 0)
	root := p.newNode(5, []Handle{nodeLeaf(p, 1), h}, 1)
	nt := &NodeTables{Base: p.t, FieldSlices: [][2]uint16{{}, {0, 1}}, FieldEntries: []FieldEntry{{FieldID: 7, ChildIndex: 1}}, SuperBit: make([]uint32, 16)}
	nt.SuperBit[6] = 2
	r := NewNodeReader(&p.Store, nt)
	c, ok := r.NamedChild(r.RootNode(root), 1)
	if !ok || r.Symbol(c) != 3 {
		t.Fatalf("NamedChild(1) = %v, symbol %d; want B", ok, r.Symbol(c))
	}
	if c.Mask != 2 || c.Ordinal != 1 || c.CField != 7 || c.Field != 7 {
		t.Fatalf("mask %d ordinal %d cursor field %d field %d; want 2, 1, 7, 7", c.Mask, c.Ordinal, c.CField, c.Field)
	}
}

// The boolean of ChildrenHidden: true when a hidden node with children passes a field down,
// false when no hidden node does (also when a hidden node carries no field).
func TestChildrenHiddenBoolean(t *testing.T) {
	p := nodeTestParser(t, namedTestMeta(), nil)
	nt := func(entries ...FieldEntry) *NodeTables {
		return &NodeTables{Base: p.t, FieldSlices: [][2]uint16{{}, {0, uint16(len(entries))}}, FieldEntries: entries, SuperBit: make([]uint32, 16)}
	}
	wrapped := p.newNode(6, []Handle{nodeLeaf(p, 1)}, 0) // hidden wrapper around a visible leaf
	withWrapper := p.newNode(5, []Handle{wrapped, nodeLeaf(p, 4)}, 1)
	flat := p.newNode(5, []Handle{nodeLeaf(p, 1), nodeLeaf(p, 4)}, 1)
	cases := []struct {
		name string
		root Handle
		t    *NodeTables
		want bool
	}{
		{"hidden wrapper that carries a field", withWrapper, nt(FieldEntry{FieldID: 3, ChildIndex: 0}), true},
		{"hidden wrapper without a field", withWrapper, nt(FieldEntry{FieldID: 3, ChildIndex: 1}), false},
		{"no hidden node, a field on a visible child", flat, nt(FieldEntry{FieldID: 3, ChildIndex: 0}), false},
	}
	for _, c := range cases {
		r := NewNodeReader(&p.Store, c.t)
		kids, hidden := r.ChildrenHidden(r.RootNode(c.root), nil)
		if hidden != c.want || len(kids) != 2 {
			t.Errorf("%s: hidden %v with %d children; want %v with 2", c.name, hidden, len(kids), c.want)
		}
	}
}

// A node with more children than a child page holds keeps its child list on a page of its own; every
// index reads the right child there.
func TestWideNodeUsesALargeListAndReadsEveryIndex(t *testing.T) {
	p := nodeTestParser(t, namedTestMeta(), nil)
	const n = 5000
	kids := make([]Handle, n)
	for i := range kids {
		kids[i] = p.newLeaf(1, Length{}, Length{bytes: uint32(i%200) + 1, col: uint32(i%200) + 1}, 0, 0, false, false, false)
	}
	root := p.newNode(5, kids, 0)
	r := NewNodeReader(&p.Store, &NodeTables{Base: p.t, SuperBit: make([]uint32, 16)})
	rn := r.RootNode(root)
	list, count := r.S.ChildSlots(root)
	if count != n || !LargeSlot(list) {
		t.Fatalf("setup: %d physical children, large list %v; want %d and true", count, LargeSlot(list), n)
	}
	if got := r.ChildCount(rn); got != n {
		t.Fatalf("ChildCount = %d, want %d", got, n)
	}
	all, _ := r.ChildrenHidden(rn, nil)
	if len(all) != n {
		t.Fatalf("Children returned %d nodes", len(all))
	}
	for i := uint32(0); i < n; i++ {
		c, ok := r.Child(rn, i)
		if !ok || c != all[i] || c.Ordinal != i || r.S.ChildHandle(list, count, i) != kids[i] {
			t.Fatalf("index %d: found %v, equal to Children %v, ordinal %d", i, ok, c == all[i], c.Ordinal)
		}
		if nc, ok := r.NamedChild(rn, i); !ok || nc != c {
			t.Fatalf("NamedChild(%d) differs from Child(%d)", i, i)
		}
	}
	if _, ok := r.Child(rn, n); ok {
		t.Fatal("Child(count) found a node")
	}
}

// An inline leaf is a value: two equal leaves have one handle. A field on the
// second slot must name the second child, not the first.
func TestFieldPathKeepsThePositionOfEqualHandles(t *testing.T) {
	meta := make([]SymbolMeta, 16)
	meta[1] = SymbolMeta{Visible: true, Named: true}
	meta[5] = SymbolMeta{Visible: true, Named: true}
	p := nodeTestParser(t, meta, nil)
	a, b := nodeLeaf(p, 1), nodeLeaf(p, 1)
	if a != b || a&1 == 0 {
		t.Fatalf("setup: the leaves are not equal inline handles (%#x, %#x)", a, b)
	}
	root := p.newNode(5, []Handle{a, b}, 1)
	r := fieldTestReader(p, [][2]uint16{{}, {0, 1}}, []FieldEntry{{FieldID: 4, ChildIndex: 1}})
	path, ok := r.FieldPath(r.RootNode(root), 4)
	if !ok || len(path) != 1 || path[0] != 1 {
		t.Fatalf("FieldPath = %v, %v; want [1]", path, ok)
	}
}

// A field inherited through 25,000 hidden levels is found (the conversion's
// depth limit is 20,000).
func TestFieldPathHasNoDepthLimit(t *testing.T) {
	meta := make([]SymbolMeta, 16)
	meta[1] = SymbolMeta{Visible: true, Named: true}
	meta[5] = SymbolMeta{Visible: true, Named: true}
	p := nodeTestParser(t, meta, nil)
	h := p.newNode(6, []Handle{nodeLeaf(p, 1)}, 3) // production 3: field 4 on child 0, not inherited
	const depth = 25000
	for i := 0; i < depth; i++ {
		h = p.newNode(6, []Handle{h}, 2) // production 2: field 4 on child 0, inherited
	}
	root := p.newNode(5, []Handle{h}, 2)
	r := fieldTestReader(p, [][2]uint16{{}, {}, {0, 1}, {1, 1}}, []FieldEntry{{FieldID: 4, ChildIndex: 0, Inherited: true}, {FieldID: 4, ChildIndex: 0}})
	path, ok := r.FieldPath(r.RootNode(root), 4)
	if !ok || len(path) != 1 || path[0] != 0 {
		t.Fatalf("FieldPath = %v, %v; want [0]", path, ok)
	}
}

// NamedChild reports a quirk when C's numbering can differ from the named
// visible children in sequence: an anonymous visible child that holds named children.
func TestNamedChildQuirkFlag(t *testing.T) {
	meta := make([]SymbolMeta, 16)
	for _, s := range []int{1, 3, 4, 5} {
		meta[s] = SymbolMeta{Visible: true, Named: true}
	}
	meta[2] = SymbolMeta{Visible: true}
	p := nodeTestParser(t, meta, nil)
	a := p.newNode(2, []Handle{nodeLeaf(p, 3)}, 0)
	root := p.newNode(5, []Handle{nodeLeaf(p, 1), a, nodeLeaf(p, 4)}, 0)
	r := NewNodeReader(&p.Store, &NodeTables{Base: p.t, SuperBit: make([]uint32, 16)})
	rn := r.RootNode(root)
	if _, ok, quirk := r.NamedChildChecked(rn, 0); !ok || quirk {
		t.Errorf("NamedChildChecked(0): found %v, quirk %v; want a plain hit", ok, quirk)
	}
	for i := uint32(1); i < 4; i++ {
		_, _, quirk := r.NamedChildChecked(rn, i)
		if !quirk {
			t.Errorf("NamedChildChecked(%d): no quirk reported", i)
		}
	}
	plain := p.newNode(5, []Handle{nodeLeaf(p, 1), nodeLeaf(p, 4)}, 0)
	pn := r.RootNode(plain)
	if c, ok, quirk := r.NamedChildChecked(pn, 1); !ok || quirk || r.Symbol(c) != 4 {
		t.Errorf("plain: found %v quirk %v", ok, quirk)
	}
}

// C continues with the next candidate when a candidate has no visible children
// (C/node.c:603, :658): raw children [H, V], H hidden around a hidden leaf, V visible, the
// field on both slots. The search must reach V.
func TestFieldPathAdvancesPastACandidateWithNoVisibleChildren(t *testing.T) {
	meta := make([]SymbolMeta, 16)
	meta[1] = SymbolMeta{Visible: true, Named: true}
	meta[5] = SymbolMeta{Visible: true, Named: true}
	p := nodeTestParser(t, meta, nil)
	h := p.newNode(6, []Handle{nodeLeaf(p, 7)}, 0) // hidden, no visible child
	root := p.newNode(5, []Handle{h, nodeLeaf(p, 1)}, 1)
	r := fieldTestReader(p, [][2]uint16{{}, {0, 2}}, []FieldEntry{{FieldID: 4, ChildIndex: 0}, {FieldID: 4, ChildIndex: 1}})
	rn := r.RootNode(root)
	if got := r.ChildCount(rn); got != 1 {
		t.Fatalf("setup: %d visible children, want 1", got)
	}
	path, ok := r.FieldPath(rn, 4)
	if !ok || len(path) != 1 || path[0] != 0 {
		t.Fatalf("FieldPath = %v, %v; want [0], the visible child V", path, ok)
	}
}

func TestWalkVisibleMatchesChildrenAndZeroAllocs(t *testing.T) {
	meta := namedTestMeta()
	p := nodeTestParser(t, meta, [][]Symbol{nil, {0, 4}}) // prod 1 aliases structural child 1 to symbol 4
	inner := p.newNode(3, []Handle{nodeLeaf(p, 1)}, 0)
	hidden := p.newNode(6, []Handle{inner, nodeLeaf(p, 7)}, 1) // child 1 is hidden symbol 7 aliased to visible 4
	root := p.newNode(5, []Handle{hidden, nodeLeaf(p, 2)}, 0)
	r := NewNodeReader(&p.Store, &NodeTables{Base: p.t, SuperBit: make([]uint32, 16)})
	rn := r.RootNode(root)

	type item struct {
		sym   Symbol
		start uint32
		end   uint32
		depth int
	}
	var want []item
	var collect func(n Node, depth int)
	collect = func(n Node, depth int) {
		want = append(want, item{sym: r.Symbol(n), start: r.StartByte(n), end: r.EndByte(n), depth: depth})
		for _, c := range r.Children(n, nil) {
			collect(c, depth+1)
		}
	}
	collect(rn, 0)

	var got []item
	r.WalkVisible(rn, func(n Node, depth int) bool {
		got = append(got, item{sym: r.Symbol(n), start: r.StartByte(n), end: r.EndByte(n), depth: depth})
		return true
	})
	if len(got) != len(want) {
		t.Fatalf("WalkVisible len=%d, want %d (%v vs %v)", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("WalkVisible[%d]=%v, want %v", i, got[i], want[i])
		}
	}

	// Returning false skips descendants of symbol 3 (inner), still visiting its siblings.
	var pruned []Symbol
	r.WalkVisible(rn, func(n Node, _ int) bool {
		sym := r.Symbol(n)
		pruned = append(pruned, sym)
		return sym != 3
	})
	wantPruned := []Symbol{5, 3, 4, 2}
	if len(pruned) != len(wantPruned) {
		t.Fatalf("pruned=%v, want %v", pruned, wantPruned)
	}
	for i := range wantPruned {
		if pruned[i] != wantPruned[i] {
			t.Fatalf("pruned[%d]=%d, want %d", i, pruned[i], wantPruned[i])
		}
	}

	count := 0
	if allocs := testing.AllocsPerRun(50, func() {
		count = 0
		r.WalkVisible(rn, func(n Node, _ int) bool {
			count++
			return true
		})
	}); allocs != 0 {
		t.Fatalf("WalkVisible allocated %v times per run; want 0", allocs)
	}
	if count != len(want) {
		t.Fatalf("WalkVisible visited %d nodes, want %d", count, len(want))
	}
}

func TestChildByFieldIDMatchesFieldPathAndZeroAllocs(t *testing.T) {
	meta := make([]SymbolMeta, 16)
	meta[1] = SymbolMeta{Visible: true, Named: true}
	meta[5] = SymbolMeta{Visible: true, Named: true}
	p := nodeTestParser(t, meta, nil)

	// 1. Direct non-inherited field on second equal inline handle: must match FieldPath+Child with 0 allocs.
	a, b := nodeLeaf(p, 1), nodeLeaf(p, 1)
	rootDirect := p.newNode(5, []Handle{a, b}, 1)
	rDirect := fieldTestReader(p, [][2]uint16{{}, {0, 1}}, []FieldEntry{{FieldID: 4, ChildIndex: 1}})
	rnDirect := rDirect.RootNode(rootDirect)
	gotDirect, okDirect := rDirect.ChildByFieldID(rnDirect, 4)
	if !okDirect {
		t.Fatal("ChildByFieldID direct returned false")
	}
	pathDirect, okPath := rDirect.FieldPath(rnDirect, 4)
	if !okPath || len(pathDirect) != 1 {
		t.Fatalf("FieldPath direct = %v, %v", pathDirect, okPath)
	}
	wantDirect, _ := rDirect.Child(rnDirect, uint32(pathDirect[0]))
	if gotDirect != wantDirect {
		t.Fatalf("ChildByFieldID direct = %+v, want %+v", gotDirect, wantDirect)
	}
	if allocs := testing.AllocsPerRun(50, func() {
		_, _ = rDirect.ChildByFieldID(rnDirect, 4)
		_, _ = rDirect.ChildByFieldID(rnDirect, 9)
	}); allocs != 0 {
		t.Fatalf("ChildByFieldID direct/miss allocated %v times per run; want 0", allocs)
	}

	// 2. Hidden empty first candidate advancing to second visible candidate.
	emptyHidden := p.newNode(6, []Handle{nodeLeaf(p, 7)}, 0)
	rootAdvance := p.newNode(5, []Handle{emptyHidden, nodeLeaf(p, 1)}, 1)
	rAdvance := fieldTestReader(p, [][2]uint16{{}, {0, 2}}, []FieldEntry{{FieldID: 4, ChildIndex: 0}, {FieldID: 4, ChildIndex: 1}})
	rnAdvance := rAdvance.RootNode(rootAdvance)
	gotAdv, okAdv := rAdvance.ChildByFieldID(rnAdvance, 4)
	pathAdv, okPathAdv := rAdvance.FieldPath(rnAdvance, 4)
	if !okAdv || !okPathAdv || len(pathAdv) != 1 {
		t.Fatalf("advance: got=%v path=%v,%v", okAdv, pathAdv, okPathAdv)
	}
	wantAdv, _ := rAdvance.Child(rnAdvance, uint32(pathAdv[0]))
	if gotAdv != wantAdv {
		t.Fatalf("ChildByFieldID advance = %+v, want %+v", gotAdv, wantAdv)
	}

	// 3. Inherited field through hidden wrapper.
	inner := p.newNode(6, []Handle{nodeLeaf(p, 1)}, 3)
	rootInh := p.newNode(5, []Handle{inner}, 2)
	rInh := fieldTestReader(p, [][2]uint16{{}, {}, {0, 1}, {1, 1}}, []FieldEntry{{FieldID: 4, ChildIndex: 0, Inherited: true}, {FieldID: 4, ChildIndex: 0}})
	rnInh := rInh.RootNode(rootInh)
	gotInh, okInh := rInh.ChildByFieldID(rnInh, 4)
	pathInh, okPathInh := rInh.FieldPath(rnInh, 4)
	if !okInh || !okPathInh || len(pathInh) != 1 {
		t.Fatalf("inherited: got=%v path=%v,%v", okInh, pathInh, okPathInh)
	}
	wantInh, _ := rInh.Child(rnInh, uint32(pathInh[0]))
	if gotInh != wantInh {
		t.Fatalf("ChildByFieldID inherited = %+v, want %+v", gotInh, wantInh)
	}
}

func fieldTestReader(p *Parser, slices [][2]uint16, entries []FieldEntry) NodeReader {
	return NewNodeReader(&p.Store, &NodeTables{Base: p.t, FieldSlices: slices, FieldEntries: entries, SuperBit: make([]uint32, 16)})
}

func TestNodeReaderChildrenHiddenFieldSliceUint16Boundary(t *testing.T) {
	meta := make([]SymbolMeta, 8)
	meta[1] = SymbolMeta{Visible: true, Named: true}
	meta[5] = SymbolMeta{Visible: true, Named: true}
	p := nodeTestParser(t, meta, nil)

	a, b := nodeLeaf(p, 1), nodeLeaf(p, 1)
	root := p.newNode(5, []Handle{a, b}, 1)

	entries := make([]FieldEntry, 65536)
	entries[65535] = FieldEntry{FieldID: 7, ChildIndex: 1}
	r := fieldTestReader(p, [][2]uint16{{}, {65535, 1}}, entries)
	rn := r.RootNode(root)

	kids, hidden := r.ChildrenHidden(rn, nil)
	if hidden {
		t.Fatalf("ChildrenHidden hidden = true, want false")
	}
	if len(kids) != 2 {
		t.Fatalf("ChildrenHidden len = %d, want 2", len(kids))
	}
	if kids[0].Field != 0 || kids[1].Field != 7 || kids[1].CField != 7 {
		t.Fatalf("ChildrenHidden fields = (%d, %d/%d), want (0, 7/7)", kids[0].Field, kids[1].Field, kids[1].CField)
	}
	got, ok := r.ChildByFieldID(rn, 7)
	if !ok || got != kids[1] {
		t.Fatalf("ChildByFieldID(7) = (%+v, %v), want (%+v, true)", got, ok, kids[1])
	}
}
