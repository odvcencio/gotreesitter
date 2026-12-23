package ccore

import (
	"slices"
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
	if got, want := unsafe.Sizeof(recSidePage{}), uintptr(recPageLen*(4+6)+recPageLen/64*24+8); got != want {
		t.Fatalf("unsafe.Sizeof(recSidePage{}) = %d, want %d", got, want)
	}
	if got := unsafe.Sizeof(lexState{}); got != 20 {
		t.Fatalf("unsafe.Sizeof(lexState{}) = %d, want 20", got)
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

// Both ways to edit a tree work with a plan that fits on the stack and with one
// that does not, and allocate nothing for the first.
func TestEditStackAndHeapFallback(t *testing.T) {
	tb := linTables(t)
	tb.BuildAscii()
	p, err := NewParser(Config{Tables: tb})
	if err != nil {
		t.Fatal(err)
	}
	const depth = editStepsOnStack + 16
	deep := strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth)
	const shallow = `{"a":[1,2,3,4],"b":{"c":10,"d":20}}`
	for name, edit := range map[string]func(*Tree, Edit){"in place": (*Tree).Edit, "by copy": EditByCopy} {
		t.Run(name, func(t *testing.T) {
			parse := func(src string, old *Tree) *Tree {
				t.Helper()
				tr, stop := p.ParseWith([]byte(src), old)
				if tr == nil || stop != "" {
					t.Fatalf("parse failed: %q", stop)
				}
				return tr
			}
			at := func(src, text string) Edit { // replaces one byte
				i := uint32(strings.Index(src, text))
				return Edit{StartByte: i, OldEndByte: i + 1, NewEndByte: i + 1, StartCol: i, OldEndCol: i + 1, NewEndCol: i + 1}
			}
			tr := parse(deep, nil)
			edit(tr, at(deep, "1"))
			if made := tr.LastEditRecords(); name == "by copy" && made <= editStepsOnStack {
				t.Fatalf("the edit made %d records: the test needs more than the %d that fit on the stack", made, editStepsOnStack)
			}
			text := strings.Replace(deep, "1", "2", 1)
			nt, fresh := parse(text, tr), parse(text, nil)
			if p.Digest(nt) != p.Digest(fresh) {
				t.Error("the reparse of the deep text differs from a fresh parse")
			}
			for _, x := range []*Tree{tr, nt, fresh} {
				x.Release()
			}

			e := at(shallow, "2")
			tr = parse(shallow, nil)
			edit(tr, e) // takes the pages and buffers of the store
			nt = parse(shallow, tr)
			tr.Release()
			if n := testing.AllocsPerRun(50, func() { edit(nt, e) }); n != 0 {
				t.Errorf("an edit of the shallow text allocates %v times", n)
			}
			nt.Release()
		})
	}
}

// TestMergeWalk: a merge can meet every version except those that were halted or paused in their
// own turn, in the order of the list.
func TestMergeWalk(t *testing.T) {
	var p Parser
	for _, status := range []uint8{headActive, headHalted, headPaused, headShifted, headAwaitingSkip, headDominated, headHalted, headActive} {
		p.heads = append(p.heads, stackHead{status: status})
	}
	check := func(when string, want ...int) {
		t.Helper()
		var walk []int
		for j := p.mergeCandidate(0); j < len(p.heads); j = p.mergeCandidate(j + 1) {
			walk = append(walk, j)
		}
		if !slices.Equal(walk, want) || p.haltedCount() != 2 {
			t.Errorf("%s: the walk is %v and %d are halted, want %v and 2", when, walk, p.haltedCount(), want)
		}
	}
	check("before the first turn", 0, 1, 2, 3, 4, 5, 6, 7)
	p.endTurns(2)
	check("after three turns", 0, 3, 4, 5, 6, 7)
	p.endTurns(6)
	check("after seven turns", 0, 3, 4, 5, 7)
	p.endRound()
	check("after the round", 0, 1, 2, 3, 4, 5, 6, 7)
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
