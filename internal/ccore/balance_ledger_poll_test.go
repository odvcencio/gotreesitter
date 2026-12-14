package ccore

import "testing"

// blpUnaryChainHandles builds n visible unary internal nodes (symbol 4) over
// one leaf, returning the root and every handle in leaf-to-root order.
func blpUnaryChainHandles(p *Parser, n int) (Handle, []Handle) {
	cur := bpLeaf(p, 1)
	handles := []Handle{cur}
	for i := 0; i < n; i++ {
		cur = p.newNode(4, []Handle{cur}, 0)
		handles = append(handles, cur)
	}
	return cur, handles
}

// TestBalanceNonLoggingWalkLedgerPollStopsWithoutProgress pins the
// ledger-only poll in the non-logging branch of findMultiWalkInto: lowering
// maxMarkIndex to 0 makes a fresh balance refuse findMultiBits and take that
// walk. The walk must stop at its 100th internal node on a ledger refusal
// without ever invoking the public progress callback (which is installed
// here and would be invoked by the general path's checkProgress if the walk
// ran to completion), restoring p.scratch/p.seen and clearing heapMark.
func TestBalanceNonLoggingWalkLedgerPollStopsWithoutProgress(t *testing.T) {
	saved := maxMarkIndex
	t.Cleanup(func() { maxMarkIndex = saved })
	maxMarkIndex = 0

	progressCalls := 0
	p := bpParser(bpTables(), true, func(uint32, bool) bool {
		progressCalls++
		return false
	})
	root, handles := blpUnaryChainHandles(p, 150)
	// Pre-size the discovery buffers so no grow reservation can poll (or
	// panic on a refusal) before the walk's own poll.
	p.seen = make([]Handle, 0, 256)
	p.scratch = make([]Handle, 0, 256)
	seenCap := cap(p.seen)
	polls := 0
	p.led.SetPoll(func(int64, bool) bool {
		polls++
		return false
	})
	p.finished = root
	p.opCount = 0
	if bpBalance(t, p) {
		t.Fatal("balance() returned true, want false after the discovery ledger refusal")
	}
	if p.stop != stopProgress {
		t.Fatalf("stop = %q, want %q", p.stop, stopProgress)
	}
	if progressCalls != 0 {
		t.Fatalf("progress calls = %d, want 0", progressCalls)
	}
	if polls != 1 {
		t.Fatalf("ledger polls = %d, want 1 (the refusal at the 100th internal node)", polls)
	}
	if cap(p.seen) != seenCap {
		t.Fatalf("cap(p.seen) = %d, want %d unchanged", cap(p.seen), seenCap)
	}
	for _, h := range handles {
		if h&1 == 0 && p.rec(h).flags&heapMark != 0 {
			t.Fatalf("heapMark left on handle %d after the refused walk", h)
		}
	}
}

// blpBalancedRepeat builds a complete binary tree of hidden repeat nodes
// (symbol 3) of the given depth over leaves: bpLeaf arms at depth 0, so a
// tree of depth d has 2^d-1 internal nodes, each with equal-depth children
// (no compression work anywhere) and repeatDepth d-1 at the root (a node
// over two leaves has repeatDepth 0).
func blpBalancedRepeat(p *Parser, depth int) Handle {
	if depth == 0 {
		return bpLeaf(p, 1)
	}
	return p.newNode(3, []Handle{
		blpBalancedRepeat(p, depth-1),
		blpBalancedRepeat(p, depth-1),
	}, 0)
}

// TestBalanceFastPathVisitLedgerPollStops pins the ledger-only visit poll at
// the top of the fast-path stack loop (progress == nil, ledger active). The
// balanced repeat tree has 255 internal nodes, of which the 127 with
// repeatDepth > 0 are visited by the fast path, so it passes 100 visits. It
// performs no compression, so no compression poll can stop the balance: the
// only polls are the two bitset discovery polls (at the 100th and 200th
// internal nodes, allowed through here) and then the visit poll itself.
func TestBalanceFastPathVisitLedgerPollStops(t *testing.T) {
	p := bpParser(bpTables(), true, nil)
	root := blpBalancedRepeat(p, 8)
	if d := p.repeatDepth(root); d != 7 {
		t.Fatalf("root repeatDepth = %d, want 7", d)
	}
	// Pre-size the scratch buffers so no grow reservation can poll before
	// the visit poll.
	p.scratch = make([]Handle, 0, 256)
	p.compressTmp = make([]Handle, 0, 256)
	p.reachBits = make([]uint64, 0, 64)
	polls := 0
	p.led.SetPoll(func(int64, bool) bool {
		polls++
		// Allow the two discovery polls; refuse the next one, which is the
		// fast-path visit poll at the 100th visit.
		return polls < 3
	})
	p.finished = root
	p.opCount = 0
	if bpBalance(t, p) {
		t.Fatal("balance() returned true, want false after the fast-path visit ledger refusal")
	}
	if p.stop != stopProgress {
		t.Fatalf("stop = %q, want %q", p.stop, stopProgress)
	}
	if polls != 3 {
		t.Fatalf("ledger polls = %d, want 3 (discovery polls allowed, visit refused)", polls)
	}
	if p.compressions != 0 {
		t.Fatalf("compressions = %d, want 0 (a balanced tree compresses nothing)", p.compressions)
	}
}

// TestBalanceGeneralPathLedgerWorkPollStops pins the ledgerWork poll in the
// general path's compression loop: rotated work is accumulated in
// ledgerWork and polled when it reaches 100 even when the public
// (requested-size, uint8-narrowed) contribution does not cross the
// threshold. The first compression of the top node requests i=4096 and
// rotates 4096, so ledgerWork gains 256 while the public contribution is 0;
// the refusal must land on that poll, with compressions == 1. A shared node
// (multi != nil) forces the general path with no progress callback, and the
// poll refuses only while compressions == 1, so discovery polls (before any
// compression) and every later poll pass: disabling the ledgerWork poll
// lets the balance run to completion and return true.
func TestBalanceGeneralPathLedgerWorkPollStops(t *testing.T) {
	p := bpParser(bpTables(), true, nil)
	left := bpSpine(p, 8192)
	top := p.newNode(3, []Handle{left, bpLeaf(p, 1)}, 0)
	// A record reached twice makes p.multi non-nil, which excludes the
	// fast path. The shared branch is the first child of the root, so the
	// general path's LIFO stack pops top (the last child) first.
	sharedNode := p.newNode(4, []Handle{bpLeaf(p, 1), bpLeaf(p, 1)}, 0)
	sharedBranch := p.newNode(4, []Handle{sharedNode, sharedNode}, 0)
	root := p.newNode(4, []Handle{sharedBranch, top}, 0)

	if d := p.repeatDepth(left); d != 8192 {
		t.Fatalf("left spine repeatDepth = %d, want 8192", d)
	}
	tr := p.rec(top)
	kids := p.kidSpan(tr.childrenStart, tr.childCount)
	if delta := p.repeatDepth(kids[0]) - p.repeatDepth(kids[len(kids)-1]); delta != 8192 {
		t.Fatalf("top left/right depth difference = %d, want 8192", delta)
	}
	if p.progress != nil {
		t.Fatal("progress callback installed, want the no-callback general path")
	}
	// Pre-size the scratch buffers so no grow reservation can poll before
	// the compression loop's ledgerWork poll (compressTmp holds one entry
	// per rotation of the first compression).
	p.scratch = make([]Handle, 0, 1024)
	p.compressTmp = make([]Handle, 0, 8192)
	p.reachBits = make([]uint64, 0, 256)
	polls := 0
	refused := false
	p.led.SetPoll(func(int64, bool) bool {
		polls++
		if p.compressions == 1 {
			refused = true
			return false
		}
		return true
	})
	p.finished = root
	p.opCount = 0
	if bpBalance(t, p) {
		t.Fatal("balance() returned true, want false after the general-path ledgerWork refusal")
	}
	if p.stop != stopProgress {
		t.Fatalf("stop = %q, want %q", p.stop, stopProgress)
	}
	if !refused {
		t.Fatal("ledger never refused while compressions == 1")
	}
	if polls == 0 {
		t.Fatal("ledger was never polled")
	}
	if p.compressions != 1 {
		t.Fatalf("compressions = %d, want 1 (refusal inside the first compression's ledgerWork poll)", p.compressions)
	}
}
