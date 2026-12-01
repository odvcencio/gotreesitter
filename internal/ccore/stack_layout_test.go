package ccore

import (
	"bytes"
	"strings"
	"testing"
	"unsafe"
)

func TestStackLayoutCompact(t *testing.T) {
	if got := unsafe.Sizeof(stackLink{}); got != 16 {
		t.Fatalf("unsafe.Sizeof(stackLink{}) = %d, want 16", got)
	}
	if got := unsafe.Sizeof(stackNode{}); got != 48 {
		t.Fatalf("unsafe.Sizeof(stackNode{}) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(stackHead{}); got != 56 {
		t.Fatalf("unsafe.Sizeof(stackHead{}) = %d, want 56", got)
	}
	if got := unsafe.Sizeof(rec{}); got != 64 {
		t.Fatalf("unsafe.Sizeof(rec{}) = %d, want 64", got)
	}
	if got := unsafe.Sizeof(recMeta{}); got != 6 {
		t.Fatalf("unsafe.Sizeof(recMeta{}) = %d, want 6", got)
	}
	if got := unsafe.Sizeof(recSidePage{}); got != recPageLen*(4+6) {
		t.Fatalf("unsafe.Sizeof(recSidePage{}) = %d, want %d", got, recPageLen*(4+6))
	}
	if got := unsafe.Sizeof(lexState{}); got != 24 {
		t.Fatalf("unsafe.Sizeof(lexState{}) = %d, want 24", got)
	}
}

func TestStackOverflowPoolLifecycle(t *testing.T) {
	p := newTestParser(t)
	base := p.nodeNew(-1, 0, false, 1)
	p.nodes[base].refCount++

	prevs := make([]int32, maxLinkCount)
	subs := make([]Handle, maxLinkCount)
	for i := 0; i < maxLinkCount; i++ {
		subs[i] = p.newLeaf(Symbol(i+1), Length{}, Length{bytes: uint32(i + 1), col: uint32(i + 1)}, 0, uint16(i+1), false, false, false)
		prevs[i] = p.nodeNew(base, subs[i], i%2 == 1, uint16(i+2))
	}

	// Build a node with link 0 inline, then add links 1..maxLinkCount-1 via the overflow pool.
	head := p.nodeNew(prevs[0], subs[0], false, 20)
	if p.nodes[head].extraLinks != 0 || len(p.linkPool) != 0 {
		t.Fatalf("single-link node allocated overflow: extraLinks=%d pool=%d", p.nodes[head].extraLinks, len(p.linkPool))
	}
	for i := 1; i < maxLinkCount; i++ {
		p.addLink(head, stackLink{sub: subs[i], node: prevs[i], pending: i%2 == 1})
	}
	if got := p.nodes[head].linkCount; got != maxLinkCount {
		t.Fatalf("linkCount = %d, want %d", got, maxLinkCount)
	}
	if len(p.linkPool) != 1 || p.nodes[head].extraLinks != 1 {
		t.Fatalf("expected 1 overflow slot, got pool=%d extraLinks=%d", len(p.linkPool), p.nodes[head].extraLinks)
	}
	for i := 0; i < maxLinkCount; i++ {
		got := p.nodeLink(head, i)
		wantPend := i > 0 && i%2 == 1
		if got.node != prevs[i] || got.sub != subs[i] || got.pending != wantPend {
			t.Fatalf("link[%d] = %+v, want node=%d sub=%d pend=%v", i, got, prevs[i], subs[i], wantPend)
		}
	}

	// Releasing head frees the overflow slot into linkFree and drops child refs.
	p.nodeRelease(head)
	if len(p.linkFree) != 1 {
		t.Fatalf("linkFree len = %d after release, want 1", len(p.linkFree))
	}

	// A second multi-link node reuses the freed overflow slot without growing linkPool.
	head2 := p.nodeNew(prevs[0], subs[0], false, 21)
	p.addLink(head2, stackLink{sub: subs[1], node: prevs[1], pending: true})
	if len(p.linkPool) != 1 || len(p.linkFree) != 0 {
		t.Fatalf("expected overflow reuse: pool=%d free=%d", len(p.linkPool), len(p.linkFree))
	}
	if p.bufferBytes() < cap(p.nodes)*stackNodeBytes+cap(p.linkPool)*linkOverflowBytes {
		t.Fatalf("bufferBytes=%d does not account for linkPool", p.bufferBytes())
	}
	p.clearHandles()
	if len(p.linkPool) != 0 || len(p.linkFree) != 0 {
		t.Fatalf("clearHandles did not clear linkPool/linkFree: %d/%d", len(p.linkPool), len(p.linkFree))
	}
}

func TestSubtreeEditStackAndHeapFallback(t *testing.T) {
	tb := linTables(t)
	tb.BuildAscii()
	p, err := NewParser(Config{Tables: tb})
	if err != nil {
		t.Fatal(err)
	}
	// Deeply nested JSON (>70 levels) exceeds both [64]entry stack and [64]Handle created buffers.
	const depth = 80
	src := []byte(strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth))
	tr, stop := p.Parse(src)
	if tr == nil || stop != "" {
		t.Fatalf("deep parse failed: %q", stop)
	}
	defer tr.Release()

	pos := bytes.IndexByte(src, '1')
	src2 := append([]byte(nil), src...)
	src2[pos] = '2'
	tr.Edit(Edit{
		StartByte: uint32(pos), OldEndByte: uint32(pos + 1), NewEndByte: uint32(pos + 1),
		StartCol: uint32(pos), OldEndCol: uint32(pos + 1), NewEndCol: uint32(pos + 1),
	})
	if tr.LastEditRecords() <= 64 {
		t.Fatalf("expected >64 edited records to exercise heap fallback, got %d", tr.LastEditRecords())
	}
	nt, stop := p.ParseWith(src2, tr)
	if nt == nil || stop != "" {
		t.Fatalf("deep reparse failed: %q", stop)
	}
	defer nt.Release()
	fresh, stop := p.Parse(src2)
	if fresh == nil || stop != "" {
		t.Fatalf("deep fresh parse failed: %q", stop)
	}
	defer fresh.Release()
	if p.Digest(nt) != p.Digest(fresh) {
		t.Fatalf("deep incremental digest mismatch")
	}

	// Shallow edit in steady state should allocate zero objects inside Tree.Edit.
	shallow := []byte(`{"a":[1,2,3,4],"b":{"c":10,"d":20}}`)
	st, stop := p.Parse(shallow)
	if st == nil || stop != "" {
		t.Fatalf("shallow parse failed: %q", stop)
	}
	defer st.Release()
	// Warm edit page and pending buffer.
	editPos := uint32(bytes.IndexByte(shallow, '2'))
	e := Edit{StartByte: editPos, OldEndByte: editPos + 1, NewEndByte: editPos + 1, StartCol: editPos, OldEndCol: editPos + 1, NewEndCol: editPos + 1}
	st.Edit(e)
	nt2, _ := p.ParseWith(shallow, st)
	st.Release()
	st = nt2
	// Second edit on warm store: Tree.Edit itself allocates nothing.
	allocs := testing.AllocsPerRun(50, func() {
		st.Edit(e)
	})
	if allocs != 0 {
		t.Fatalf("steady-state Tree.Edit allocated %v objects/op, want 0", allocs)
	}
	st.Release()
}

func TestNodeNewInlineLeafMatchesAccessors(t *testing.T) {
	p := newTestParser(t)
	base := p.nodeNew(-1, 0, false, 1)
	p.nodes[base].position = Length{bytes: 10, row: 2, col: 4}
	p.nodes[base].errorCost = 17
	p.nodes[base].nodeCount = 3
	p.nodes[base].dynPrec = 5

	cases := []struct {
		name    string
		pad     Length
		sz      Length
		visible bool
		missing bool
	}{
		{"same_line_visible", Length{bytes: 2, row: 0, col: 2}, Length{bytes: 5, col: 5}, true, false},
		{"newline_pad_visible", Length{bytes: 4, row: 2, col: 3}, Length{bytes: 6, col: 6}, true, false},
		{"same_line_hidden", Length{bytes: 1, row: 0, col: 1}, Length{bytes: 3, col: 3}, false, false},
		{"newline_pad_missing", Length{bytes: 3, row: 1, col: 2}, Length{bytes: 0, col: 0}, true, true},
	}
	for _, tc := range cases {
		sym := Symbol(3)
		if !tc.visible {
			sym = Symbol(0)
		}
		h := p.newLeaf(sym, tc.pad, tc.sz, 1, 7, false, false, false)
		if tc.missing {
			h |= Handle(inlMissing)
		}
		if h&1 == 0 {
			t.Fatalf("%s: expected inline handle, got heap %#x", tc.name, h)
		}
		id := p.nodeNew(base, h, false, 9)
		got := p.nodes[id]
		wantPos := lenAdd(p.nodes[base].position, p.totalSize(h))
		wantErr := p.nodes[base].errorCost + p.errorCost(h)
		wantCnt := p.nodes[base].nodeCount + p.subtreeNodeCount(h)
		wantDyn := p.nodes[base].dynPrec + p.dynPrec(h)
		if got.position != wantPos || got.errorCost != wantErr || got.nodeCount != wantCnt || got.dynPrec != wantDyn {
			t.Fatalf("%s: got (pos=%+v err=%d cnt=%d dyn=%d), want (%+v %d %d %d)",
				tc.name, got.position, got.errorCost, got.nodeCount, got.dynPrec, wantPos, wantErr, wantCnt, wantDyn)
		}
	}
}
