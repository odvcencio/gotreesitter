package ccore

// The lex automaton walk. Ports the generated ts_lex and ts_lex_keywords
// functions of a grammar's parser.c (START_LEXER, ADVANCE, SKIP, ACCEPT_TOKEN,
// END_STATE) over the lex tables in Tables, together with the character
// reading of C/lexer.c: ts_lexer__get_lookahead, ts_lexer__advance,
// ts_lexer__eof and the start of ts_lexer_start (the byte order mark). The
// reading equals C's in these points: at the end of input the lookahead is 0
// and advance does nothing; an ill-formed UTF-8 sequence is lookahead -1
// (TS_DECODE_ERROR), not U+FFFD; a SKIP keeps an earlier accept (ts_lexer_finish
// moves the token start back to the token end); U+FEFF at byte 0 is padding.
//
// The blob keeps less than C's source of ts_lex, so three rules in this file
// are heuristics, each marked HEURISTIC where it stands:
//
//	ccNulNext          (lexdfa.go) a step on character 0 at the end of input
//	ccInvalidNext      (lexdfa.go) the step on lookahead -1
//	end accept         (lexdfa.go, in scanDFA) an end transition read as the end accept
//
// A fourth, in lexer.go (Parser.lex), reads a failed error-mode scan at the
// end of input as the empty end token. Each comment gives the count of lex
// states, over the 241 pinned parser.c files (118,580 states), where the rule
// differs from C.

import (
	"bytes"
	"unicode/utf8"
	"unsafe"
)

// Values of the ASCII fast-path tables: for int32, next state in bits 0-30,
// SKIP in bit 31, and LexAsciiNoMatch when there is no transition; for the
// compact int16 table, next state in bits 0-14, SKIP in bit 15, and
// lexAscii16NoMatch (0x7fff) when there is no transition.
const (
	LexAsciiNoMatch     = int32(0x7fff_ffff)
	LexAsciiSkipBit     = int32(-1 << 31)
	lexAscii16NoMatch   = int16(0x7fff)
	lexAscii16SkipBit   = int16(-1 << 15)
	lexAscii16MaxStates = 0x7fff
)

const (
	lexFlagSkip uint8 = 1 << iota
	lexFlagAcceptEOF
	lexFlagAcceptEnd
	lexFlagLineAccept     // a final no-match here wins over every earlier accept
	lexFlagSelfIdent      // non-skip self-loop on all [a-zA-Z0-9_]
	lexFlagSelfSpaces     // non-skip self-loop on all ' ', '\t', '\n', '\r'
	lexFlagSelfSkipSpaces // skip self-loop on all ' ', '\t', '\n', '\r' with no accept/EOF/end flags on state
)

const (
	lexWideValid   uint8 = 1 << iota // non-skipping self-loop on invalid UTF-8, 0x80..0x10FFFF, and all ASCII except listed stops
	lexWideNul                       // byte 0x00 is a stop byte
	lexWideStop0                     // wideStop0 is an active non-zero ASCII stop byte
	lexWideStop1                     // wideStop1 is an active non-zero ASCII stop byte
	lexWideNLSelf                    // '\n' self-loops (is not a stop byte)
	lexWideDeadEOF                   // non-accepting state with no EOF/NUL/Default exit at EOF
)

var newlineBytes = []byte{'\n'}

// lexState is LexDFAState without the transitions, which a scan needs only for
// a character outside ASCII. The last bytes describe a wide self-loop.
type lexState struct {
	def            int32
	eof            int32
	end            int32 // the step at the end of input when eof is -1: ccNulNext, else def
	acceptToken    Symbol
	acceptPriority int16
	flags          uint8
	wideFlags      uint8
	wideStop0      byte
	wideStop1      byte
}

// lexInvalidTransition is the step on lookahead -1 (an ill-formed UTF-8
// sequence) without the default step.
func lexInvalidTransition(trans []LexTrans) (int32, bool) {
	for i := range trans {
		if tr := &trans[i]; tr.Has(-1) {
			if tr.Next >= 0 {
				return int32(tr.Next), tr.Skip
			}
			break
		}
	}
	return ccInvalidNextTrans(trans)
}

// computeLexWideSelfLoop detects whether stateIdx is a non-skipping self-loop
// for invalid UTF-8 (-1), all non-ASCII code points (0x80..0x10FFFF), and all
// ASCII bytes except at most 2 non-NUL ASCII stop bytes (plus optional 0x00).
// Matches scanDFA16's exact transition precedence (Trans in order, ccInvalidNext
// for -1, then Default). end is the state's step at the end of input.
func computeLexWideSelfLoop(stateIdx int32, st *LexDFAState, end int32) (wf uint8, stop0, stop1 byte) {
	// 1. Check lookahead -1 (invalid UTF-8 byte).
	invNext, invSkip := lexInvalidTransition(st.Trans)
	invSkip = invSkip && invNext >= 0
	if invNext < 0 && st.Default >= 0 {
		invNext, invSkip = st.Default, false
	}
	if invNext != stateIdx || invSkip {
		return 0, 0, 0
	}

	// 2. Check all non-ASCII code points [0x80, 0x10FFFF].
	// Reject if any transition overlapping [0x80, 0x10FFFF] leaves stateIdx or skips.
	type span struct{ lo, hi rune }
	var nonAscii [16]span
	nSpans := 0
	for i := range st.Trans {
		tr := &st.Trans[i]
		for _, r := range tr.Ranges() {
			if r.Hi < 0x80 || r.Lo > 0x10FFFF {
				continue
			}
			if tr.Next != int(stateIdx) || tr.Skip {
				return 0, 0, 0
			}
			if nSpans == len(nonAscii) {
				return 0, 0, 0
			}
			nonAscii[nSpans] = span{lo: max(r.Lo, 0x80), hi: min(r.Hi, 0x10FFFF)}
			nSpans++
		}
	}
	if st.Default != stateIdx {
		if nSpans == 0 {
			return 0, 0, 0
		}
		spans := nonAscii[:nSpans]
		// Insertion-sort spans by lo and verify full coverage of [0x80, 0x10FFFF].
		for i := 1; i < len(spans); i++ {
			cur := spans[i]
			j := i - 1
			for j >= 0 && spans[j].lo > cur.lo {
				spans[j+1] = spans[j]
				j--
			}
			spans[j+1] = cur
		}
		covered := rune(0x80)
		for _, sp := range spans {
			if sp.lo > covered {
				return 0, 0, 0
			}
			if sp.hi >= covered {
				covered = sp.hi + 1
			}
		}
		if covered <= 0x10FFFF {
			return 0, 0, 0
		}
	}

	// 3. Classify all ASCII bytes [0, 127].
	nlSelf := false
	for c := rune(0); c < 128; c++ {
		next, skip := int32(-1), false
		for i := range st.Trans {
			if tr := &st.Trans[i]; tr.Has(c) {
				next, skip = int32(tr.Next), tr.Skip
				break
			}
		}
		skip = skip && next >= 0
		if next < 0 && st.Default >= 0 {
			next, skip = st.Default, false
		}
		if next == stateIdx && !skip {
			if c == '\n' {
				nlSelf = true
			}
			continue
		}
		if c == 0 {
			wf |= lexWideNul
		} else if wf&lexWideStop0 == 0 {
			wf |= lexWideStop0
			stop0 = byte(c)
		} else if wf&lexWideStop1 == 0 {
			wf |= lexWideStop1
			stop1 = byte(c)
		} else {
			return 0, 0, 0
		}
	}
	if nlSelf {
		wf |= lexWideNLSelf
	}
	if st.AcceptToken == 0 && !st.Skip && !st.AcceptEOF && !st.AcceptEnd && st.EOF < 0 && end < 0 {
		wf |= lexWideDeadEOF
	}
	return wf | lexWideValid, stop0, stop1
}

// scanAsciiSelfRun32 advances over consecutive ASCII bytes in tail whose
// transition in row equals want, returning (consumed, nlCount, lastNL).
func scanAsciiSelfRun32(tail []byte, row *[128]int32, want int32) (int, uint32, int) {
	if row['\n'] != want {
		for i, c := range tail {
			if c >= 128 || row[c] != want {
				return i, 0, -1
			}
		}
		return len(tail), 0, -1
	}
	var nlCount uint32
	lastNL := -1
	for i, c := range tail {
		if c >= 128 || row[c] != want {
			return i, nlCount, lastNL
		}
		if c == '\n' {
			nlCount++
			lastNL = i
		}
	}
	return len(tail), nlCount, lastNL
}

// scanAsciiSelfRun16 advances over consecutive ASCII bytes in tail whose
// transition in row equals want, returning (consumed, nlCount, lastNL).
// Kept as a small leaf helper so the compiler keeps the loop in registers with
// full bounds-check elimination on amd64 and arm64.
func scanAsciiSelfRun16(tail []byte, row *[128]int16, want int32) (int, uint32, int) {
	if int32(row['\n']) != want {
		for i, c := range tail {
			if c >= 128 || int32(row[c]) != want {
				return i, 0, -1
			}
		}
		return len(tail), 0, -1
	}
	var nlCount uint32
	lastNL := -1
	for i, c := range tail {
		if c >= 128 || int32(row[c]) != want {
			return i, nlCount, lastNL
		}
		if c == '\n' {
			nlCount++
			lastNL = i
		}
	}
	return len(tail), nlCount, lastNL
}

// scanWideSelfRun scans tail using stdlib SIMD bytes.IndexByte until the first
// stop byte described by (wf, stop0, stop1), returning its offset or len(tail).
// Multi-stop scans advance in bounded chunks (256 B, then 4 KiB) so a rare stop
// byte never scans far past a nearby stop byte.
func scanWideSelfRun(tail []byte, wf uint8, stop0, stop1 byte) int {
	if len(tail) == 0 {
		return 0
	}
	has0 := wf&lexWideStop0 != 0
	has1 := wf&lexWideStop1 != 0
	hasNul := wf&lexWideNul != 0
	if !has1 {
		if has0 && !hasNul {
			if k := bytes.IndexByte(tail, stop0); k >= 0 {
				return k
			}
			return len(tail)
		}
		if !has0 && hasNul {
			if k := bytes.IndexByte(tail, 0); k >= 0 {
				return k
			}
			return len(tail)
		}
		if !has0 && !hasNul {
			return len(tail)
		}
	}
	off := 0
	win := 256
	for off < len(tail) {
		end := off + win
		if end > len(tail) {
			end = len(tail)
		}
		chunk := tail[off:end]
		k := len(chunk)
		if has0 {
			if z := bytes.IndexByte(chunk, stop0); z >= 0 {
				k = z
			}
		}
		if has1 && k > 0 {
			if z := bytes.IndexByte(chunk[:k], stop1); z >= 0 {
				k = z
			}
		}
		if hasNul && k > 0 {
			if z := bytes.IndexByte(chunk[:k], 0); z >= 0 {
				k = z
			}
		}
		if k < len(chunk) {
			return off + k
		}
		off = end
		win = 4096
	}
	return len(tail)
}

// BuildLexAscii derives the ASCII fast-path table of states: for each state
// and each character below 128, the first matching transition (with the SKIP
// flag in bit 31), or LexAsciiNoMatch.
func BuildLexAscii(states []LexDFAState) [][128]int32 {
	var empty [128]int32
	for c := range empty {
		empty[c] = LexAsciiNoMatch
	}
	tbl := make([][128]int32, len(states))
	for i := range states {
		tbl[i] = empty
		fillLexAscii(&tbl[i], states[i].Trans, LexAsciiNoMatch, LexAsciiSkipBit)
	}
	return tbl
}

// fillLexAscii enters the first transition of each ASCII character into row.
func fillLexAscii[E int16 | int32](row *[128]E, ts []LexTrans, none, skipBit E) {
	for i := range ts {
		t := &ts[i]
		v := E(t.Next)
		if t.Skip {
			v |= skipBit
		}
		for _, r := range t.asciiRanges() {
			for c := max(r.Lo, 0); c <= min(r.Hi, 127); c++ {
				if row[c] == none {
					row[c] = v
				}
			}
		}
	}
}

// LexDFAState is one state of the lex automaton (one case of ts_lex).
type LexDFAState struct {
	AcceptToken    Symbol // 0 unless the state accepts a token other than the end token
	AcceptPriority int16  // lower wins
	Skip           bool   // the state accepts skipped characters
	AcceptEOF      bool   // the state accepts the end token at the end of input
	AcceptEnd      bool   `json:",omitempty"` // the state accepts builtin end without an EOF condition
	Default        int32  // next state when no range matches; -1 if none
	EOF            int32  // next state at the end of input; -1 if none
	Trans          []LexTrans
}

// scanDFA runs the automaton in states from startState at src[startPos]
// (startRow and startCol are that position's point). It reports whether a
// token was accepted. On failure, fail holds where the attempt began (after
// skipped characters) and where it ended, and out.LookaheadEnd is the farthest
// byte inspected.
func scanDFA(states []LexDFAState, ascii [][128]int32, src []byte, startState uint32, startPos int, startRow, startCol uint32, out *Token, fail *[2]Length) bool {
	return scanDFAWithImmediate(states, ascii, src, startState, startPos, startRow, startCol, nil, false, out, fail)
}

func scanDFAWithImmediate(states []LexDFAState, ascii [][128]int32, src []byte, startState uint32, startPos int, startRow, startCol uint32, immediate []bool, disallowImmediate bool, out *Token, fail *[2]Length) bool {
	curState := int32(startState)
	if curState < 0 || int(curState) >= len(states) {
		*out = Token{}
		start := NewLength(uint32(startPos), startRow, startCol)
		fail[0], fail[1] = start, start
		return false
	}

	scanPos, scanRow, scanCol := startPos, startRow, startCol
	// C/lexer.c:438-441 ts_lexer_start: U+FEFF at byte 0 is skipped as padding
	// (advance with skip). The column counts its three bytes (lexer.c:207-217).
	if startPos == 0 && len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		scanPos, scanCol = 3, startCol+3
	}
	tokenStartPos, tokenStartRow, tokenStartCol := scanPos, scanRow, scanCol

	// The last accepting state.
	acceptPos := -1
	var acceptRow, acceptCol uint32
	var acceptStartPos int
	var acceptStartRow, acceptStartCol uint32
	var acceptSymbol Symbol
	var acceptSkip, acceptEnd bool
	acceptPriorityBest := int16(32767)
	droppedImmediate := false // Token.DroppedImmediate

	eofHops := 0
	for {
		if curState < 0 || int(curState) >= len(states) {
			break
		}
		st := &states[int(curState)]

		if st.AcceptToken > 0 || st.Skip || st.AcceptEnd || (st.AcceptEOF && scanPos >= len(src)) {
			isImmediate := st.AcceptToken > 0 && int(st.AcceptToken) < len(immediate) && immediate[st.AcceptToken]
			newPrio := st.AcceptPriority
			wins := acceptPos < 0 || (acceptPos == acceptStartPos && scanPos > tokenStartPos) || newPrio < acceptPriorityBest || (newPrio == acceptPriorityBest && scanPos >= acceptPos)
			if isImmediate && (disallowImmediate || tokenStartPos > startPos) {
				// An immediate token must start at the scan position. One that
				// would have won after a skipped prefix is recorded, so the
				// caller can try the after-whitespace mode.
				if wins && tokenStartPos > startPos {
					droppedImmediate = true
				}
			} else if wins {
				acceptPos = scanPos
				acceptRow = scanRow
				acceptCol = scanCol
				acceptStartPos = tokenStartPos
				acceptStartRow = tokenStartRow
				acceptStartCol = tokenStartCol
				acceptSymbol = st.AcceptToken
				acceptSkip, acceptEnd = st.Skip, st.AcceptEnd
				acceptPriorityBest = newPrio
			}
		}

		var b byte
		var r rune
		var size int
		if scanPos >= len(src) {
			// C/lexer.c:110-114, 251-256, 263: at the end of input the lookahead
			// is 0, eof() is true, and advance() does nothing.
			if eofHops > len(states) {
				break
			}
			if st.EOF >= 0 {
				curState = st.EOF
				eofHops++
				// HEURISTIC. In C the state after an end transition is
				// ACCEPT_TOKEN(ts_builtin_sym_end), and the last accept wins, so an
				// earlier zero-width accept of the start state (a token that can
				// match nothing) does not survive. The blob keeps the end accept
				// only as AcceptEOF, which blobs from older generator runs omit;
				// so the end transition itself is read as that accept. The rule is
				// needed where a state accepts a token and also has "if (eof)" (18
				// pinned states: caddy, csv, ledger, nginx, nushell, yaml); C's end
				// accept comes last there too, so the result is C's. It differs from
				// C where the importer invents an end transition (341 states; known
				// difference).
				if int(curState) < len(states) && curState >= 0 {
					if tg := &states[curState]; tg.AcceptToken == 0 && !tg.Skip {
						acceptPos = scanPos
						acceptRow = scanRow
						acceptCol = scanCol
						acceptStartPos = tokenStartPos
						acceptStartRow = tokenStartRow
						acceptStartCol = tokenStartCol
						acceptSymbol = 0
						acceptSkip, acceptEnd = false, tg.AcceptEnd
						acceptPriorityBest = tg.AcceptPriority
					}
				}
				continue
			}
			// C takes no other step at the end of input (the tests carry "!eof"),
			// except a bare character 0 in an ADVANCE_MAP (see ccNulNext).
			next := ccNulNext(st)
			if next < 0 {
				next = st.Default // tables from the grammar generator; none in C tables
			}
			if next < 0 {
				break
			}
			eofHops++
			curState = next
			continue
		} else {
			eofHops = 0
			b = src[scanPos]
			if b < 0x80 {
				r = rune(b)
				size = 1
			} else {
				r, size = utf8.DecodeRune(src[scanPos:])
				if r == utf8.RuneError && size == 1 {
					// C/lexer.c:129-142: an ill-formed sequence is lookahead -1 (TS_DECODE_ERROR), one byte (140-142).
					r = -1
				}
			}
		}
		nextState := int32(-1)
		skipTransition := false
		if b < 0x80 && ascii != nil && int(curState) < len(ascii) {
			v := ascii[curState][b]
			if v != LexAsciiNoMatch {
				nextState = v & ^LexAsciiSkipBit
				skipTransition = v&LexAsciiSkipBit != 0
			}
		} else {
			for i := range st.Trans {
				if tr := &st.Trans[i]; tr.Has(r) {
					nextState = int32(tr.Next)
					skipTransition = tr.Skip
					break
				}
			}
		}
		if nextState < 0 && r < 0 {
			nextState, skipTransition = ccInvalidNext(st)
		}
		// Default transitions do not skip.
		skipTransition = skipTransition && nextState >= 0
		if nextState < 0 && st.Default >= 0 {
			nextState = st.Default
			skipTransition = false
		}
		if nextState < 0 {
			break
		}

		scanPos += size
		if r == '\n' {
			scanRow++
			scanCol = 0
		} else {
			scanCol += uint32(size)
		}

		// Staying in one state keeps acceptance, priority and token start, so a
		// run of ASCII self-transitions (including newlines and non-accepting
		// SKIP runs) can be scanned in one loop; the last acceptance is recorded
		// at the top of the next iteration. Non-ASCII, default, accepting SKIP,
		// and changed-state transitions stay scalar.
		if size > 0 && b < 128 && nextState == curState && ascii != nil && int(curState) < len(ascii) &&
			(!skipTransition || (st.AcceptToken == 0 && !st.Skip && !st.AcceptEnd)) {
			want := curState
			if skipTransition {
				want |= LexAsciiSkipBit
			}
			if n, nl, lastNL := scanAsciiSelfRun32(src[scanPos:], &ascii[curState], want); n > 0 {
				if nl > 0 {
					scanRow += nl
					scanCol = uint32(n - 1 - lastNL)
				} else {
					scanCol += uint32(n)
				}
				scanPos += n
			}
		}

		if skipTransition {
			// C SKIP(state) consumes and resets the token start. It does not reset
			// the accepted token: ts_lexer_finish moves the token start back to the
			// token end (C/lexer.c:455-457), so the token is empty. An accept of the
			// generator's own skip states (acceptSkip) is dropped as before.
			tokenStartPos = scanPos
			tokenStartRow = scanRow
			tokenStartCol = scanCol
			if acceptSkip {
				acceptPos = -1
				acceptSymbol = 0
				acceptSkip, acceptEnd = false, false
			} else if acceptPos >= 0 {
				acceptStartPos, acceptStartRow, acceptStartCol = acceptPos, acceptRow, acceptCol
			}
		}

		curState = nextState
	}

	if acceptPos < 0 && eofHops > 0 {
		// Older blobs omit end-token acceptance. Keep their end-chain
		// fallback when no state records an acceptance.
		acceptPos = scanPos
		acceptRow = scanRow
		acceptCol = scanCol
		acceptStartPos = tokenStartPos
		acceptStartRow = tokenStartRow
		acceptStartCol = tokenStartCol
		acceptSymbol = 0
		acceptSkip = true
	}

	// C/lexer.c:459-470 ts_lexer_finish: the lookahead end is one byte past the
	// cursor, plus four when the lookahead there is an invalid sequence.
	frontier := uint64(scanPos) + 1
	if scanPos < len(src) && src[scanPos] >= utf8.RuneSelf {
		if r, size := utf8.DecodeRune(src[scanPos:]); r == utf8.RuneError && size == 1 {
			frontier += 4
		}
	}
	lookaheadEnd := uint32(^uint32(0))
	if frontier <= uint64(^uint32(0)) {
		lookaheadEnd = uint32(frontier)
	}
	if acceptPos > 0 && lookaheadEnd < uint32(acceptPos) {
		lookaheadEnd = uint32(acceptPos)
	}

	if acceptPos < 0 {
		fail[0] = NewLength(uint32(tokenStartPos), tokenStartRow, tokenStartCol)
		fail[1] = NewLength(uint32(scanPos), scanRow, scanCol)
		*out = Token{LookaheadEnd: lookaheadEnd}
		return false
	}

	// A skipped run is returned with symbol 0.
	*out = Token{
		Symbol:       acceptSymbol,
		BuiltinEnd:   acceptEnd,
		StartByte:    uint32(acceptStartPos),
		EndByte:      uint32(acceptPos),
		StartRow:     acceptStartRow,
		StartCol:     acceptStartCol,
		EndRow:       acceptRow,
		EndCol:       acceptCol,
		LookaheadEnd: lookaheadEnd,

		DroppedImmediate: droppedImmediate,
	}
	if acceptSkip {
		out.Symbol = 0
	}
	return true
}

// scanKeywordAscii16 runs a prepared 16-bit ASCII keyword DFA starting after
// the first byte (startPos) has already transitioned from state 0 to curState.
// Returns handled=false to fall back to scanDFA16 on non-ASCII bytes, skip
// transitions, or EOF/NUL transitions.
func scanKeywordAscii16(states []lexState, ascii [][128]int16, src []byte, startPos int, curState int32) (sym Symbol, endByte uint32, handled bool) {
	_ = ascii[len(states)-1]
	scanPos := startPos + 1
	acceptPos := -1
	var acceptSym Symbol
	var acceptSkip bool
	acceptPrio := int16(32767)
	for uint(curState) < uint(len(states)) {
		st := &states[curState]
		if st.acceptToken > 0 || st.flags != 0 {
			if st.flags&lexFlagAcceptEnd != 0 {
				return 0, 0, false
			}
			if st.acceptToken > 0 || st.flags&lexFlagSkip != 0 || (st.flags&lexFlagAcceptEOF != 0 && scanPos >= len(src)) {
				if acceptPos < 0 || st.acceptPriority < acceptPrio || (st.acceptPriority == acceptPrio && scanPos >= acceptPos) {
					acceptPos = scanPos
					acceptSym = st.acceptToken
					acceptSkip = st.flags&lexFlagSkip != 0
					acceptPrio = st.acceptPriority
				}
			}
		}
		if scanPos >= len(src) {
			if st.eof >= 0 || st.end >= 0 {
				return 0, 0, false
			}
			break
		}
		b := src[scanPos]
		if b >= 0x80 {
			return 0, 0, false
		}
		v := ascii[curState][b]
		if v == lexAscii16NoMatch {
			if st.def >= 0 {
				curState = st.def
				scanPos++
				continue
			}
			break
		}
		if v < 0 {
			return 0, 0, false
		}
		scanPos++
		curState = int32(v)
	}
	if acceptPos < 0 || acceptSkip {
		return 0, 0, true
	}
	return acceptSym, uint32(acceptPos), true
}

// scanLine handles the single-line case (and leading multiline skipped ASCII
// whitespace) of C/parser.c:505 ts_parser__lex. Only a final, highest-priority
// ordinary accept without a default step can decide the token without tracking
// earlier accepts. Leave EOF, immediate tokens, non-skipped newlines and
// ambiguous results to the complete scan.
func (p *Parser) scanLine(state uint32, pos int, row, col uint32, out *Token) bool {
	t := p.t
	if len(t.ImmediateTokens) != 0 || uint(pos) >= uint(len(p.src)) || uint64(len(p.src)) > 1<<32-1 {
		return false
	}
	skipN := 0
	if uint(state) < uint(len(t.lexStates)) && t.lexStates[state].flags&lexFlagSelfSkipSpaces != 0 {
		if b0 := p.src[pos]; b0 == ' ' || b0 == '\t' || b0 == '\n' || b0 == '\r' {
			skipN = int(ScanSpacesAscii(p.src[pos:]))
			if pos+skipN >= len(p.src) {
				return false
			}
		}
	}
	startPos := pos + skipN
	// Each row is an array of 128 consecutive int16s. The kernel checks
	// both indices before reading the flat view and never retains it.
	rows := unsafe.Slice(&t.LexAscii16[0][0], len(t.LexAscii16)*128)
	src := p.src[startPos:]
	r := ScanAsciiLine(src[:min(len(src), 256)], rows, state)
	if r == 0 {
		return false
	}
	st := &t.lexStates[r>>32]
	if st.flags&lexFlagLineAccept == 0 {
		return false
	}
	tokRow, tokCol := row, col
	if skipN > 0 {
		delta := burstLength(p.src[pos:startPos])
		tokRow += delta.row
		if delta.row > 0 {
			tokCol = delta.col
		} else {
			tokCol += delta.col
		}
	}
	start, end := uint32(uint16(r>>16)), uint32(uint16(r))
	*out = Token{
		Symbol:    st.acceptToken,
		StartByte: uint32(startPos) + start, EndByte: uint32(startPos) + end,
		StartRow: tokRow, StartCol: tokCol + start, EndRow: tokRow, EndCol: tokCol + end,
		LookaheadEnd: uint32(startPos) + end + 1,
	}
	return true
}

// scanDFA16 is scanDFA over the compact states and the compact 16-bit ASCII
// fast-path table (256 bytes/state instead of 512); dfa has the transitions.
// Precondition: len(ascii) == len(dfa) == len(states) and len(states) <= lexAscii16MaxStates.
func scanDFA16(states []lexState, dfa []LexDFAState, ascii [][128]int16, src []byte, startState uint32, startPos int, startRow, startCol uint32, out *Token, fail *[2]Length) bool {
	return scanDFA16WithImmediate(states, dfa, ascii, src, startState, startPos, startRow, startCol, nil, false, out, fail)
}

func scanDFA16WithImmediate(states []lexState, dfa []LexDFAState, ascii [][128]int16, src []byte, startState uint32, startPos int, startRow, startCol uint32, immediate []bool, disallowImmediate bool, out *Token, fail *[2]Length) bool {
	curState := int32(startState)
	if len(states) == 0 || len(ascii) < len(states) || uint(curState) >= uint(len(states)) {
		*out = Token{}
		start := NewLength(uint32(startPos), startRow, startCol)
		fail[0], fail[1] = start, start
		return false
	}
	_ = ascii[len(states)-1]

	scanPos, scanRow, scanCol := startPos, startRow, startCol
	if startPos == 0 && len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		scanPos, scanCol = 3, startCol+3
	}
	tokenStartPos, tokenStartRow, tokenStartCol := scanPos, scanRow, scanCol

	acceptPos := -1
	var acceptSkip bool
	acceptPriorityBest := int16(32767)
	droppedImmediate := false // Token.DroppedImmediate, as in scanDFAWithImmediate

	eofHops := 0
	for uint(curState) < uint(len(states)) {
		st := &states[curState]

		if st.acceptToken > 0 || st.flags != 0 {
			if st.acceptToken > 0 || st.flags&(lexFlagSkip|lexFlagAcceptEnd) != 0 || (st.flags&lexFlagAcceptEOF != 0 && scanPos >= len(src)) {
				isImmediate := st.acceptToken > 0 && int(st.acceptToken) < len(immediate) && immediate[st.acceptToken]
				newPrio := st.acceptPriority
				wins := acceptPos < 0 || (out.EndByte == out.StartByte && scanPos > tokenStartPos) || newPrio < acceptPriorityBest || (newPrio == acceptPriorityBest && scanPos >= acceptPos)
				if isImmediate && (disallowImmediate || tokenStartPos > startPos) {
					if wins && tokenStartPos > startPos {
						droppedImmediate = true
					}
				} else if wins {
					acceptPos = scanPos
					acceptSkip = st.flags&lexFlagSkip != 0
					acceptPriorityBest = newPrio
					out.Symbol = st.acceptToken
					out.BuiltinEnd = st.flags&lexFlagAcceptEnd != 0
					out.StartByte = uint32(tokenStartPos)
					out.EndByte = uint32(scanPos)
					out.StartRow = tokenStartRow
					out.StartCol = tokenStartCol
					out.EndRow = scanRow
					out.EndCol = scanCol
				}
			}
		}

		var b byte
		var r rune
		var size int
		nextState := int32(-1)
		skipTransition := false
		if scanPos >= len(src) {
			if eofHops > len(states) {
				break
			}
			if st.eof >= 0 {
				curState = st.eof
				eofHops++
				if int(curState) < len(states) && curState >= 0 {
					if tg := &states[curState]; tg.acceptToken == 0 && tg.flags&lexFlagSkip == 0 {
						acceptPos = scanPos
						acceptSkip = false
						acceptPriorityBest = tg.acceptPriority
						out.Symbol = 0
						out.BuiltinEnd = tg.flags&lexFlagAcceptEnd != 0
						out.StartByte = uint32(tokenStartPos)
						out.EndByte = uint32(scanPos)
						out.StartRow = tokenStartRow
						out.StartCol = tokenStartCol
						out.EndRow = scanRow
						out.EndCol = scanCol
					}
				}
				continue
			}
			if st.end < 0 {
				break
			}
			eofHops++
			curState = st.end
			continue
		}
		eofHops = 0
		b = src[scanPos]
		if b < 0x80 {
			if v := ascii[curState][b]; v != lexAscii16NoMatch {
				nextState = int32(uint16(v) & 0x7fff)
				skipTransition = v < 0
				r = rune(b)
				size = 1
				goto matched
			}
			if st.def < 0 {
				break
			}
			nextState = st.def
			r = rune(b)
			size = 1
			goto matched
		}
		r, size = utf8.DecodeRune(src[scanPos:])
		if r == utf8.RuneError && size == 1 {
			r = -1
		}
		{
			trans := dfa[curState].Trans
			for i := range trans {
				if tr := &trans[i]; tr.Has(r) {
					nextState = int32(tr.Next)
					skipTransition = tr.Skip
					break
				}
			}
			if nextState < 0 && r < 0 {
				nextState, skipTransition = ccInvalidNextTrans(trans)
			}
		}
		skipTransition = skipTransition && nextState >= 0
		if nextState < 0 && st.def >= 0 {
			nextState = st.def
			skipTransition = false
		}
		if nextState < 0 {
			break
		}

	matched:
		scanPos += size
		if r == '\n' {
			scanRow++
			scanCol = 0
		} else {
			scanCol += uint32(size)
		}

		if size > 0 && nextState == curState &&
			(!skipTransition || (st.acceptToken == 0 && st.flags&(lexFlagSkip|lexFlagAcceptEnd) == 0)) {
			if !skipTransition && st.wideFlags&lexWideValid != 0 {
				if n := scanWideSelfRun(src[scanPos:], st.wideFlags, st.wideStop0, st.wideStop1); n > 0 {
					if scanPos+n == len(src) && acceptPos >= 0 && st.wideFlags&lexWideDeadEOF != 0 {
						scanPos = len(src)
						break
					}
					if st.wideFlags&lexWideNLSelf != 0 {
						chunk := src[scanPos : scanPos+n]
						if lastNL := bytes.LastIndexByte(chunk, '\n'); lastNL >= 0 {
							scanRow += uint32(bytes.Count(chunk[:lastNL+1], newlineBytes))
							scanCol = uint32(n - 1 - lastNL)
						} else {
							scanCol += uint32(n)
						}
					} else {
						scanCol += uint32(n)
					}
					scanPos += n
				}
			} else if b < 128 {
				tail := src[scanPos:]
				if len(tail) >= 16 {
					if !skipTransition && st.flags&lexFlagSelfIdent != 0 {
						if n := int(ScanIdentAscii(tail)); n > 0 {
							scanPos += n
							scanCol += uint32(n)
							tail = src[scanPos:]
						}
					} else if ((skipTransition && st.flags&lexFlagSelfSkipSpaces != 0) || (!skipTransition && st.flags&lexFlagSelfSpaces != 0)) {
						if n := int(ScanSpacesAscii(tail)); n > 0 {
							delta := burstLength(tail[:n])
							scanRow += delta.row
							if delta.row > 0 {
								scanCol = delta.col
							} else {
								scanCol += delta.col
							}
							scanPos += n
							tail = src[scanPos:]
						}
					}
				}
				want := curState
				if skipTransition {
					want = int32(int16(curState) | lexAscii16SkipBit)
				}
				if n, nl, lastNL := scanAsciiSelfRun16(tail, &ascii[curState], want); n > 0 {
					if nl > 0 {
						scanRow += nl
						scanCol = uint32(n - 1 - lastNL)
					} else {
						scanCol += uint32(n)
					}
					scanPos += n
				}
			}
		}

		if skipTransition {
			tokenStartPos = scanPos
			tokenStartRow = scanRow
			tokenStartCol = scanCol
			if acceptSkip {
				acceptPos = -1
				acceptSkip = false
				out.Symbol = 0
				out.BuiltinEnd = false
			} else if acceptPos >= 0 {
				out.StartByte = out.EndByte
				out.StartRow = out.EndRow
				out.StartCol = out.EndCol
			}
		}

		curState = nextState
	}

	if acceptPos < 0 && eofHops > 0 {
		acceptPos = scanPos
		acceptSkip = true
		out.Symbol = 0
		out.BuiltinEnd = false
		out.StartByte = uint32(tokenStartPos)
		out.EndByte = uint32(scanPos)
		out.StartRow = tokenStartRow
		out.StartCol = tokenStartCol
		out.EndRow = scanRow
		out.EndCol = scanCol
	}

	frontier := uint64(scanPos) + 1
	if scanPos < len(src) && src[scanPos] >= utf8.RuneSelf {
		if r, size := utf8.DecodeRune(src[scanPos:]); r == utf8.RuneError && size == 1 {
			frontier += 4
		}
	}
	lookaheadEnd := uint32(^uint32(0))
	if frontier <= uint64(^uint32(0)) {
		lookaheadEnd = uint32(frontier)
	}
	if acceptPos > 0 && lookaheadEnd < uint32(acceptPos) {
		lookaheadEnd = uint32(acceptPos)
	}

	if acceptPos < 0 {
		fail[0] = NewLength(uint32(tokenStartPos), tokenStartRow, tokenStartCol)
		fail[1] = NewLength(uint32(scanPos), scanRow, scanCol)
		*out = Token{LookaheadEnd: lookaheadEnd}
		return false
	}

	out.LookaheadEnd = lookaheadEnd
	out.DroppedImmediate = droppedImmediate
	if acceptSkip {
		out.Symbol = 0
	}
	return true
}

// ccInvalidNext is the transition that C takes on lookahead -1 (an
// ill-formed UTF-8 sequence). HEURISTIC. Over the 118,580 lex states of the
// 241 pinned parser.c files it differs from C in 21 states on the range lists
// the core walks (org 19, gitattributes 1, http 1) and in 20 on the lists
// before adjacent ranges of one target are merged; the rule of the first fix
// differed in 3,015.
// -1 is below every range, so C takes a step on it only from a test without a
// lower bound. The generator writes a negated set as "lookahead != 0 && ...",
// which the importer keeps as ranges that start at code point 1 and cover all
// but a few code points; the target whose ranges start at 1 and cover all but
// 256 code points is taken, and a lone [0,0] range ("lookahead == 0") is
// ignored. The blob does not keep the form of the test, so it cannot tell
// every C condition apart. A range that starts at 0 comes from several forms:
// "(!eof && lookahead <= x)" and a bare "if (!eof)" hold for -1; a set test,
// "(!eof && set_contains(...))", does not, because -1 is in no set. So the
// rule rejects a target with a range that starts at 0. The scan finds no
// state with a [0,0x10FFFF] range. The states the rule misses: in org a
// negated set function, "!..._character_set_N(lookahead)", whose ranges cover
// less than the rule asks; in gitattributes a guarded range from 0; in http a
// [0,0] range that the blob merges with [1,8], so that it is no longer alone.
// Exact repair: keep C's step for -1 at import.
// When several targets qualify (their ranges overlap), C takes the first
// condition that holds, in source order. The rule's tie-break is the target
// whose first range starting at code point 1 comes first, with that range's
// SKIP flag. That is part of the heuristic: a condition such as
// "lookahead != 0 && lookahead != 1" holds for -1 but imports from code point
// 2, and "lookahead == 1" starts at 1 but does not hold for -1.
// A target can qualify only if one of its ranges starts at code point 1, so
// the first pass collects the targets that have such a range, in order, and
// the second pass sums their coverage: two linear passes while at most
// ccInvalidSlots targets have one. A state with more of them takes
// ccInvalidNextAll, which computes the same rule with one pass per target. In
// the pinned states no state has more than one such target, so none takes it.
func ccInvalidNext(st *LexDFAState) (int32, bool) {
	return ccInvalidNextTrans(st.Trans)
}

func ccInvalidNextTrans(trans []LexTrans) (int32, bool) {
	var cand [ccInvalidSlots]int
	var skip [ccInvalidSlots]bool
	n := 0
	for i := range trans {
		t := &trans[i]
		if !t.startsAtOne() {
			continue
		}
		seen := false
		for j := 0; j < n; j++ {
			if cand[j] == t.Next {
				seen = true
				break
			}
		}
		if seen {
			continue
		}
		if n == ccInvalidSlots {
			return ccInvalidNextAllTrans(trans)
		}
		cand[n], skip[n] = t.Next, t.Skip
		n++
	}
	if n == 0 {
		return -1, false
	}
	var covered [ccInvalidSlots]int64
	var fromZero [ccInvalidSlots]bool
	for i := range trans {
		t := &trans[i]
		for j := 0; j < n; j++ {
			if cand[j] == t.Next {
				t.coverage(&covered[j], &fromZero[j])
				break
			}
		}
	}
	// cand is in the order of each target's first range that starts at 1.
	for j := 0; j < n; j++ {
		if covered[j] >= ccInvalidCover && !fromZero[j] {
			return int32(cand[j]), skip[j]
		}
	}
	return -1, false
}

// startsAtOne reports whether a range of the set starts at code point 1.
func (t *LexTrans) startsAtOne() bool {
	for _, r := range t.Ranges() {
		if r.Lo >= 1 {
			return r.Lo == 1
		}
	}
	return false
}

// coverage adds the number of characters of the set to covered, without a
// lone [0,0], and sets fromZero when another range starts at 0.
func (t *LexTrans) coverage(covered *int64, fromZero *bool) {
	for _, r := range t.Ranges() {
		if r.Lo == 0 && r.Hi == 0 {
			continue
		}
		*covered += int64(r.Hi) - int64(r.Lo) + 1
		if r.Lo == 0 {
			*fromZero = true
		}
	}
}

// ccInvalidNextAll is ccInvalidNext without the limit on the number of
// targets: for each target that has a range starting at code point 1, in the
// order of those ranges, it sums the target's ranges in one pass and returns
// the first target that qualifies. Its cost can reach the square of the number
// of transitions: one pass per such target, and for each range that starts at
// code point 1 a scan of the earlier transitions to see whether its target was
// already summed.
func ccInvalidNextAll(st *LexDFAState) (int32, bool) {
	return ccInvalidNextAllTrans(st.Trans)
}

func ccInvalidNextAllTrans(trans []LexTrans) (int32, bool) {
	for i := range trans {
		t := &trans[i]
		if !t.startsAtOne() {
			continue
		}
		again := false
		for j := 0; j < i; j++ {
			if trans[j].Next == t.Next && trans[j].startsAtOne() {
				again = true
				break
			}
		}
		if again {
			continue
		}
		var covered int64
		fromZero := false
		for k := range trans {
			if u := &trans[k]; u.Next == t.Next {
				u.coverage(&covered, &fromZero)
			}
		}
		if covered >= ccInvalidCover && !fromZero {
			return int32(t.Next), t.Skip
		}
	}
	return -1, false
}

const (
	// ccInvalidSlots is the number of targets with a range starting at code
	// point 1 that ccInvalidNext handles in two passes.
	ccInvalidSlots = 8
	// ccInvalidCover is the coverage a target needs: every code point but 256.
	ccInvalidCover = 0x110000 - 256
	// ccNulMapRanges is the number of leading simple ranges from which the
	// generator writes an ADVANCE_MAP.
	ccNulMapRanges = 8
)

// ccNulNext is the step on character 0 at the end of input, or -1. HEURISTIC:
// the blob does not say which step C takes there, so the rule rebuilds what
// the generator wrote. Over the 118,580 pinned lex states it gives C's step in
// every state, on the range lists the core walks and on the lists before
// adjacent ranges of one target are merged. The rule of the second fix
// differed in 2 states (http, bitbake), that of the first in 129, and "never"
// in 61.
// At the end of input C's lookahead is 0 and eof is true. A generated test
// "(!eof && lookahead == 0)" or "!eof && ..." is false there, and so is a
// range test; only a bare character 0 in an ADVANCE_MAP (no "!eof"), or the
// bare "lookahead == 0" of old generators, holds. The importer drops the
// "!eof" operand (cmd/ts2go/lex_dfa.go:1126-1156), so the blob keeps a range
// that starts at 0 for each form and for ADVANCE_MAP alike. C writes the
// "!eof" test in states with a catch-all and in states without one, so a
// catch-all does not tell the forms apart. The map does.
// The generator sorts a state's transitions with the simple ones first: not a
// SKIP, and every range of the character set at most two code points wide and
// not above 0xFFFF. When the leading simple transitions hold at least 8
// ranges it writes them as an ADVANCE_MAP and the rest as "if" tests
// (tree-sitter, crates/generate/src/render.rs, the block that sets
// leading_simple_transition_range_count). The importer copies the map's pairs
// in source order. So the rule counts the leading ranges of that kind. The
// range that ends the run can belong to a transition whose first ranges looked
// simple. A transition has one target, and its character set lists its
// ranges in ascending order with gaps between them. So when the ending range
// is not a SKIP, the ranges just before it that have its target and lie below
// it with a gap leave the run, one by one; a range that does not lie below the
// next one with a gap belongs to another transition, and the walk stops.
// With at least 8 ranges left, the range that starts at 0 is a map entry, and
// C takes its step at the end of input.
// What a looser rule did: http's first lex state begins with the guarded
// "(!eof && lookahead == 0)", four single characters and three single
// characters of a transition that goes on with wider ranges. Counting those
// three gave 8, the step was taken, and it accepted an empty token at the end
// of input again and again.
// What the blob cannot tell: the generator can emit two transitions with one
// target (states merged by minimization), for example a map that ends with
// 14 -> 8 followed by "16 <= lookahead && lookahead <= 18" -> 8. The blob
// holds the same ranges as for one transition {14, 16-18} -> 8, which is not
// a map entry. The rule reads it as one transition. A real case of two such
// transitions is angular's lex state 14, where the second transition's range
// lies below the first's, so the rule keeps the map. The blob also merges
// consecutive map entries of one target into one range (entries 2 to 8, each
// -> 2, become [2,8] -> 2), which shortens the run and can hide a map that C
// has. Over the 116,537 pinned states without an end transition the rule gives
// C's step in every state.
// Exact repair: keep C's end-of-input step at import.
func ccNulNext(st *LexDFAState) int32 {
	return ccNulNextTrans(st.Trans)
}

func ccNulNextTrans(trans []LexTrans) int32 {
	// run counts the leading simple ranges. at and k are the transition and its
	// range that end the run.
	run, at, k := 0, 0, 0
	for ; at < len(trans); at++ {
		rs := trans[at].Ranges()
		k = 0
		for k < len(rs) && !trans[at].Skip && rs[k].Hi-rs[k].Lo <= 1 && rs[k].Hi <= 0xFFFF {
			k++
		}
		run += k
		if k < len(rs) {
			break
		}
	}
	if at < len(trans) && !trans[at].Skip {
		next, lo := trans[at].Next, trans[at].Ranges()[k].Lo
		for run > 0 {
			if k == 0 {
				at--
				k = len(trans[at].Ranges())
			}
			k--
			prev := trans[at].Ranges()[k]
			if trans[at].Next != next || prev.Hi+1 >= lo {
				break
			}
			run--
			lo = prev.Lo
		}
	}
	if run < ccNulMapRanges {
		return -1
	}
	for i := range trans {
		for _, r := range trans[i].Ranges() {
			if run == 0 {
				return -1
			}
			run--
			if r.Lo == 0 {
				return int32(trans[i].Next)
			}
		}
	}
	return -1
}
