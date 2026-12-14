package query

import (
	"math"
	"testing"
	"time"
)

// TestCaptureListNoneOn32Bit covers A3-02: captureListNone (math.MaxUint32)
// and other IDs at or above 2^31 must be treated as out of range by
// captureListPool.get/release on 32-bit targets too, where converting the
// ID to int would otherwise be negative and slip past the bounds check
// (C/query.c:472-475,508-514 compare unsigned).
func TestCaptureListNoneOn32Bit(t *testing.T) {
	for _, populated := range []bool{false, true} {
		p := newCaptureListPool[*synthNode]()
		var alloc uint64
		var validID uint32
		if populated {
			validID = p.acquire(&alloc)
			p.lists[validID] = append(p.lists[validID], GenericCapture[*synthNode]{Index: 0})
		}
		slotsBefore := append([]captureListSlot(nil), p.slots...)
		freeBefore := append([]uint32(nil), p.freeIDStack...)

		for _, id := range []uint32{captureListNone, uint32(1) << 31} {
			if got := p.get(id); got != nil {
				t.Fatalf("populated=%v get(%#x) = %v, want nil", populated, id, got)
			}
			p.release(id)
			// Repeated release of the sentinel must stay a no-op.
			p.release(id)
			if len(p.slots) != len(slotsBefore) {
				t.Fatalf("populated=%v release(%#x) changed slots %v, want %v", populated, id, p.slots, slotsBefore)
			}
			for i := range slotsBefore {
				if p.slots[i] != slotsBefore[i] {
					t.Fatalf("populated=%v release(%#x) slots[%d] = %v, want %v", populated, id, i, p.slots[i], slotsBefore[i])
				}
			}
			if len(p.freeIDStack) != len(freeBefore) {
				t.Fatalf("populated=%v release(%#x) freeIDStack = %v, want %v", populated, id, p.freeIDStack, freeBefore)
			}
			for i := range freeBefore {
				if p.freeIDStack[i] != freeBefore[i] {
					t.Fatalf("populated=%v release(%#x) freeIDStack = %v, want %v", populated, id, p.freeIDStack, freeBefore)
				}
			}
		}

		if populated {
			// Valid-ID control: get returns the list, release frees it
			// exactly once even when repeated.
			if got := p.get(validID); len(got) != 1 {
				t.Fatalf("get(valid) len = %d, want 1", len(got))
			}
			p.release(validID)
			p.release(validID)
			if p.slots[validID].active {
				t.Fatal("release(valid) left list active")
			}
			count := 0
			for _, id := range p.freeIDStack {
				if id == validID {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("freeIDStack contains valid id %d times, want 1 (%v)", count, p.freeIDStack)
			}
		}
	}

	// An uncaptured successful match has captureListID == captureListNone;
	// NextMatch gets and releases that list.
	lang := minimalTestLanguage()
	q, err := Compile(lang, "(number)")
	if err != nil {
		t.Fatal(err)
	}
	numberNode := &synthNode{id: 1, sym: 1, named: true, startByte: 0, endByte: 1}
	root := &synthNode{id: 0, sym: 6, named: true, startByte: 0, endByte: 1, children: []*synthNode{numberNode}}
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, root), false)
	m, ok := cur.NextMatch()
	if !ok {
		t.Fatal("NextMatch found no match for (number)")
	}
	if len(m.Captures) != 0 {
		t.Fatalf("uncaptured match captures = %v, want none", m.Captures)
	}
	// RemoveMatch (including a repeat) on the consumed match is a no-op.
	cur.RemoveMatch(m.ID)
	cur.RemoveMatch(m.ID)
	if _, ok := cur.NextMatch(); ok {
		t.Fatal("second NextMatch found an unexpected match")
	}
}

// captureConsumptionCursor builds a halted cursor with one finished state
// holding n captures of a single node spanning [0,1).
func captureConsumptionCursor(lang *Language, n int) (*GenericCursor[*synthNode, *synthCursor], uint32, *synthNode) {
	node := &synthNode{id: 1, sym: 1, named: true, startByte: 0, endByte: 1}
	root := &synthNode{id: 0, sym: 6, named: true, startByte: 0, endByte: 1, children: []*synthNode{node}}
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.treeCursor = newSynthCursor(lang, root)
	var alloc uint64
	id := cur.pool.acquire(&alloc)
	caps := make([]GenericCapture[*synthNode], n)
	for i := range caps {
		caps[i] = GenericCapture[*synthNode]{Node: node, Index: 0}
	}
	cur.pool.lists[id] = caps
	cur.halted = true
	return cur, id, node
}

func countFreeID(cur *GenericCursor[*synthNode, *synthCursor], id uint32) int {
	n := 0
	for _, free := range cur.pool.freeIDStack {
		if free == id {
			n++
		}
	}
	return n
}

// nextCaptureWithTimeout runs one NextCapture call behind a time guard so a
// non-terminating range-skip loop fails the test instead of hanging it.
func nextCaptureWithTimeout(t *testing.T, cur *GenericCursor[*synthNode, *synthCursor]) (uint32, bool) {
	t.Helper()
	type result struct {
		idx uint32
		ok  bool
	}
	done := make(chan result, 1)
	go func() {
		_, idx, ok := cur.NextCapture()
		done <- result{idx, ok}
	}()
	select {
	case r := <-done:
		return r.idx, r.ok
	case <-time.After(10 * time.Second):
		t.Fatal("NextCapture did not terminate within 10s (range-skip loop?)")
		return 0, false
	}
}

// TestCaptureConsumptionDoesNotWrap covers A3-05: consumedCaptureCount must
// not wrap at 65536, so capture iteration over lists of 65535, 65536 and
// 65537 entries delivers each index exactly once and then exhausts, and
// range skipping terminates finitely.
func TestCaptureConsumptionDoesNotWrap(t *testing.T) {
	lang := minimalTestLanguage()

	for _, n := range []int{65535, 65536, 65537} {
		cur, id, node := captureConsumptionCursor(lang, n)
		cur.finishedStates = []queryState{{
			id:                   0,
			captureListID:        id,
			patternIndex:         0,
			consumedCaptureCount: 0,
		}}
		cur.finishedStatesHeapSize = 1

		for i := 0; i < n; i++ {
			m, idx, ok := cur.NextCapture()
			if !ok {
				t.Fatalf("n=%d: NextCapture %d exhausted early", n, i)
			}
			if idx != uint32(i) {
				t.Fatalf("n=%d: NextCapture %d returned index %d (consumption counter wrapped?)", n, i, idx)
			}
			if len(m.Captures) != n || m.Captures[idx].Node != node {
				t.Fatalf("n=%d: capture %d = %+v, want node %p in list of %d", n, i, m.Captures[idx], node, n)
			}
		}
		if _, idx, ok := cur.NextCapture(); ok {
			t.Fatalf("n=%d: NextCapture after %d captures = index %d, want exhaustion", n, n, idx)
		}
		if len(cur.finishedStates) != 0 || cur.finishedStatesHeapSize != 0 {
			t.Fatalf("n=%d: after exhaustion finishedStates=%d heapSize=%d, want 0/0",
				n, len(cur.finishedStates), cur.finishedStatesHeapSize)
		}
		if cur.pool.slots[id].active || countFreeID(cur, id) != 1 {
			t.Fatalf("n=%d: pool list %d not released exactly once (active=%v free=%v)",
				n, id, cur.pool.slots[id].active, cur.pool.freeIDStack)
		}
	}

	// Range excluding every node (finished state): the skip loop must reach
	// exhaustion in finite time rather than wrapping the counter.
	{
		const n = 65537
		cur, id, _ := captureConsumptionCursor(lang, n)
		cur.finishedStates = []queryState{{
			id:                   0,
			captureListID:        id,
			patternIndex:         0,
			consumedCaptureCount: 0,
		}}
		cur.finishedStatesHeapSize = 1
		if !cur.SetByteRangeExact(10, 20) {
			t.Fatal("SetByteRangeExact(10, 20) failed")
		}
		if idx, ok := nextCaptureWithTimeout(t, cur); ok {
			t.Fatalf("range-excluded finished state: NextCapture = index %d, want exhaustion", idx)
		}
		if len(cur.finishedStates) != 0 || cur.finishedStatesHeapSize != 0 {
			t.Fatalf("range-excluded finished: finishedStates=%d heapSize=%d, want 0/0",
				len(cur.finishedStates), cur.finishedStatesHeapSize)
		}
		if cur.pool.slots[id].active || countFreeID(cur, id) != 1 {
			t.Fatalf("range-excluded finished: pool list %d not released exactly once", id)
		}
	}

	// Range excluding every node (unfinished state): firstInProgressCapture
	// skipping must also terminate.
	{
		const n = 65537
		q, err := Compile(lang, "(number)")
		if err != nil {
			t.Fatal(err)
		}
		cur, id, _ := captureConsumptionCursor(lang, n)
		cur.query = q
		cur.states = []queryState{{
			id:                   0,
			captureListID:        id,
			stepIndex:            0,
			patternIndex:         0,
			consumedCaptureCount: 0,
		}}
		if !cur.SetByteRangeExact(10, 20) {
			t.Fatal("SetByteRangeExact(10, 20) failed")
		}
		if idx, ok := nextCaptureWithTimeout(t, cur); ok {
			t.Fatalf("range-excluded unfinished state: NextCapture = index %d, want exhaustion", idx)
		}
		if len(cur.states) != 0 {
			t.Fatalf("range-excluded unfinished: states=%d, want 0", len(cur.states))
		}
		if cur.pool.slots[id].active || countFreeID(cur, id) != 1 {
			t.Fatalf("range-excluded unfinished: pool list %d not released exactly once", id)
		}
	}
}

// TestCaptureNodeOverflowReleasesPoolSlot covers FINDING-001: when the
// capture-length guard rejects a capture, the state's pool slot must be
// released (and ownership cleared) before the state is marked dead, so
// the slot can be reused instead of leaking until the pool resets. The
// production bound (math.MaxUint32) is exercised through
// captureListWouldOverflow; the slot path uses
// captureNodeWithMaxCaptures with a small bound so no
// multi-billion-entry list is needed.
func TestCaptureNodeOverflowReleasesPoolSlot(t *testing.T) {
	for _, tc := range []struct {
		length, maxCaptures uint64
		want                bool
	}{
		{length: uint64(math.MaxUint32) - uint64(maxStepCaptureCount), maxCaptures: math.MaxUint32, want: false},
		{length: uint64(math.MaxUint32) - uint64(maxStepCaptureCount) + 1, maxCaptures: math.MaxUint32, want: true},
		{length: 2, maxCaptures: 5, want: false},
		{length: 3, maxCaptures: 5, want: true},
		{length: 0, maxCaptures: uint64(maxStepCaptureCount), want: false},
		{length: 1, maxCaptures: uint64(maxStepCaptureCount), want: true},
	} {
		if got := captureListWouldOverflow(tc.length, tc.maxCaptures); got != tc.want {
			t.Fatalf("captureListWouldOverflow(%d, %d) = %v, want %v", tc.length, tc.maxCaptures, got, tc.want)
		}
	}

	step := &queryStep{captureIDs: [maxStepCaptureCount]uint16{7, NoStep, NoStep}}

	makeCursor := func(n int) (*GenericCursor[*synthNode, *synthCursor], uint32, *synthNode) {
		lang := minimalTestLanguage()
		node := &synthNode{id: 1, sym: 1, named: true, startByte: 0, endByte: 1}
		root := &synthNode{id: 0, sym: 6, named: true, startByte: 0, endByte: 1, children: []*synthNode{node}}
		cur := NewGenericCursor[*synthNode, *synthCursor]()
		cur.treeCursor = newSynthCursor(lang, root)
		var alloc uint64
		id := cur.pool.acquire(&alloc)
		caps := make([]GenericCapture[*synthNode], n)
		for i := range caps {
			caps[i] = GenericCapture[*synthNode]{Node: node, Index: 0}
		}
		cur.pool.lists[id] = caps
		cur.states = []queryState{{id: 0, captureListID: id}}
		return cur, id, node
	}

	// At the bound: the capture is accepted and the list is retained.
	{
		cur, id, node := makeCursor(2)
		cur.captureNodeWithMaxCaptures(0, step, node, 5)
		if cur.states[0].dead || cur.didExceedMatchLimit {
			t.Fatalf("at-bound: dead=%v didExceedMatchLimit=%v, want false/false", cur.states[0].dead, cur.didExceedMatchLimit)
		}
		if cur.states[0].captureListID != id || !cur.pool.slots[id].active {
			t.Fatalf("at-bound: captureListID=%d active=%v, want %d/true", cur.states[0].captureListID, cur.pool.slots[id].active, id)
		}
		if got := cur.pool.lists[id]; len(got) != 3 || got[2].Node != node || got[2].Index != 7 {
			t.Fatalf("at-bound: list=%v, want 3 captures ending with index 7 on node %p", got, node)
		}
	}

	// Over the bound: rejected, the slot is released, then reused.
	{
		cur, id, node := makeCursor(3)
		cur.captureNodeWithMaxCaptures(0, step, node, 5)
		if !cur.didExceedMatchLimit {
			t.Fatal("overflow: didExceedMatchLimit = false, want true")
		}
		if !cur.states[0].dead {
			t.Fatal("overflow: state not marked dead")
		}
		if cur.states[0].captureListID != captureListNone {
			t.Fatalf("overflow: captureListID = %d, want captureListNone (%d); pool slot %d leaked", cur.states[0].captureListID, captureListNone, id)
		}
		if cur.pool.slots[id].active || countFreeID(cur, id) != 1 {
			t.Fatalf("overflow: pool slot %d not released exactly once (active=%v free=%v)", id, cur.pool.slots[id].active, cur.pool.freeIDStack)
		}
		if got := len(cur.pool.lists[id]); got != 3 {
			t.Fatalf("overflow: rejected capture appended anyway, len=%d, want 3", got)
		}

		// Subsequent slot reuse: a fresh state acquires the released slot.
		cur.states = append(cur.states, queryState{id: 1, captureListID: captureListNone})
		cur.didExceedMatchLimit = false
		cur.captureNodeWithMaxCaptures(1, step, node, math.MaxUint32)
		if cur.states[1].dead || cur.states[1].captureListID != id {
			t.Fatalf("reuse: new state dead=%v captureListID=%d, want false/%d", cur.states[1].dead, cur.states[1].captureListID, id)
		}
		if !cur.pool.slots[id].active || countFreeID(cur, id) != 0 {
			t.Fatalf("reuse: pool slot %d active=%v free=%v, want active with empty free stack for it", id, cur.pool.slots[id].active, cur.pool.freeIDStack)
		}
		if got := cur.pool.lists[id]; len(got) != 1 || got[0].Node != node || got[0].Index != 7 {
			t.Fatalf("reuse: list=%v, want single capture index 7 on node %p", got, node)
		}
		if cur.states[0].captureListID != captureListNone {
			t.Fatalf("reuse: overflowed state captureListID = %d, want captureListNone (%d)", cur.states[0].captureListID, captureListNone)
		}
	}
}
