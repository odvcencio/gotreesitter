package ccore

import (
	"runtime"
	"strings"
	"testing"
)

// blpPollSite names the nearest core function on the stack of the current
// ledger poll, so a test can refuse a poll by its site and not by its count.
func blpPollSite() string {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	for {
		f, more := frames.Next()
		for _, s := range []string{"findMultiWalkInto", "findMultiBitsInto", "checkProgressNow", "(*Parser).balance"} {
			if strings.HasSuffix(f.Function, s) {
				return s
			}
		}
		if !more {
			return ""
		}
	}
}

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
// The refusal is identified by its poll site, not by its count, so this
// test cannot pass if the bitset discovery walk (findMultiBitsInto) polls
// instead.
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
	// Pre-size p.scratch so the walk stack cannot grow before the walk's own
	// poll. p.seen is deliberately pre-sized far below the 100 entries the
	// walk records before refusing, so it must grow during the walk: its
	// growth reservations total well under two kilobytes, far below
	// LedgerGranularity of unpolled pending bytes, so they cannot poll (and
	// the polls == 1 assertion below catches it if one ever does). Growing
	// p.seen makes the deferred restore in findMultiWalkInto observable:
	// that defer sets p.scratch, p.seen = stack[:0], seen[:0], so after the
	// refusal p.seen must be empty but hold the grown backing array.
	p.seen = make([]Handle, 0, 1)
	p.scratch = make([]Handle, 0, 256)
	seenCap := cap(p.seen)
	polls := 0
	var pollSites []string
	p.led.SetPoll(func(int64, bool) bool {
		polls++
		pollSites = append(pollSites, blpPollSite())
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
		t.Fatalf("ledger polls = %d, want 1 (the refusal at the 100th internal node); poll sites = %v", polls, pollSites)
	}
	if pollSites[0] != "findMultiWalkInto" {
		t.Fatalf("refused ledger poll site = %q, want %q; poll sites = %v", pollSites[0], "findMultiWalkInto", pollSites)
	}
	if len(p.seen) != 0 {
		t.Fatalf("len(p.seen) = %d, want 0 (the deferred seen[:0] restore in findMultiWalkInto)", len(p.seen))
	}
	if len(p.scratch) != 0 {
		t.Fatalf("len(p.scratch) = %d, want 0 (the deferred stack[:0] restore in findMultiWalkInto)", len(p.scratch))
	}
	if cap(p.seen) <= seenCap {
		t.Fatalf("cap(p.seen) = %d, want > %d: the walk must have grown p.seen and the deferred restore must keep the grown array", cap(p.seen), seenCap)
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
// performs no compression, so no compression poll can stop the balance. The
// poll refuses only a poll issued directly by (*Parser).balance (the
// fast-path visit poll); every other poll, such as the bitset discovery
// polls from findMultiBitsInto, is allowed whatever its count or cadence.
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
	refusals := 0
	refusedSite := ""
	p.led.SetPoll(func(int64, bool) bool {
		polls++
		if site := blpPollSite(); site == "(*Parser).balance" {
			refusals++
			refusedSite = site
			return false
		}
		return true
	})
	p.finished = root
	p.opCount = 0
	if bpBalance(t, p) {
		t.Fatal("balance() returned true, want false after the fast-path visit ledger refusal")
	}
	if p.stop != stopProgress {
		t.Fatalf("stop = %q, want %q", p.stop, stopProgress)
	}
	if refusals != 1 {
		t.Fatalf("refused ledger polls = %d of %d polls, want exactly 1 (the fast-path visit poll)", refusals, polls)
	}
	if refusedSite != "(*Parser).balance" {
		t.Fatalf("refused ledger poll site = %q, want %q", refusedSite, "(*Parser).balance")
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
// poll refuses only a poll issued directly by (*Parser).balance while
// compressions == 1, so discovery polls (before any compression, from
// findMultiBitsInto) and every later poll pass: disabling the ledgerWork
// poll lets the balance run to completion and return true.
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
	refusedSite := ""
	p.led.SetPoll(func(int64, bool) bool {
		polls++
		if site := blpPollSite(); site == "(*Parser).balance" && p.compressions == 1 {
			refused = true
			refusedSite = site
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
		t.Fatal("ledger never refused a (*Parser).balance poll while compressions == 1")
	}
	if refusedSite != "(*Parser).balance" {
		t.Fatalf("refused ledger poll site = %q, want %q", refusedSite, "(*Parser).balance")
	}
	if polls == 0 {
		t.Fatal("ledger was never polled")
	}
	if p.compressions != 1 {
		t.Fatalf("compressions = %d, want 1 (refusal inside the first compression's ledgerWork poll)", p.compressions)
	}
}
