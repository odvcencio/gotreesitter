package ccore

import "testing"

func assertFlagOwnedInvariant(t *testing.T, label string, s *Store) {
	t.Helper()
	c := s.core
	for pg := 0; pg <= c.pc.recPage || pg <= c.ec.recPage; pg++ {
		if pg >= len(c.recs) || pg >= len(c.refs) {
			continue
		}
		for i := 0; i < recPageLen; i++ {
			if pg == 0 && i == 0 {
				continue
			}
			idx := uint32(pg)<<recShift | uint32(i)
			w := c.refs[pg].refs[i]
			if w&flagFree != 0 {
				if w&flagOwned != 0 {
					t.Errorf("%s: freed record %d still has flagOwned set (w=%#x)", label, idx, w)
				}
				continue
			}
			r := &c.recs[pg][i]
			// Unallocated tail slots in the active pages have w == 0 and zero rec.
			if pg == c.pc.recPage && i >= c.pc.recSlot {
				continue
			}
			if pg == c.ec.recPage && i >= c.ec.recSlot {
				continue
			}
			wantOwned := r.childCount > 0 || (r.flags&heapHasExternalTokens != 0 && r.namedChildCount > 0)
			if gotOwned := w&flagOwned != 0; gotOwned != wantOwned {
				t.Errorf("%s: record %d flagOwned=%v want %v (w=%#x childCount=%d flags=%#x namedChildCount=%d)",
					label, idx, gotOwned, wantOwned, w, r.childCount, r.flags, r.namedChildCount)
			}
		}
	}
}

func TestFlagOwnedInvariant(t *testing.T) {
	p := newTestParser(t)
	s := &p.Store
	s.logging = true

	// Fresh-mode node allocation (logging=false) also sets flagOwned.
	pFresh := newTestParser(t)
	pFresh.logging = false
	fl := pFresh.newLeaf(1, Length{}, Length{bytes: 300, col: 300}, 0, 0, false, false, false)
	fn := pFresh.newNode(5, []Handle{fl, fl}, 0)
	if pFresh.refs[fl>>(recShift+1)].refs[(fl>>1)&recMask]&flagOwned != 0 {
		t.Fatalf("fresh plain leaf has flagOwned set")
	}
	if pFresh.refs[fn>>(recShift+1)].refs[(fn>>1)&recMask]&flagOwned == 0 {
		t.Fatalf("fresh internal node missing flagOwned")
	}
	pFresh.releaseWalk(fn)
	assertFlagOwnedInvariant(t, "after-fresh-release", &pFresh.Store)

	// Plain heap leaf (no children, no ext state).
	plain := p.newLeaf(1, Length{}, Length{bytes: 300, col: 300}, 0, 0, false, false, false)
	// External-token leaf with state bytes via extAttach.
	extWithState := p.newLeaf(2, Length{}, Length{bytes: 300, col: 300}, 0, 0, false, true, false)
	p.ext.buf = []byte{9, 8, 7}
	p.extAttach(extWithState, &extResult{n: 3})
	// External-token leaf without state bytes via extAttach.
	extNoState := p.newLeaf(3, Length{}, Length{bytes: 300, col: 300}, 0, 0, false, true, false)
	p.extAttach(extNoState, &extResult{n: 0})
	// Internal node via newNodeRec.
	root := p.newNode(5, []Handle{plain, extWithState, extNoState}, 0)
	// Internal and ext copies via fill.
	extCopy := s.claim()
	s.fill(extCopy, *s.recAt(uint32(extWithState >> 1)))
	s.cloneState(s.rec(extCopy), &s.core.pc)
	rootCopy := s.claim()
	s.fill(rootCopy, *s.recAt(uint32(root >> 1)))
	p.rec(rootCopy).childrenStart = p.addKids([]Handle{plain, extNoState})
	// Edit-allocator copies via fillEdit.
	editLeaf := s.claimEdit()
	s.fillEdit(editLeaf, rec{symbol: 1, size: Length{bytes: 300, col: 300}})
	editExt := s.claimEdit()
	er := *s.rec(extWithState)
	s.cloneState(&er, &s.core.ec)
	s.fillEdit(editExt, er)
	editNode := s.claimEdit()
	nr := *s.rec(root)
	nr.childrenStart = s.allocKidsEdit(nr.childCount)
	copy(s.kidSpan(nr.childrenStart, nr.childCount), s.kidSpan(s.rec(root).childrenStart, nr.childCount))
	s.fillEdit(editNode, nr)

	assertFlagOwnedInvariant(t, "live-mixed", s)

	// Mark only root as reached, sweep drops unreached plain/ext/internal copies
	// via both flagOwned==0 fast path and freeRecord.
	mr, br := s.marksOf(root)
	mr.reached |= br
	s.sweep(false)
	assertFlagOwnedInvariant(t, "after-sweep", s)

	// Release remaining edit records and root via releaseWalk.
	s.releaseWalk(editLeaf)
	s.releaseWalk(editExt)
	s.releaseWalk(editNode)
	s.releaseWalk(root)
	assertFlagOwnedInvariant(t, "after-releaseWalk", s)
}
