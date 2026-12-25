package ccore

import (
	"slices"
	"testing"
)

func TestRecMarksHasKidsLifecycle(t *testing.T) {
	p := newTestParser(t)
	s := &p.Store
	s.logging = true

	// Heap leaf (childCount == 0) via newLeaf -> add -> fill.
	leaf := p.newLeaf(1, Length{}, Length{bytes: 300, col: 300}, 0, 0, false, false, false)
	// Internal node (childCount > 0) via newNodeRec.
	parent := p.newNode(5, []Handle{leaf, leaf}, 0)
	// Internal copy via fill (childCount > 0).
	parentCopy := s.claim()
	s.fill(parentCopy, *s.recAt(uint32(parent >> 1)))
	// Leaf copy via fill (childCount == 0).
	leafCopy := s.claim()
	s.fill(leafCopy, *s.recAt(uint32(leaf >> 1)))

	for _, tc := range []struct {
		name string
		h    Handle
		want bool
	}{
		{"heap-leaf", leaf, false},
		{"internal-node", parent, true},
		{"internal-fill-copy", parentCopy, true},
		{"leaf-fill-copy", leafCopy, false},
	} {
		m, bit := s.marksOf(tc.h)
		if got := m.hasKids&bit != 0; got != tc.want {
			t.Errorf("%s: hasKids=%v, want %v (childCount=%d)", tc.name, got, tc.want, p.rec(tc.h).childCount)
		}
	}

	// forgetWalk preserves hasKids while clearing reached and balanced.
	mp, bp := s.marksOf(parent)
	mp.reached |= bp
	mp.balanced |= bp
	s.forgetWalk()
	if mp.reached&bp != 0 || mp.balanced&bp != 0 {
		t.Fatalf("forgetWalk did not clear reached/balanced: %+v", *mp)
	}
	if mp.hasKids&bp == 0 {
		t.Fatalf("forgetWalk cleared hasKids on internal node")
	}

	// sweep clears hasKids along with the other mark bits.
	s.sweep(false)
	for _, h := range []Handle{leaf, parent, parentCopy, leafCopy} {
		m, bit := s.marksOf(h)
		if m.hasKids&bit != 0 || m.made&bit != 0 || m.reached&bit != 0 || m.balanced&bit != 0 {
			t.Fatalf("sweep left marks set for h=%d: %+v", h, *m)
		}
	}
}

func testAttachExtState(p *Parser, h Handle, state []byte) {
	r := p.rec(h)
	r.flags |= heapHasExternalTokens
	n := uint32(len(state))
	off := p.allocState(&p.core.pc, n, false)
	copy(p.stateBytes(off, n), state)
	r.visibleDescendantCount = off
	r.namedChildCount = n
	p.markOwned(h)
}

func TestReuseNodeFastSiblingSkipMatchesLoggedPath(t *testing.T) {
	// Build one multi-child tree mixing inline leaves, a heap leaf with
	// external-token flag, an internal subtree with external-token flag, and
	// trailing siblings so fast skip exercises multiple positions and lastExtKid.
	makeParser := func(logged bool) *Parser {
		dense := make([][]uint16, 8)
		for i := range dense {
			dense[i] = make([]uint16, 16)
		}
		meta := make([]SymbolMeta, 16)
		for i := range meta {
			meta[i] = SymbolMeta{Visible: true, Named: true}
		}
		p := &Parser{
			t: &Tables{
				TokenCount: 16,
				StateCount: 8,
				DenseLimit: 8,
				Dense:      dense,
				Actions:    []ActionEntry{{}},
				LexModes:   make([]LexMode, 8),
				Meta:       meta,
			},
		}
		p.Store = newStoreCore().view()
		p.beginParse(true)
		p.ext.active = true

		// Inline leaf: sym=2, pad=1, size=3 -> 4 bytes.
		k0 := p.newLeaf(2, Length{bytes: 1, col: 1}, Length{bytes: 3, col: 3}, 0, 1, false, false, false)
		// External-token heap leaf: sym=3, pad=0, size=260 -> 260 bytes.
		ext1 := p.newLeaf(3, Length{}, Length{bytes: 260, col: 260}, 0, 1, true, false, false)
		testAttachExtState(p, ext1, []byte{1, 2})
		// Internal node containing an external-token leaf: 10 + 270 = 280 bytes.
		plain := p.newLeaf(4, Length{}, Length{bytes: 10, col: 10}, 0, 1, false, false, false)
		ext2 := p.newLeaf(5, Length{}, Length{bytes: 270, col: 270}, 0, 1, true, false, false)
		testAttachExtState(p, ext2, []byte{3, 4})
		sub := p.newNode(7, []Handle{plain, ext2}, 0)
		// Trailing inline leaf: 5 bytes.
		k3 := p.newLeaf(6, Length{}, Length{bytes: 5, col: 5}, 0, 1, false, false, false)
		root := p.newNode(8, []Handle{k0, ext1, sub, k3}, 0)
		p.rn = []reusableEntry{{tree: root}}
		if logged {
			p.logf = func(string) {}
		}
		return p
	}

	positions := []uint32{2, 4, 100, 264, 270, 544, 546}
	for _, pos := range positions {
		pFast := makeParser(false)
		pLog := makeParser(true)

		var stFast, stLog uint16 = 1, 1
		var entFast, entLog *ActionEntry
		var leafFast, leafLog Symbol
		var wantExt []byte
		if pos >= 264 && pos < 544 {
			wantExt = []byte{1, 2}
		} else if pos >= 544 {
			wantExt = []byte{3, 4}
		}
		var lastExtFast, lastExtLog Handle
		if wantExt != nil {
			lastExtFast = pFast.newLeaf(3, Length{}, Length{bytes: 260, col: 260}, 0, 1, true, false, false)
			testAttachExtState(pFast, lastExtFast, wantExt)
			lastExtLog = pLog.newLeaf(3, Length{}, Length{bytes: 260, col: 260}, 0, 1, true, false, false)
			testAttachExtState(pLog, lastExtLog, wantExt)
		}

		gotFast := pFast.reuseNode(0, &stFast, pos, lastExtFast, &entFast, &leafFast)
		gotLog := pLog.reuseNode(0, &stLog, pos, lastExtLog, &entLog, &leafLog)

		if gotFast != gotLog || stFast != stLog || leafFast != leafLog {
			t.Fatalf("pos=%d: fast=(%d,%d,%d) != log=(%d,%d,%d)", pos, gotFast, stFast, leafFast, gotLog, stLog, leafLog)
		}
		if !slices.Equal(pFast.rn, pLog.rn) {
			t.Fatalf("pos=%d: rn fast=%+v != log=%+v", pos, pFast.rn, pLog.rn)
		}
		if pFast.rnLastExt != pLog.rnLastExt {
			t.Fatalf("pos=%d: rnLastExt fast=%d != log=%d", pos, pFast.rnLastExt, pLog.rnLastExt)
		}
		if pFast.reusedNodes != pLog.reusedNodes || pFast.reusedBytes != pLog.reusedBytes || pFast.largestReuse != pLog.largestReuse {
			t.Fatalf("pos=%d: counters fast=(%d,%d,%d) != log=(%d,%d,%d)",
				pos, pFast.reusedNodes, pFast.reusedBytes, pFast.largestReuse,
				pLog.reusedNodes, pLog.reusedBytes, pLog.largestReuse)
		}
	}
}
