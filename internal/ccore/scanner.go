package ccore

// External scanner support: a function-by-function port of the external-scanner
// parts of tree-sitter 0.27.1, cited as C/<file>:<line>.
//
//   C/parser.c:357  ts_parser__external_scanner_create      -> ExtScanner (lazy, in the adapter)
//   C/parser.c:374  ts_parser__external_scanner_destroy     -> extFinish, ExtScanner.Close
//   C/parser.c:390  ts_parser__external_scanner_serialize   -> ExtScanner.Scan (second step)
//   C/parser.c:413  ts_parser__external_scanner_deserialize -> ExtScanner.Scan (first step)
//   C/parser.c:443  ts_parser__external_scanner_scan        -> ExtScanner.Scan
//   C/parser.c:505  ts_parser__lex, external branch         -> lexExternal
//   C/stack.c:482   ts_stack_last_external_token            -> heads[v].lastExternal
//   C/stack.c:486   ts_stack_set_last_external_token         -> extShift
//   C/stack.c:647   ts_stack_has_advanced_since_error        -> hasAdvancedSinceError
//   C/subtree.c:60  ts_external_scanner_state_eq             -> extStateEq
//   C/subtree.c:801 ts_subtree_last_external_token           -> lastExternalToken
//   C/subtree.c:1074 ts_subtree_external_scanner_state       -> extState
//   C/subtree.c:349 ts_subtree_summarize_children (flags)    -> extSummarize
//
// Go constructs that differ from C, semantics kept:
//   - Scanner state bytes of a leaf live in the state pages of the Store,
//     owned by the leaf (a copy of the leaf copies them; freeing the leaf
//     frees them, C/subtree.c:271-275, 601-603). The heap leaf record keeps
//     offset and length in two fields a leaf does not otherwise use
//     (visibleDescendantCount, namedChildCount), as C's SubtreeHeapData
//     unions the children pointer with the scanner state.
//   - The core owns C's call rules: the valid-symbol row, the empty-token rule
//     and the state comparison. One ExtScanner.Scan call performs C's
//     deserialize, scan and serialize in that order.
//   - The scan runs without the read-frontier observer: the lookahead end
//     byte is the lexer cursor plus one (plus four after an invalid UTF-8
//     lookahead), as C's ts_lexer_finish computes it.

import (
	"bytes"
	"strconv"
)

// ExtScan is the result of one external scan.
type ExtScan struct {
	Token                Token
	StateLen             int    // bytes of the serialized scanner state written to buf
	LookaheadEnd         uint32 // C ts_lexer_finish lookahead end, set even when no token was found
	DidGetColumn         bool   // the scanner read the column (C Lexer.did_get_column)
	CheckpointIncomplete bool   // the scanner did not save all of its state (Tree.ScannerStateLost)
}

// ExtScanner runs a language's external scanner.
//
// Scan performs, in C's order: (1) deserialize prev into the scanner (C
// ts_parser__external_scanner_deserialize), (2) scan from src[pos] with the
// valid-symbol row (C ts_parser__external_scanner_scan), (3) when a token was
// found, serialize the scanner state into buf and set out.StateLen (C
// ts_parser__external_scanner_serialize). out.LookaheadEnd and
// out.DidGetColumn are set in every case. The scanner payload is created on
// the first Scan after construction or Close (C external_scanner_create).
// Close destroys the payload if one exists (C external_scanner_destroy).
type ExtScanner interface {
	Scan(src []byte, pos int, row, col uint32, prev []byte, valid []bool, buf []byte, out *ExtScan) bool
	Close()
}

// RangedExtScanner accepts a cursor already placed in the included ranges.
// The source and cursor are borrowed for the duration of the call.
type RangedExtScanner interface {
	ExtScanner
	ScanIncluded(src []byte, cursor ScannerCursor, prev []byte, valid []bool, buf []byte, out *ExtScan) bool
}

// heapExternalStateChange is C's has_external_scanner_state_change (heap flag).
const heapExternalStateChange uint16 = 1 << 10

// extSerializationBufferSize is the length of the buffer a scanner serializes
// into. C passes lexer.debug_buffer, which has TREE_SITTER_SERIALIZATION_BUFFER_SIZE
// = 1024 bytes (C/parser.h:14, C/lexer.h:37, C/parser.c:404-407), and asserts that
// the scanner returns at most that many (C/parser.c:409). Scanner ports that bound
// their state by len(buf) (hcl, for one) stop where C's scanner stops only if the
// buffer has C's length.
const extSerializationBufferSize = 1024

// scannerState is the scanner side of Parser.
type scannerState struct {
	buf       []byte
	cacheLast Handle   // C TokenCache.last_external_token
	rows      [][]bool // valid-symbol rows derived from the action table (Tables.ExternalLexStates empty)
	rowsDone  bool
	active    bool // some lex mode has an external lex state; false: every hook returns at once
	inited    bool
	staleDFA  bool    // a scanner mode replaced a DFA mode after Tables.Prepare
	stateLost bool    // a scanner did not save all of its state since extReset
	res       ExtScan // scratch for one scan
	scans     int     // callbacks since the last forced limit check
	every     int     // callbacks between two forced checks (SetScanCheckEvery); 0 means defaultScanCheckEvery
}

// defaultScanCheckEvery is the number of scanner callbacks between two forced
// limit checks (with a real heap sample) when the route sets none.
const defaultScanCheckEvery = 256

// SetScanCheckEvery sets how many scanner callbacks run between two limit checks
// that ask for a real heap sample (Check(true)). It applies while a limit is active.
func (p *Parser) SetScanCheckEvery(n int) { p.ext.every = n }

// afterScan runs after every scanner callback, whether it found a token or not,
// while a limit is active. It counts the callback; every N-th time it asks the
// ledger for a limit check with a heap sample. It returns false, with p.stop set,
// when the check refuses. The error lexer retries the scanner after each skipped
// character, so a scanner that keeps memory on each failed call reaches this check.
func (p *Parser) afterScan() bool {
	e := &p.ext
	n := e.every
	if n <= 0 {
		n = defaultScanCheckEvery
	}
	if e.scans++; e.scans < n {
		return true
	}
	e.scans = 0
	if !p.led.Check(true) {
		p.stop = stopProgress
		return false
	}
	return true
}

// extResult is the result of one successful external scan.
type extResult struct {
	tok     Token
	n       uint32
	changed bool
}

func (p *Parser) extReset(fresh bool) {
	if !p.ext.inited {
		p.ext.inited = true
		for state, m := range p.t.LexModes {
			if m.ExternalLexState != 0 {
				p.ext.active = true
				if len(p.t.burstTable) == 0 {
					break
				}
				// A parser can bind a copy of prepared tables with new
				// scanner modes. Check every reachable mode once, since a
				// burst can enter a scanner state after its first shift.
				if uint32(state) < p.t.flatStates && p.t.burstTable[2+state] != 0 {
					p.ext.staleDFA = true
					break
				}
			}
		}
	}
	p.ext.cacheLast, p.ext.stateLost = 0, false
	if p.led.Active() {
		p.ext.scans = 0
	}
}

// extRows is C/language.h ts_language_enabled_external_tokens' table: the
// valid external tokens of each external lex state. Tables.ExternalLexStates
// is used when the blob has it; some blobs lack it, and
// then the rows are derived the way tree-sitter's generator derives them: an
// external token is valid in a state when the state has an action for it, and
// every token is valid in the error state's external lex state.
func (p *Parser) extRows() [][]bool {
	if len(p.t.ExternalLexStates) > 0 && !p.forceRows {
		return p.t.ExternalLexStates
	}
	e := &p.ext
	if e.rowsDone {
		return e.rows
	}
	maxID := 0
	for _, m := range p.t.LexModes {
		if int(m.ExternalLexState) > maxID {
			maxID = int(m.ExternalLexState)
		}
	}
	rows := mk[[]bool](&p.led, maxID+1)
	for id := range rows {
		rows[id] = mk[bool](&p.led, len(p.t.ExternalSymbols))
	}
	for s, m := range p.t.LexModes {
		if m.ExternalLexState == 0 {
			continue
		}
		for i, sym := range p.t.ExternalSymbols {
			if s == 0 || p.hasActions(uint16(s), sym) {
				rows[m.ExternalLexState][i] = true
			}
		}
	}
	e.rows = rows
	e.rowsDone = true
	return rows
}

// extFinish is ts_parser__external_scanner_destroy.
func (p *Parser) extFinish() {
	if p.scanner != nil {
		p.scanner.Close()
	}
}

// extState is ts_subtree_external_scanner_state: only a heap leaf with
// has_external_tokens has state; everything else has the empty state.
func (p *Parser) extState(h Handle) []byte {
	if h == 0 || h&1 != 0 {
		return nil
	}
	r := p.rec(h)
	if r.flags&heapHasExternalTokens == 0 || r.childCount != 0 {
		return nil
	}
	return p.stateBytes(r.visibleDescendantCount, r.namedChildCount)
}

// extStateEq is ts_subtree_external_scanner_state_eq.
func (p *Parser) extStateEq(a, b Handle) bool {
	if a == b || !p.ext.active {
		return true
	}
	return bytes.Equal(p.extState(a), p.extState(b))
}

// lastExternalToken is C/subtree.c:801 ts_subtree_last_external_token.
func (p *Parser) lastExternalToken(tree Handle) Handle {
	if !p.hasExternalTokens(tree) {
		return 0
	}
	for p.rec(tree).childCount > 0 {
		kids := p.children(tree)
		next := Handle(0)
		for i := len(kids) - 1; i >= 0; i-- {
			if p.hasExternalTokens(kids[i]) {
				next = kids[i]
				break
			}
		}
		if next == 0 {
			break
		}
		tree = next
	}
	return tree
}

// extShift is the tail of C/parser.c:914 ts_parser__shift.
func (p *Parser) extShift(version int, pushed Handle) {
	if p.ext.active && p.hasExternalTokens(pushed) {
		p.heads[version].lastExternal = p.lastExternalToken(pushed)
	}
}

// extSummarize is the external part of C/subtree.c:349
// ts_subtree_summarize_children for one child. It runs before the child's
// size is added, as in C: the row test reads the size of the earlier children.
// cr is the child's heap record when child is a heap handle, or nil for an
// inline leaf.
func extSummarize(self, cr *rec, child Handle, first bool) {
	if cr != nil {
		if (first || self.size.row == 0) && cr.flags&heapDependsOnColumn != 0 {
			self.flags |= heapDependsOnColumn
		}
		self.flags |= cr.flags & (heapExternalStateChange | heapHasExternalTokens)
		return
	}
	if (first || self.size.row == 0) && uint64(child)&inlDependsOnColumn != 0 {
		self.flags |= heapDependsOnColumn
	}
}

// extAttach is the tail of C/parser.c:685 for a found external token:
// ts_external_scanner_state_init and has_external_scanner_state_change.
func (p *Parser) extAttach(leaf Handle, e *extResult) {
	r := p.rec(leaf)
	if e.n > 0 {
		off := p.allocState(&p.core.pc, e.n, p.logging)
		copy(p.stateBytes(off, e.n), p.ext.buf[:e.n])
		r.visibleDescendantCount, r.namedChildCount = off, e.n
		p.markOwned(leaf)
	}
	if e.changed {
		r.flags |= heapExternalStateChange
	}
}

// hasAdvancedSinceError is C/stack.c:647 ts_stack_has_advanced_since_error.
func (p *Parser) hasAdvancedSinceError(version int) bool {
	h := &p.heads[version]
	node := h.node
	if p.nodes[node].errorCost == 0 {
		return true
	}
	for node >= 0 {
		n := &p.nodes[node]
		if n.linkCount > 0 {
			sub := n.link0Sub
			if sub != 0 {
				if p.totalSize(sub).bytes > 0 {
					return true
				} else if n.nodeCount > h.nodeCountAtLastError && p.errorCost(sub) == 0 {
					node = n.link0Node
					continue
				}
			}
		}
		break
	}
	return false
}

// lexExternal is the external branch of C/parser.c:505 ts_parser__lex (one
// pass of the for(;;) loop). cur is the lexer's current position at the top of
// the pass. It returns true when a token was found (out is filled). A false
// return with p.stop set ends the parse.
func (p *Parser) lexExternal(version int, parseState uint16, mode LexMode, cur Length, errorMode bool, out *extResult, lookaheadEnd *uint32, calledGetColumn *bool) bool {
	e := &p.ext
	rows := p.extRows()
	if p.scanner == nil || int(mode.ExternalLexState) >= len(rows) {
		p.stop = "needs scanner: external lex state without scanner or valid-symbol row"
		return false
	}
	if p.logf != nil {
		p.log("lex_external state:%d, row:%d, column:%d", mode.ExternalLexState, cur.row, cur.col)
	}
	if e.buf == nil {
		e.buf = mk[byte](&p.led, extSerializationBufferSize)
	}
	last := p.heads[version].lastExternal
	prev := p.extState(last)
	res := &e.res
	*res = ExtScan{}
	scanStart := cur
	valid := rows[mode.ExternalLexState]
	var found bool
	if p.includedRanges == nil {
		scanPos, scanRow, scanCol := int(cur.bytes), cur.row, cur.col
		if scanPos == 0 && len(p.src) >= 3 && p.src[0] == 0xEF && p.src[1] == 0xBB && p.src[2] == 0xBF {
			// C/lexer.c:438-441 ts_lexer_start skips U+FEFF at byte 0 before the scanner runs.
			scanPos, scanCol = 3, scanCol+3
		}
		found = p.scanner.Scan(p.src, scanPos, scanRow, scanCol, prev, valid, e.buf, res)
	} else {
		// C/parser.c:529 + C/lexer.c:424-428 ts_lexer_reset: reuse the current
		// included-range cursor when already at cur.bytes (preserving a position
		// past the last range after a multi-byte rune crossed its end). On a
		// failed scan or ignored empty token, C/parser.c:589 resets back to
		// current_position (scanStart), which resetIncludedCursor already holds.
		cursor := p.resetIncludedCursor(cur)
		scanStart = cursor.pos
		found = p.scanner.(RangedExtScanner).ScanIncluded(p.src, ScannerCursor{cursor}, prev, valid, e.buf, res)
	}
	*calledGetColumn = *calledGetColumn || res.DidGetColumn
	if res.LookaheadEnd > *lookaheadEnd { // ts_lexer_finish
		*lookaheadEnd = res.LookaheadEnd
	}
	if p.led.Active() && !p.afterScan() {
		return false
	}
	if !found {
		return false
	}
	if res.CheckpointIncomplete {
		e.stateLost = true // the parse goes on with what was saved, as in C
	}
	tok := res.Token
	n := res.StateLen
	if n < 0 || n > len(e.buf) {
		// C asserts that the scanner serializes at most the buffer size
		// (C/parser.c:409). A port that reports more is broken: stop the parse
		// with a clear reason instead of slicing out of range or truncating.
		p.stop = "external scanner reported a state of " + strconv.Itoa(n) + " bytes; the serialization buffer holds " + strconv.Itoa(len(e.buf))
		return false
	}
	state := e.buf[:n]
	changed := !bytes.Equal(prev, state)
	// Ignore empty external tokens (C/parser.c:557-583).
	if tok.EndByte <= scanStart.bytes && !changed {
		next := p.nextState(parseState, tok.Symbol)
		tokenIsExtra := next == parseState
		if errorMode || !p.hasAdvancedSinceError(version) || tokenIsExtra {
			if p.logf != nil {
				p.log("ignore_empty_external_token symbol:%s", p.symName(tok.Symbol))
			}
			return false
		}
	}
	if p.includedRanges != nil {
		lastEnd := p.includedRanges[len(p.includedRanges)-1].EndByte
		if tok.EndByte > lastEnd {
			p.setIncludedCursor(includedCursor{
				src:    p.src,
				ranges: p.includedRanges,
				pos:    NewLength(tok.EndByte, tok.EndRow, tok.EndCol),
				index:  len(p.includedRanges),
			})
		} else {
			// An external scan that succeeded inside the ranges may have advanced
			// past tok.EndByte; invalidate so the next lex runs ts_lexer_goto.
			p.includedLexValid = false
		}
	}
	out.tok, out.changed = tok, changed
	out.n = uint32(n) // the bytes stay in e.buf until extAttach copies them into the store
	return true
}
