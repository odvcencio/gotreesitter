package ccore

// The exported surface of a Parser: parse, edit, statistics and the read-side
// hooks adapters and tests use.

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math"
	"runtime"
	"slices"
)

// Parse parses src from scratch into a new store (C ts_parser_parse with no
// old tree). The returned string is empty on success, or the reason the parse
// stopped; a parse that stopped returns no tree.
func (p *Parser) Parse(src []byte) (*Tree, string) { return p.ParseWith(src, nil) }

// ParseIncluded parses selected source ranges from scratch.
func (p *Parser) ParseIncluded(src []byte, ranges []Range) (*Tree, string) {
	return p.ParseWithIncluded(src, nil, ranges)
}

// ParseWithIncluded applies ranges to a fresh or incremental parse. Ranges must
// be sorted and non-overlapping. The old tree already reflects all source edits.
// A nil or empty list includes the entire source, even when old used ranges.
func (p *Parser) ParseWithIncluded(src []byte, old *Tree, ranges []Range) (*Tree, string) {
	return p.ParseWithIncludedScan(src, old, ranges, nil)
}

// ParseWithIncludedScan is ParseWithIncluded with an optional main lexer.
// A provider must support selected ranges when the list is nonempty.
func (p *Parser) ParseWithIncludedScan(src []byte, old *Tree, ranges []Range, provider ScanProvider) (*Tree, string) {
	if len(ranges) == 0 {
		return p.ParseWithScan(src, old, provider)
	}
	if provider != nil {
		if _, ok := provider.(RangedScanProvider); !ok {
			return nil, "scan provider does not support included ranges"
		}
	}
	if p.scanner != nil {
		if _, ok := p.scanner.(RangedExtScanner); !ok {
			return nil, "external scanner does not support included ranges"
		}
	}
	var previousEnd uint32
	for _, r := range ranges {
		if r.StartByte < previousEnd || r.EndByte < r.StartByte {
			return nil, "invalid included ranges"
		}
		previousEnd = r.EndByte
	}
	p.includedRanges = ranges
	defer func() { p.includedRanges = nil }()
	return p.ParseWithScan(src, old, provider)
}

// ParseWithStream parses src from scratch using a caller-supplied TokenStream
// (scanprovider.go) in place of the grammar's internal DFA, external scanner,
// keyword promotion, and error-skip lexing. A nil stream falls back to Parse.
func (p *Parser) ParseWithStream(src []byte, stream TokenStream) (*Tree, string) {
	return p.ParseWithIncludedStream(src, nil, stream)
}

// ParseWithIncludedStream is ParseWithStream over selected source ranges.
// Ranges must be sorted and non-overlapping. The caller stream is responsible
// for supplying tokens within those ranges (or filtered against them); unlike
// ParseWithIncludedScan, no RangedExtScanner is required because the external
// scanner is never invoked.
func (p *Parser) ParseWithIncludedStream(src []byte, ranges []Range, stream TokenStream) (*Tree, string) {
	if stream == nil {
		return p.ParseWithIncluded(src, nil, ranges)
	}
	if len(ranges) > 0 {
		var previousEnd uint32
		for _, r := range ranges {
			if r.StartByte < previousEnd || r.EndByte < r.StartByte {
				return nil, "invalid included ranges"
			}
			previousEnd = r.EndByte
		}
		p.includedRanges = ranges
		defer func() { p.includedRanges = nil }()
	}
	p.streamProv = stream
	defer func() {
		p.streamProv = nil
		p.streamTok = StreamToken{}
	}()
	return p.ParseWithScan(src, nil, nil)
}

// ParseWith parses src, reusing the edited old tree when old is not nil (C
// ts_parser_parse with an old tree). An incremental parse appends to the
// store of old, so old stays valid. The parse holds the store's lease from
// its start to its exit; a second parse of the same store waits for it.
// An old tree from a different Tables identity is not reused: the parse runs
// fresh in a new store. Table identity does not detect mutations to the tables
// or changes to scanner behavior. A released old tree is rejected, also when it
// was released while this call waited for the lease. The parser keeps no
// reference to the returned tree.
func (p *Parser) ParseWith(src []byte, old *Tree) (rt *Tree, rstop string) {
	return p.ParseWithScan(src, old, nil)
}

// ParseWithScan is ParseWith with a scan provider (scanprovider.go) bound for
// the whole call: the fresh parse, the shortcut probes and the error-mode
// retries. The provider answers the main lex scan in place of the automaton walk
// and must read the bytes of src. A nil provider is ParseWith. The binding is
// cleared when the call returns.
func (p *Parser) ParseWithScan(src []byte, old *Tree, prov ScanProvider) (rt *Tree, rstop string) {
	if uint64(len(src)) > math.MaxUint32 {
		return nil, "source too large"
	}
	p.scanProv = prov
	p.scannedBuiltinEnd = false
	p.acceptedNonEOF = false
	defer func() { p.scanProv = nil }()
	p.shortcutTaken, p.shortcutWhy = false, ""
	p.local.done, p.local.why = false, ""
	p.notes.on, p.notes.was = false, nil
	p.shortcutMemo = shortcutMemo{}
	var c *storeCore
	for {
		// A released tree is rejected first, whatever the state of its store, and
		// again on every round: it may be released while this call waits for the
		// lease, and a poisoned store must not turn that rejection into a fresh parse.
		if old != nil && old.c.released.Load() {
			return nil, "old tree released"
		}
		if old != nil && !old.c.store.poisoned.Load() {
			c = old.c.store
		} else {
			old = nil // the store of old is poisoned: parse afresh in a new store
			c = newStoreCore()
			c.parseTables = p.t
			c.cells.Store(1) // the running parse counts as one cell
			p.applyTestLimits(c)
		}
		c.fire("parse-wait") // test hook: the released check is behind this parse, the lease is not yet taken
		c.lease.Lock()
		if old != nil {
			if old.c.released.Load() { // released while this parse waited for the lease
				c.lease.Unlock()
				c.afterParse() // the release that came meanwhile may have left the end of the store to the lease holder
				return nil, "old tree released"
			}
			if c.poisoned.Load() { // poisoned while this parse waited for the lease: round again, which tests the release first
				c.lease.Unlock()
				c.afterParse()
				continue
			}
			// An old tree from another table cannot be reused. Check after
			// acquiring the lease so release while waiting remains observable.
			if c.parseTables != p.t {
				if old.c.released.Load() {
					c.lease.Unlock()
					c.afterParse()
					return nil, "old tree released"
				}
				c.lease.Unlock()
				c.afterParse()
				old = nil
				continue
			}
		}
		break
	}
	if old != nil {
		c.cells.Add(1) // an ended store is handled below: its old tree is released, and the exit lowers the count again
	}
	p.Store = c.view()
	p.fresh, p.logging = false, false
	published := false
	// The one exit path (lifetime.go, step 5), directly after the lease is taken. The request's
	// ledger stays attached through endParse: its abort sweep and its drain (queued releases that
	// came in while this request held the lease) grow the free lists and scratch, and that growth is
	// counted (Force). When a tree was made, the check after them runs BEFORE the tree is served:
	// a request over its budget returns no tree, and the caller falls back as for any budget stop.
	defer func() {
		p.endParse(published)
		if published && rt != nil && p.led.Active() && !p.led.Check(false) {
			rt.Release()
			rt, rstop = nil, stopProgress
		}
		p.Store.led = nil
	}()
	if p.led.Active() {
		p.ledBegun = false
		// The request's account starts before anything is done for it, so that the
		// drain below (queued releases of earlier trees, which grows the store's free
		// lists and scratch) is counted in it: reclamation cannot be refused (Force),
		// and the check after it ends the request when the total is over the limit.
		p.Store.led = &p.led  // pages and arrays the drain, the parse, the publication and the exit claim are reserved on it
		p.clearStaleHeaders() // no header of an earlier parse is live here
		if !p.led.Begin(p.accountBase()) {
			return nil, stopProgress
		}
		p.ledBegun = true
	}
	if stop := p.drainAtStart(); stop != "" {
		return nil, stop
	}
	if p.led.Active() && !p.led.Check(false) {
		return nil, stopProgress
	}
	if old == nil && !p.presizeTables(c, len(src)) { // a new store: its page tables are reserved on the account first
		return nil, stopProgress
	}
	c.fire("parse-start")
	var oldRoot Handle
	var oldIncluded []Range
	var oldShortcutBytes int64
	if old != nil {
		// The released flag, the root and the page-table headers are captured
		// together: an Edit of old on another goroutine may add a page and publish
		// a new root at any time before this point (it needs no lease), and the
		// root must be read through headers that include its pages.
		c.mu.Lock()
		released := old.c.released.Load()
		oldRoot = Handle(old.c.root.Load())
		p.notes.was, p.notes.edit = old.c.notes, old.c.noted
		if ranges := old.c.includedRanges; ranges != nil {
			oldIncluded = *ranges
		}
		if old.c.shortcut != nil {
			// The retained memo is charged whenever the old tree is held for
			// this request, even when explicit ranges make it ineligible to
			// borrow below (A1-V4).
			oldShortcutBytes = old.c.shortcut.retainedBytes()
			if p.includedRanges == nil && !p.local.allowed && (p.shortcutOn || p.lengthShortcutOn) {
				p.shortcutMemo = *old.c.shortcut
			}
		}
		p.Store.syncLocked()
		c.mu.Unlock()
		if released { // released after the first test: the drain above may have freed its root
			return nil, "old tree released"
		}
		if oldShortcutBytes != 0 && p.led.Active() && !p.led.Reserve(oldShortcutBytes) {
			return nil, stopProgress
		}
		if n := p.notes.was.bytes(); n != 0 && p.led.Active() && !p.led.Reserve(n) {
			return nil, stopProgress
		}
		if len(oldIncluded) != 0 && p.led.Active() {
			bytes, ok := sliceBytes[Range](len(oldIncluded))
			if !ok || !p.led.Reserve(sizeOf[rangeArray]()) || !p.led.Reserve(bytes) {
				return nil, stopProgress
			}
		}
		if !slices.Equal(oldIncluded, p.includedRanges) {
			// At most one output span for each pair of the two lists'
			// endpoints. Include one extra range for C's implicit full input.
			differences, ok := MakeCap[Range](&p.led, len(oldIncluded)+len(p.includedRanges)+1)
			if !ok {
				return nil, stopProgress
			}
			p.includedDifferences = differences
			rangeArrayChangedEffective(oldIncluded, p.includedRanges, &p.includedDifferences)
		}
	}
	var included *rangeArray
	if len(p.includedRanges) > 0 {
		if !p.led.Reserve(sizeOf[rangeArray]()) {
			return nil, stopProgress
		}
		ranges, ok := Make[Range](&p.led, len(p.includedRanges))
		if !ok {
			return nil, stopProgress
		}
		copy(ranges, p.includedRanges)
		snapshot := rangeArray(ranges)
		included = &snapshot
	}
	reuseRoot := oldRoot
	if oldRoot != 0 && p.reuseSuppressed(src, oldRoot, oldIncluded, prov) {
		reuseRoot = 0
		p.shortcutMemo = shortcutMemo{}
		p.notes.was = nil
	}
	// The notes of a tree need those of every node that it takes from an old tree.
	p.notes.on = p.local.allowed && p.includedRanges == nil && p.streamProv == nil && len(src) <= 1<<31-1 && (reuseRoot == 0 || p.notes.was != nil)
	if !p.notes.on {
		p.notes.was = nil
	}
	p.notes.left = minNoteWork + noteWork*int64(len(src))
	p.beginParse(old == nil)
	p.ops = 0
	p.multiOps = 0
	p.zeroNodes, p.balanceChecks, p.balanceRefusals, p.multi = 0, 0, 0, nil
	nextMemo, stop, done := p.parseAndPublish(src, reuseRoot)
	if !done {
		return nil, stop
	}
	if old == nil { // remember how many pages a parse of this size took, for the next fresh store
		c.mu.Lock()
		p.hintRec, p.hintKid = len(c.recs), len(c.kids)
		c.mu.Unlock()
	}
	t := &Tree{c: c.newCell(p.finished), rd: p.Store}
	t.c.shortcut = nextMemo
	t.c.notes, t.c.noted = p.notes.made, noEdit
	t.c.local = p.local.done || reuseRoot != 0 && old.c.local
	t.c.includedRanges = included
	t.c.stateLost = p.ext.stateLost || reuseRoot != 0 && old.c.stateLost
	t.rd.fresh, t.rd.logging, t.rd.led = false, false, nil
	t.rd.owner = t.c
	published = true
	runtime.KeepAlive(old)
	return t, stop
}

// reuseSuppressed reports whether reuse of the edited old root must be
// declined for this request, so the parse runs fresh in the old store (its
// lease, lifetime accounting and publication still apply; p.fresh is not
// set). Two clean-tree dependencies beyond the coverage differences force
// this:
//
//   - A1-01: the lexer chooses its automaton from the preceding extra and
//     the shifted stack (lexer.go followsWhitespace), so an edit that can
//     change that context can change the following token even when its
//     bytes are unchanged. C/subtree.c:793 and C/parser.c:488 keep the
//     same edit walk and first-leaf reuse; the extra preceding-character
//     dependency is the Go compatibility lexer's, so the guard is added
//     here rather than in the C algorithm.
//   - A1-02: a touching included-range boundary contributes no coverage
//     difference (C/get_changed_ranges.c:79), but a ranged scanner can
//     observe it (C/lexer.c:356, tested with the reused token at
//     C/parser.c:798). The built-in lexer is likewise kept on the
//     conservative fallback when a moved boundary falls inside a UTF-8
//     rune, which its cursor decodes across.
//
// An old tree with an error keeps the existing error-tree route (the error
// half of D8), so neither dependency suppresses reuse for it.
func (p *Parser) reuseSuppressed(src []byte, oldRoot Handle, oldIncluded []Range, prov ScanProvider) bool {
	if oldRoot == 0 || p.t == nil {
		return false
	}
	if p.errorCost(oldRoot) != 0 {
		return false
	}
	if p.hasChanges(oldRoot) && p.lexLayoutSensitive() {
		return true
	}
	changed, insideRune := rangeTouchingBoundariesChanged(oldIncluded, p.includedRanges, src)
	if !changed {
		return false
	}
	if _, ok := p.scanner.(RangedExtScanner); ok {
		return true
	}
	if _, ok := prov.(RangedScanProvider); ok {
		return true
	}
	return insideRune
}

// lexLayoutSensitive reports whether lexing can depend on preceding
// whitespace layout (see Tables.findLexLayoutSensitive). Tables without
// Prepare have no settled answer, so it looks for one.
func (p *Parser) lexLayoutSensitive() bool {
	if p.t == nil {
		return false
	}
	if p.t.lexLayoutSettled {
		return p.t.lexLayoutSensitive
	}
	return p.t.findLexLayoutSensitive()
}

// touchingBoundaryIter walks the touching boundaries of a sorted range
// list allocation-free: the start byte of each nonempty range that begins
// exactly where the previous nonempty range ended.
type touchingBoundaryIter struct {
	ranges  []Range
	index   int
	prevEnd uint32
	hasPrev bool
}

func (it *touchingBoundaryIter) next() (uint32, bool) {
	for it.index < len(it.ranges) {
		r := it.ranges[it.index]
		it.index++
		if r.StartByte >= r.EndByte {
			continue
		}
		boundary, isBoundary := r.StartByte, it.hasPrev && it.prevEnd == r.StartByte
		it.prevEnd, it.hasPrev = r.EndByte, true
		if isBoundary {
			return boundary, true
		}
	}
	return 0, false
}

func boundaryInsideRune(src []byte, b uint32) bool {
	return b != 0 && uint64(b) < uint64(len(src)) && src[b]&0xC0 == 0x80
}

// rangeTouchingBoundariesChanged compares the touching-boundary sequences
// of the old and new range lists in order. It also reports whether any
// boundary on either side falls inside a UTF-8 rune of src, where the
// range cursor's decoding can observe the partition. Nil lists have no
// boundaries, as an explicit list with no touching ranges does.
func rangeTouchingBoundariesChanged(oldR, newR []Range, src []byte) (changed, insideRune bool) {
	oldIt := touchingBoundaryIter{ranges: oldR}
	newIt := touchingBoundaryIter{ranges: newR}
	for {
		ob, ook := oldIt.next()
		nb, nok := newIt.next()
		if ook && boundaryInsideRune(src, ob) {
			insideRune = true
		}
		if nok && boundaryInsideRune(src, nb) {
			insideRune = true
		}
		// Keep examining both sequences after the first mismatch: an
		// interior-rune boundary may only appear later in one of them.
		// Stop early only once both a mismatch and an interior-rune
		// boundary have been established, or both sequences end.
		if ook != nok || ook && ob != nb {
			changed = true
		}
		if changed && insideRune {
			return true, true
		}
		if !ook && !nok {
			return changed, insideRune
		}
	}
}

// pageHint is the number of record pages and child pages to reserve in the
// tables of a new store: what the last fresh parse of this parser took, or a
// guess from the source length (a record for every 4 bytes and a child slot for every
// byte; a count that is too high costs 8 bytes a slot, one that is too low costs the
// doubling it saves).
// Both are capped. While a limit is active the earlier parse's count is not used.
func (p *Parser) pageHint(srcLen int) (recPages, kidPages int) {
	const capPages = 1 << 16
	if !p.led.Active() { // a request with a limit sizes its tables from its own source only: a hint from a large earlier parse must not make a small request hold tables its budget did not allow for
		recPages, kidPages = p.hintRec, p.hintKid
	}
	if g := srcLen >> (recShift + 2); recPages < g {
		recPages = g
	}
	if g := srcLen >> kidShift; kidPages < g {
		kidPages = g
	}
	return min(recPages, capPages), min(kidPages, capPages)
}

// presizeTables reserves the page tables of the new store c (see storeCore.presize).
// The bytes of the tables that presize makes beyond the inline slots are reserved on
// the request's account before they are made; a refusal stops the request and
// nothing was made. The caller holds the lease of c, and the parser's view of c is
// refreshed because presize replaces the tables.
func (p *Parser) presizeTables(c *storeCore, srcLen int) bool {
	rp, kp := p.pageHint(srcLen)
	if p.led.Active() {
		if n := presizeBytes(rp, kp); n > 0 && !p.led.Reserve(n) {
			return false
		}
	}
	c.presize(rp, kp)
	c.mu.Lock()
	p.Store.syncLocked()
	c.mu.Unlock()
	return true
}

// drainAtStart is the drain at the start of a parse. A drain that fails (a limit
// refusal, a panic) poisons the store and swallows the failure; the parse then
// stops with the reason and returns no tree.
func (p *Parser) drainAtStart() (stop string) {
	p.drain()
	if p.core.poisoned.Load() {
		return p.core.failureText()
	}
	return ""
}

// parseAndPublish runs the parse and, for an incremental parse, the publication
// walk. It reports done = false with a stop text when the parse stopped or hit a
// store limit (a limitError panic becomes the stop text; any other panic goes
// on).
func (p *Parser) parseAndPublish(src []byte, oldRoot Handle) (nextMemo *shortcutMemo, stop string, done bool) {
	defer func() {
		if r := recover(); r != nil {
			if le, ok := r.(*limitError); ok {
				nextMemo, stop, done = nil, le.Error(), false
				return
			}
			if _, ok := r.(ledgerStop); ok { // a reservation of a page, memo, or parse buffer was refused
				nextMemo, stop, done = nil, stopProgress, false
				return
			}
			panic(r)
		}
	}()
	if p.fresh && p.core.nextKid == 0 { // an empty input builds a node with no child list; the kid table must have a page 0 to slice (this takes the first page under the child-page limit)
		p.growKids(&p.core.pc) // the page and its table entry are reserved on the ledger: a new store has no page in the base
	}
	stop = p.parseWith(src, oldRoot)
	if stop != "" || p.finished == 0 {
		return nil, stop, false
	}
	// The accept splice (C/parser.c:1080) creates the final root record after
	// the last per-step check, so a completed parse is checked against the
	// configured work limits here, before publication (A1-06). This uses the
	// predicate only, without counting an extra operation.
	if p.hasWorkLimits && !p.checkWorkLimits() {
		return nil, p.stop, false
	}
	p.notes.made = p.takeNotes()
	if !p.local.allowed && (p.shortcutOn || p.lengthShortcutOn) && p.includedRanges == nil {
		var ok bool
		nextMemo, ok = p.buildNextShortcutMemo(src)
		if !ok {
			return nil, stopProgress, false
		}
	}
	if p.fresh {
		p.addOwners(p.multi) // a fresh tree owns no older record, and there is nothing to sweep
	} else if !p.publishRoot() {
		return nil, p.stop, false
	} else if p.core.poisoned.Load() {
		return nil, p.core.failureText(), false
	}
	return nextMemo, "", true
}

// endParse is the exit of every parse, with a tree or without one. A parse
// that ends without a tree sweeps everything it allocated; both clear the
// parser's handles and release the lease. When the parse was the last user of
// the store, the store ends. Everything after the sweep and the drain runs
// under defer, so a panic in either leaves the lease free and the count right.
func (p *Parser) endParse(published bool) {
	c := p.core
	var led *Ledger
	if p.led.Active() {
		led = &p.led // the late drain of this exit is the request's: see afterParseLed
	}
	defer func() { c.afterParseLed(led) }()
	defer c.lease.Unlock()
	defer func() {
		if c.cells.Add(-1) == 0 {
			c.endLocked()
		}
	}()
	defer p.clearHandles()
	if !published && p.logging {
		p.sweep(true)
	}
	if c.cells.Load() > 1 {
		p.drain()
	}
}

// clearHandles drops what the parser holds after a parse: the token cache, the
// stack, the finished root, the reuse cursor, and its view of the page tables
// (a tree keeps its own view; the parser must not keep the pages of an ended
// store alive).
func (p *Parser) clearHandles() {
	p.shortcutMemo = shortcutMemo{}
	p.notes.was, p.notes.made = nil, nil
	p.includedDifferences = nil
	p.includedDifferenceIndex = 0
	p.fresh, p.logging = false, false
	p.finished, p.walked = 0, 0
	p.cacheTok, p.cacheAt, p.cacheStreamCursor, p.ext.cacheLast = 0, 0, 0, 0
	p.nodes, p.free, p.linkPool, p.linkFree, p.heads = p.nodes[:0], p.free[:0], p.linkPool[:0], p.linkFree[:0], p.heads[:0]
	p.endRound() // a stopped parse has left it in the middle
	p.rnClear()
	p.recs, p.refs, p.kids, p.large, p.state = nil, nil, nil, nil, nil
}

// LeaseFree reports whether no parse holds the lease of the parser's store.
func (p *Parser) LeaseFree() bool {
	if p.core == nil || !p.core.lease.TryLock() {
		return p.core == nil
	}
	p.core.lease.Unlock()
	p.core.afterParse() // a release that failed TryLock against this probe is looked at again
	return true
}

// SharedInTree counts, over every store of the process, the owners beyond the first that trees had for a new record.
func (p *Parser) SharedInTree() int64 { return counters.shared.Load() }

// DoubleFree counts, over every store of the process, the releases that reached a record already on the free list.
func (p *Parser) DoubleFree() int64 { return counters.double.Load() }

// BadRetain counts the retains that reached a record already on the free list.
func (p *Parser) BadRetain() int64 { return counters.badRetain.Load() }

// StoreInfo describes the pages and free lists of the parser's store.
func (p *Parser) StoreInfo() string { return p.Store.Info() }

// SetStopAfter makes the next parses stop after n steps of the parse loop (a
// test hook for parses that end without a tree); n <= 0 turns it off. With
// panicking set, the parse panics at that step instead of stopping.
func (p *Parser) SetStopAfter(n int, panicking bool) {
	p.stopAt, p.stopPanics = n, panicking
	p.stepSlow = p.stopAt > 0 || p.hasWorkLimits
}

// Edit mirrors InputEdit.
type Edit struct {
	StartByte, OldEndByte, NewEndByte                              uint32
	StartRow, StartCol, OldEndRow, OldEndCol, NewEndRow, NewEndCol uint32
}

// Stats are the counters of the last parse. The first five are always on.
type Stats struct {
	LexerCalls       int // calls of the lexer, C ts_parser__lex
	Shifts           int
	Reductions       int
	HeapRecords      int // record slots the store has handed out
	RecLeaf          int // heap leaves the last parse allocated (lexed tokens, error leaves)
	RecNode          int // internal nodes the last parse allocated (reductions)
	RecCopy          int // heap leaf copies the last parse made (set symbol, set extra)
	MaxVersions      int // maximum live stack versions
	MaxProcessed     int // largest version count at a "process version" event (C/parser.c:2180-2186)
	SelectCandidates int // comparison candidates selectChildren built without a record
	Tokens           int // tokens lexed
	MultiTokens      int // tokens lexed while more than one version was live
	ArenaBytes       int // capacity of the record, child and stack arenas, in bytes
	Compressions     int // calls of compress in the last balance
}

// BalanceStats returns, for the last parse, the internal nodes of byte size
// zero that it made, the number of times the pre-balance walk for records reached
// twice ran (1 for a parse that finished a tree), and the number of rewrites the
// balance step refused.
func (p *Parser) BalanceStats() (zeroNodes, checks, refusals int) {
	return p.zeroNodes, p.balanceChecks, p.balanceRefusals
}

// Stats returns the counters of the last parse. It reads the parser's own
// counters and the allocation position of its store without the lease, so it is
// for the goroutine that parsed, when no other parser parses in the same store.
func (p *Parser) Stats() Stats {
	return Stats{
		LexerCalls: p.lexCalls, Shifts: p.shifts, Reductions: p.reductions,
		HeapRecords: p.allocatedRecords(), MaxVersions: p.maxVersions, MaxProcessed: p.maxProcessed, SelectCandidates: p.selectCandidates,
		RecLeaf: p.nLeaf, RecNode: p.nNode, RecCopy: p.nCopy,
		Tokens: p.tokens, MultiTokens: p.multiTokens,
		ArenaBytes: p.capBytes() + cap(p.nodes)*stackNodeBytes + cap(p.linkPool)*linkOverflowBytes, Compressions: p.compressions,
	}
}

// reader returns a read context for t: a Parser value of its own that holds
// the tree's store view and the language tables, which are immutable. The
// readers below use it so that they never write the parser's state (a parse may
// be running in p); the only parser fields they read are the tables and
// NormNames.
func (p *Parser) reader(t *Tree) *Parser {
	return &Parser{t: p.t, NormNames: p.NormNames, Store: t.rd}
}

// Digest is the visible-tree digest of t (nil or released: empty).
func (p *Parser) Digest(t *Tree) string { return p.DigestOf(t, false) }

// DigestOf is the visible-tree digest of a tree; changes adds has_changes.
// It reads through the tree's own view of the store and keeps the tree alive
// while it reads. The readers Digest, DigestOf, Walk, RootEnd and Records
// must not run in a logger or scanner callback of this parser.
func (p *Parser) DigestOf(t *Tree, changes bool) string {
	if t == nil || t.c.released.Load() {
		return ""
	}
	defer runtime.KeepAlive(t)
	return p.reader(t).digestOf(t.Root(), changes)
}

// Walk counts the visible nodes of t.
func (p *Parser) Walk(t *Tree) int {
	if t == nil || t.c.released.Load() {
		return 0
	}
	defer runtime.KeepAlive(t)
	return p.reader(t).walkCount(t.Root())
}

// Records writes one line per subtree of t to w (when w is not nil) and
// returns the FNV-1a 64 hash and the number of lines (records.go).
func (p *Parser) Records(t *Tree, w io.Writer) (hash uint64, lines uint64) {
	if t == nil || t.c.released.Load() {
		return fnvOffset, 0
	}
	defer runtime.KeepAlive(t)
	return p.reader(t).records(t.Root(), w)
}

// ArenaDigest hashes the record and child pages and the scanner-state pages of
// the store of t (determinism check: two parses of one input give equal
// pages). It takes the lease, so it waits for a running parse and must not be
// called from a callback of one.
func (p *Parser) ArenaDigest(t *Tree) string {
	if t == nil {
		return ""
	}
	defer runtime.KeepAlive(t)
	c := t.c.store
	c.lease.Lock()
	defer c.afterParse()
	defer c.lease.Unlock()
	c.emu.Lock() // Edit writes the edit allocator's page under emu
	defer c.emu.Unlock()
	c.fire("hold")
	if c.ended.Load() {
		return ""
	}
	v := c.view()
	h := sha256.New()
	v.hashArena(h)
	return hex.EncodeToString(h.Sum(nil))
}

// ScannedBuiltinEnd reports whether the last byte-source parse read a token
// from a state that unconditionally accepts builtin end.
func (p *Parser) ScannedBuiltinEnd() bool { return p.scannedBuiltinEnd }

// AcceptedNonEOF reports whether the last parse executed ActionAccept on a
// non-EOF lookahead.
func (p *Parser) AcceptedNonEOF() bool { return p.acceptedNonEOF }

// RootEnd is the end byte of t.
func (p *Parser) RootEnd(t *Tree) uint32 {
	if t == nil || t.c.released.Load() || t.Root() == 0 {
		return 0
	}
	defer runtime.KeepAlive(t)
	return p.reader(t).totalSize(t.Root()).bytes
}

// ReuseStats returns nodes reused, their total bytes and the largest one.
func (p *Parser) ReuseStats() (nodes int, bytes uint64, largest uint32) {
	return p.reusedNodes, p.reusedBytes, p.largestReuse
}

// StoreBytes is the memory the pages of the store of the parser's last parse
// hold, in bytes: every record, refs, child and state page and every large
// list. It is 0 once the store has ended.
func (p *Parser) StoreBytes() int { return p.capBytes() }

// Ledger returns the account of the request that this parser runs. The core and
// the route charge the same one.
func (p *Parser) Ledger() *Ledger { return &p.led }

// MaxVersions and Tokens are the parser's own counters of the last parse.
func (p *Parser) MaxVersions() int { return p.maxVersions }

// Tokens is the number of tokens the last parse lexed.
func (p *Parser) Tokens() int { return p.tokens }

// MultiTokens counts lexed tokens with more than one live version.
func (p *Parser) MultiTokens() int { return p.multiTokens }

// Operations returns the number of core advance steps executed in the last parse.
func (p *Parser) Operations() int { return p.ops }

// MultiOperations returns the number of core advance steps executed with more
// than one live stack version in the last parse.
func (p *Parser) MultiOperations() int { return p.multiOps }

// CreatedRecords returns the number of heap subtree records allocated by the last parse.
func (p *Parser) CreatedRecords() int { return p.nLeaf + p.nNode + p.nCopy }

// ArenaUse returns the page bytes the store holds and the bytes reachable from t.
func (p *Parser) ArenaUse(t *Tree) (used, reachable int) {
	if t.c.released.Load() {
		return 0, 0
	}
	defer runtime.KeepAlive(t)
	return t.rd.arenaUse(t.Root())
}

// LiveRecords returns the number of record slots in use in the store of t (handed
// out and not free), or 0 for a released tree. Item 8 of the graduation gate
// bounds it over a long edit session.
func (p *Parser) LiveRecords(t *Tree) int {
	if t.c.released.Load() {
		return 0
	}
	defer runtime.KeepAlive(t)
	return t.c.store.liveRecords()
}
