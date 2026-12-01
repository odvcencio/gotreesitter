package ccore

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"testing"
)

// Differential tests of the linear reduction: each case builds two parsers with
// the same stack, runs one complete reduction (and the caller's renumber) with the
// general path on one and the linear path on the other, and compares the records,
// the child lists, the version numbering, every head field, the stack graph with
// its reference counts, and the free list.

func linTables(t *testing.T) *Tables {
	t.Helper()
	raw, err := os.ReadFile("testdata/tables/json.json")
	if err != nil {
		t.Fatal(err)
	}
	tb := &Tables{}
	if err := json.Unmarshal(raw, tb); err != nil {
		t.Fatal(err)
	}
	return tb
}

type linItem struct {
	kind  string // leaf, extra, pending, error, prec, null
	state uint16
}

type linCase struct {
	name     string
	items    []linItem
	count    uint32
	dynPrec  int32
	fragile  bool
	wantFast bool
	setup    func(p *Parser) // applied to both parsers after the stack is built
}

func linBuild(t *testing.T, tb *Tables, items []linItem) *Parser {
	p := &Parser{t: tb} // the store replaced the arena: each parser gets a store of its own, as newTestParser makes it
	p.Store = newStoreCore().view()
	p.beginParse(true)
	base := p.nodeNew(-1, 0, false, 1)
	p.nodes[base].refCount++
	p.heads = append(p.heads, stackHead{node: base, status: headActive})
	tok := Symbol(3)
	leaf := func() Handle {
		return p.newLeaf(tok, Length{bytes: 1, col: 1}, Length{bytes: 2, col: 2}, 1, 2, false, false, false)
	}
	for i, it := range items {
		switch it.kind {
		case "leaf":
			p.push(0, leaf(), false, it.state)
		case "extra":
			p.push(0, p.setExtra(leaf(), true), false, it.state)
		case "pending":
			p.push(0, p.newNode(Symbol(tb.TokenCount), []Handle{leaf(), leaf()}, 0), true, it.state)
		case "error":
			p.push(0, p.newNode(symError, []Handle{leaf()}, 0), false, it.state)
		case "prec":
			h := p.newNode(Symbol(tb.TokenCount), []Handle{leaf()}, 0)
			p.rec(h).dynamicPrecedence = 7
			p.push(0, h, false, it.state)
		case "null":
			p.push(0, 0, false, it.state)
		default:
			t.Fatalf("item %d: kind %q", i, it.kind)
		}
	}
	return p
}

// linNodeSig is the structure under a stack node, with reference counts.
func linGraph(p *Parser, id int32, seen map[int32]bool, out *[]string) {
	if id < 0 || seen[id] {
		return
	}
	seen[id] = true
	n := p.nodes[id]
	s := fmt.Sprintf("st=%d pos=%v cost=%d cnt=%d dyn=%d ref=%d lc=%d", n.state, n.position, n.errorCost, n.nodeCount, n.dynPrec, n.refCount, n.linkCount)
	for i := 0; i < int(n.linkCount); i++ {
		l := p.nodeLink(id, i)
		s += fmt.Sprintf(" [sub=%d pend=%t]", l.sub, l.pending)
	}
	*out = append(*out, s)
	for i := 0; i < int(n.linkCount); i++ {
		linGraph(p, p.nodeLink(id, i).node, seen, out)
	}
}

func linCompare(t *testing.T, name string, a, b *Parser, rvA, rvB int) {
	t.Helper()
	if rvA != rvB {
		t.Fatalf("%s: return value %d (general) against %d (linear)", name, rvA, rvB)
	}
	// Pages come from a pool and are not cleared, so only the part a parse wrote is compared:
	// the record slots below the watermark, their reference words, and the child lists below the cursor.
	wa, wb := int(a.recWatermark()), int(b.recWatermark())
	if wa != wb {
		t.Fatalf("%s: %d records against %d", name, wa, wb)
	}
	for i := 0; i < wa; i++ {
		if !reflect.DeepEqual(*a.recAt(uint32(i)), *b.recAt(uint32(i))) || *a.recMetaAt(uint32(i)) != *b.recMetaAt(uint32(i)) {
			t.Fatalf("%s: subtree record %d differs: %+v against %+v", name, i, *a.recAt(uint32(i)), *b.recAt(uint32(i)))
		}
		if a.refs[i>>recShift].refs[i&recMask] != b.refs[i>>recShift].refs[i&recMask] {
			t.Fatalf("%s: reference word of record %d differs", name, i)
		}
	}
	// the child list of each record (the gaps that size classes leave in a page are not written)
	for i := 1; i < wa; i++ {
		ra, rb := a.recAt(uint32(i)), b.recAt(uint32(i))
		if ra.childCount == 0 {
			continue
		}
		if !reflect.DeepEqual(a.kidSpan(ra.childrenStart, ra.childCount), b.kidSpan(rb.childrenStart, rb.childCount)) {
			t.Fatalf("%s: child list of record %d differs", name, i)
		}
	}
	if len(a.heads) != len(b.heads) {
		t.Fatalf("%s: %d heads against %d", name, len(a.heads), len(b.heads))
	}
	for i := range a.heads {
		ha, hb := a.heads[i], b.heads[i]
		if ha.status != hb.status || ha.nodeCountAtLastError != hb.nodeCountAtLastError || ha.lastExternal != hb.lastExternal ||
			ha.lookaheadWhenPaused != hb.lookaheadWhenPaused || !reflect.DeepEqual(ha.summary, hb.summary) {
			t.Fatalf("%s: head %d differs: %+v against %+v", name, i, ha, hb)
		}
		var ga, gb []string
		linGraph(a, ha.node, map[int32]bool{}, &ga)
		linGraph(b, hb.node, map[int32]bool{}, &gb)
		if !reflect.DeepEqual(ga, gb) {
			t.Fatalf("%s: stack graph of head %d differs:\n general %v\n linear  %v", name, i, ga, gb)
		}
	}
	fa, fb := append([]int32(nil), a.free...), append([]int32(nil), b.free...)
	sort.Slice(fa, func(i, j int) bool { return fa[i] < fa[j] })
	sort.Slice(fb, func(i, j int) bool { return fb[i] < fb[j] })
	if len(a.nodes) != len(b.nodes) || !reflect.DeepEqual(fa, fb) {
		t.Fatalf("%s: stack node arena differs: %d nodes, free %v against %d nodes, free %v", name, len(a.nodes), fa, len(b.nodes), fb)
	}
}

func TestLinearReductionMatchesGeneral(t *testing.T) {
	tb := linTables(t)
	nt := Symbol(tb.TokenCount)
	L := func(s uint16) linItem { return linItem{"leaf", s} }
	cases := []linCase{
		{name: "plain", items: []linItem{L(2), L(3), L(4)}, count: 2, wantFast: true},
		{name: "fragile repeat", items: []linItem{L(2), L(3), L(4)}, count: 2, fragile: true, wantFast: true},
		{name: "trailing extras", items: []linItem{L(2), {"extra", 3}, L(4), {"extra", 5}, {"extra", 6}}, count: 2, wantFast: true},
		{name: "pop ends at the base node", items: []linItem{L(2), L(3)}, count: 2, wantFast: true},
		{name: "pop reaches the base early", items: []linItem{L(2)}, count: 3},
		{name: "pending link", items: []linItem{L(2), {"pending", 3}}, count: 2, wantFast: true},
		{name: "nonzero error cost", items: []linItem{L(2), {"error", 3}, L(4)}, count: 2, wantFast: true},
		{name: "dynamic precedence", items: []linItem{L(2), {"prec", 3}, L(4)}, count: 2, dynPrec: 3, wantFast: true},
		{name: "fragile", items: []linItem{L(2), L(3), L(4)}, count: 2, fragile: true, wantFast: true},
		{name: "child count 0", items: []linItem{L(2), L(3)}, count: 0},
		{name: "null marker link", items: []linItem{L(2), {"null", 3}, L(4)}, count: 3},
		{name: "second head halted", items: []linItem{L(2), L(3), L(4)}, count: 2, setup: func(p *Parser) {
			p.nodeRetain(p.heads[0].node)
			p.heads = append(p.heads, stackHead{node: p.heads[0].node, status: headHalted})
		}},
		{name: "last external and error mark on the head", items: []linItem{L(2), L(3), L(4)}, count: 2, wantFast: true, setup: func(p *Parser) {
			p.heads[0].lastExternal = p.newLeaf(Symbol(4), Length{bytes: 1}, Length{bytes: 1}, 0, 2, false, true, false)
			p.heads[0].nodeCountAtLastError = 1
		}},
		{name: "sole paused head", items: []linItem{L(2), L(3), L(4)}, count: 2, wantFast: true, setup: func(p *Parser) {
			p.heads[0].status = headPaused
		}},
		{name: "branching node on the walk", items: []linItem{L(2), L(3), L(4)}, count: 3, setup: func(p *Parser) {
			top := p.heads[0].node
			mid := p.nodes[top].link0Node
			other := p.nodes[mid].link0Node
			p.addLink(mid, stackLink{node: other, sub: p.newLeaf(Symbol(5), Length{bytes: 1}, Length{bytes: 1}, 0, 2, false, false, false)})
		}},
	}
	for _, c := range cases {
		a, b := linBuild(t, tb, c.items), linBuild(t, tb, c.items)
		if c.setup != nil {
			c.setup(a)
			c.setup(b)
		}
		a.noLinear = true
		run := func(p *Parser) int {
			rv := p.reduce(0, nt, c.count, c.dynPrec, 0, c.fragile, false)
			if rv >= 0 {
				p.renumber(rv, 0) // as advance does
			}
			return rv
		}
		rvA, rvB := run(a), run(b)
		linCompare(t, c.name, a, b, rvA, rvB)
		if got := b.FastReductions(); (got == 1) != c.wantFast || got > 1 {
			t.Fatalf("%s: %d fast reductions, want fast=%t", c.name, got, c.wantFast)
		}
		if a.FastReductions() != 0 {
			t.Fatalf("%s: the general parser took the fast path", c.name)
		}
	}
}

func TestLinearReductionInPlaceMatchesGeneral(t *testing.T) {
	tb := linTables(t)
	nt := Symbol(tb.TokenCount)
	L := func(s uint16) linItem { return linItem{"leaf", s} }
	many := make([]linItem, 20)
	for i := range many {
		many[i] = L(uint16(2 + i%3))
	}
	cases := []linCase{
		{name: "plain", items: []linItem{L(2), L(3), L(4)}, count: 2, wantFast: true},
		{name: "count 1 in-place reuse", items: []linItem{L(2), L(3), L(4)}, count: 1, wantFast: true},
		{name: "fragile repeat", items: []linItem{L(2), L(3), L(4)}, count: 2, fragile: true, wantFast: true},
		{name: "trailing extras", items: []linItem{L(2), {"extra", 3}, L(4), {"extra", 5}, {"extra", 6}}, count: 2, wantFast: true},
		{name: "pop ends at base", items: []linItem{L(2), L(3)}, count: 2, wantFast: true},
		{name: "overflow stack buf (>16)", items: many, count: 19, wantFast: true},
		{name: "pending link", items: []linItem{L(2), {"pending", 3}}, count: 2, wantFast: true},
		{name: "nonzero error cost", items: []linItem{L(2), {"error", 3}, L(4)}, count: 2, wantFast: true},
		{name: "dynamic precedence", items: []linItem{L(2), {"prec", 3}, L(4)}, count: 2, dynPrec: 3, wantFast: true},
		{name: "child count 0 fallback", items: []linItem{L(2), L(3)}, count: 0, wantFast: false},
		{name: "null marker fallback", items: []linItem{L(2), {"null", 3}, L(4)}, count: 3, wantFast: false},
		{name: "shared oldHead node", items: []linItem{L(2), L(3), L(4)}, count: 2, wantFast: true, setup: func(p *Parser) {
			p.nodes[p.heads[0].node].refCount++
		}},
		{name: "shared mid-chain node", items: []linItem{L(2), L(3), L(4)}, count: 3, wantFast: true, setup: func(p *Parser) {
			mid := p.nodes[p.heads[0].node].link0Node
			p.nodes[mid].refCount++
		}},
		{name: "preserves head summary and lastExternal", items: []linItem{L(2), L(3), L(4)}, count: 2, wantFast: true, setup: func(p *Parser) {
			p.heads[0].lastExternal = p.newLeaf(Symbol(4), Length{bytes: 1}, Length{bytes: 1}, 0, 2, false, true, false)
			p.heads[0].nodeCountAtLastError = 1
			p.heads[0].summary = []summaryEntry{{state: 1, depth: 1}}
		}},
	}
	for _, c := range cases {
		a, b := linBuild(t, tb, c.items), linBuild(t, tb, c.items)
		if c.setup != nil {
			c.setup(a)
			c.setup(b)
		}
		a.noLinear = true
		rvA := a.reduce(0, nt, c.count, c.dynPrec, 0, c.fragile, false)
		if rvA >= 0 {
			a.renumber(rvA, 0)
		}
		ok := b.reduceLinearInPlace(nt, c.count, c.dynPrec, 0, c.fragile, false)
		if ok != c.wantFast {
			t.Fatalf("%s: reduceLinearInPlace ok=%t, want %t", c.name, ok, c.wantFast)
		}
		if !ok {
			rvB := b.reduce(0, nt, c.count, c.dynPrec, 0, c.fragile, false)
			if rvB >= 0 {
				b.renumber(rvB, 0)
			}
		}
		wa, wb := int(a.recWatermark()), int(b.recWatermark())
		if wa != wb {
			t.Fatalf("%s: %d records against %d", c.name, wa, wb)
		}
		for i := 0; i < wa; i++ {
			if !reflect.DeepEqual(*a.recAt(uint32(i)), *b.recAt(uint32(i))) {
				t.Fatalf("%s: subtree record %d differs", c.name, i)
			}
		}
		ha, hb := a.heads[0], b.heads[0]
		if ha.status != hb.status || ha.nodeCountAtLastError != hb.nodeCountAtLastError || ha.lastExternal != hb.lastExternal ||
			ha.lookaheadWhenPaused != hb.lookaheadWhenPaused || !reflect.DeepEqual(ha.summary, hb.summary) {
			t.Fatalf("%s: head 0 differs: %+v against %+v", c.name, ha, hb)
		}
		var ga, gb []string
		linGraph(a, ha.node, map[int32]bool{}, &ga)
		linGraph(b, hb.node, map[int32]bool{}, &gb)
		if !reflect.DeepEqual(ga, gb) {
			t.Fatalf("%s: stack graph differs:\n general %v\n inplace %v", c.name, ga, gb)
		}
		liveA := len(a.nodes) - len(a.free)
		liveB := len(b.nodes) - len(b.free)
		if liveA != liveB {
			t.Fatalf("%s: live stack nodes %d against %d", c.name, liveA, liveB)
		}
	}
}

func TestSinglePassBalanceMatchesFullWalk(t *testing.T) {
	tb := linTables(t)
	tb.Prepare()
	// Build a JSON array containing nested arrays to produce unbalanced repeat
	// spines AND nested same-symbol repeats inside visible children.
	var src []byte
	src = append(src, '[')
	for i := 0; i < 64; i++ {
		if i > 0 {
			src = append(src, ',')
		}
		if i%8 == 0 {
			src = append(src, '[')
			for j := 0; j < 20; j++ {
				if j > 0 {
					src = append(src, ',')
				}
				src = append(src, '1')
			}
			src = append(src, ']')
		} else {
			src = append(src, '0')
		}
	}
	src = append(src, ']')

	pFast, err := NewParser(Config{Tables: tb})
	if err != nil {
		t.Fatal(err)
	}
	tFast, stop := pFast.Parse(src)
	if stop != "" {
		t.Fatalf("fast balance stop: %s", stop)
	}
	defer tFast.Release()

	// Setting a no-op progress callback (returning false to continue) disables
	// the single-pass repeat-root fast path and forces the full-tree balance walk.
	pFull, err := NewParser(Config{Tables: tb})
	if err != nil {
		t.Fatal(err)
	}
	pFull.SetProgress(func(uint32, bool) bool { return false })
	tFull, stop := pFull.Parse(src)
	if stop != "" {
		t.Fatalf("full balance stop: %s", stop)
	}
	defer tFull.Release()

	if pFast.compressions == 0 {
		t.Fatalf("expected compressions > 0 on nested 64-element JSON array")
	}
	if pFast.compressions != pFull.compressions {
		t.Fatalf("compressions fast=%d != full=%d", pFast.compressions, pFull.compressions)
	}
	hFast, nFast := pFast.Records(tFast, nil)
	hFull, nFull := pFull.Records(tFull, nil)
	if hFast != hFull || nFast != nFull {
		t.Fatalf("Records mismatch: fast=(%x, %d) != full=(%x, %d)", hFast, nFast, hFull, nFull)
	}
	if pFast.Digest(tFast) != pFull.Digest(tFull) {
		t.Fatalf("Digest mismatch between single-pass and full-walk balance")
	}
}

func TestIncrementalSinglePassBalanceMatchesFullWalk(t *testing.T) {
	tb := linTables(t)
	tb.Prepare()
	var src []byte
	src = append(src, '[')
	for i := 0; i < 96; i++ {
		if i > 0 {
			src = append(src, ',')
		}
		if i%12 == 0 {
			src = append(src, '[')
			for j := 0; j < 24; j++ {
				if j > 0 {
					src = append(src, ',')
				}
				src = append(src, '1')
			}
			src = append(src, ']')
		} else {
			src = append(src, '0')
		}
	}
	src = append(src, ']')
	nextSrc := append([]byte{'[', ' '}, src[1:]...)
	edit := Edit{StartByte: 1, OldEndByte: 1, NewEndByte: 2, StartCol: 1, OldEndCol: 1, NewEndCol: 2}

	for _, withLedger := range []bool{false, true} {
		name := "no_ledger"
		if withLedger {
			name = "with_ledger"
		}
		t.Run(name, func(t *testing.T) {
			pFast, err := NewParser(Config{Tables: tb})
			if err != nil {
				t.Fatal(err)
			}
			baseFast, stop := pFast.Parse(src)
			if stop != "" {
				t.Fatalf("baseFast: %s", stop)
			}
			defer baseFast.Release()
			edFast := baseFast.Copy()
			defer edFast.Release()
			edFast.Edit(edit)
			if withLedger {
				pFast.Ledger().SetPoll(func(int64, bool) bool { return true })
			}
			tFast, stop := pFast.ParseWith(nextSrc, edFast)
			if stop != "" {
				t.Fatalf("fast incr: %s", stop)
			}
			defer tFast.Release()

			pFull, err := NewParser(Config{Tables: tb})
			if err != nil {
				t.Fatal(err)
			}
			baseFull, stop := pFull.Parse(src)
			if stop != "" {
				t.Fatalf("baseFull: %s", stop)
			}
			defer baseFull.Release()
			edFull := baseFull.Copy()
			defer edFull.Release()
			edFull.Edit(edit)
			pFull.SetProgress(func(uint32, bool) bool { return false })
			if withLedger {
				pFull.Ledger().SetPoll(func(int64, bool) bool { return true })
			}
			tFull, stop := pFull.ParseWith(nextSrc, edFull)
			if stop != "" {
				t.Fatalf("full incr: %s", stop)
			}
			defer tFull.Release()

			if pFast.compressions == 0 {
				t.Fatal("expected compressions > 0")
			}
			if pFast.compressions != pFull.compressions {
				t.Fatalf("compressions fast=%d != full=%d", pFast.compressions, pFull.compressions)
			}
			hFast, nFast := pFast.Records(tFast, nil)
			hFull, nFull := pFull.Records(tFull, nil)
			if hFast != hFull || nFast != nFull {
				t.Fatalf("Records mismatch: fast=(%x, %d) != full=(%x, %d)", hFast, nFast, hFull, nFull)
			}
			if pFast.Digest(tFast) != pFull.Digest(tFull) {
				t.Fatalf("Digest mismatch between incremental single-pass and full-walk balance")
			}
		})
	}
}

func TestSummarizeKidsTwoHeapFastPathMatchesGeneral(t *testing.T) {
	// Include a non-empty all-zero Alias[0] row as real tree-sitter blobs have,
	// verifying aliasSeq(0) == nil (C/language.h:224) and the 2-child heap fast
	// path matches the general loop across flags, error costs, and ext flags.
	meta := make([]SymbolMeta, 16)
	meta[2] = SymbolMeta{Visible: true, Named: true}
	meta[3] = SymbolMeta{Visible: true, Named: false}
	meta[5] = SymbolMeta{Visible: false, Named: false}
	meta[6] = SymbolMeta{Visible: true, Named: true}
	alias := [][]Symbol{{0, 0, 0}, {0, 6}}
	tb := &Tables{Meta: meta, Alias: alias, TokenCount: 5}

	makeP := func(extActive bool) *Parser {
		p := &Parser{t: tb}
		p.Store = newStoreCore().view()
		p.beginParse(true)
		p.ext.active = extActive
		return p
	}
	for _, extActive := range []bool{false, true} {
		p := makeP(extActive)
		if seq := p.aliasSeq(0); seq != nil {
			t.Fatalf("aliasSeq(0) = %v, want nil", seq)
		}
		c0 := p.add(rec{
			padding: Length{bytes: 1, col: 1}, size: Length{bytes: 4, col: 4}, lookaheadBytes: 2,
			errorCost: 10, childCount: 1, visibleChildCount: 2, namedChildCount: 1,
			visibleDescendantCount: 3, dynamicPrecedence: 2, symbol: 5, parseState: 7,
			flags: heapFragileLeft | heapDependsOnColumn | heapHasExternalTokens, repeatDepth: 3,
		})
		*p.recMeta(c0) = recMeta{firstLeafSymbol: 2, firstLeafState: 9}
		c1 := p.add(rec{
			padding: Length{bytes: 2, row: 1, col: 1}, size: Length{bytes: 5, col: 5}, lookaheadBytes: 1,
			errorCost: 20, childCount: 0, symbol: 2, parseState: 11,
			flags: heapVisible | heapNamed | heapFragileRight | heapExternalStateChange, repeatDepth: 1,
		})
		// Fast path: productionID 0, 2 heap children.
		var fastRec, slowRec rec
		var fastMeta, slowMeta recMeta
		fastRec.symbol, slowRec.symbol = 5, 5
		fastRec.childCount, slowRec.childCount = 2, 2
		p.summarizeKids(&fastRec, &fastMeta, []Handle{c0, c1})

		// Force the general loop by using an empty-effect non-zero alias row {0, 0}.
		tbSlow := &Tables{Meta: meta, Alias: [][]Symbol{nil, {0, 0}}, TokenCount: 5}
		pSlow := &Parser{t: tbSlow, Store: p.Store}
		pSlow.ext.active = extActive
		slowMeta.productionID = 1
		pSlow.summarizeKids(&slowRec, &slowMeta, []Handle{c0, c1})
		slowMeta.productionID = 0

		if fastRec != slowRec || fastMeta != slowMeta {
			t.Fatalf("ext=%t: fast=(%+v, %+v) != slow=(%+v, %+v)", extActive, fastRec, fastMeta, slowRec, slowMeta)
		}
	}
}
