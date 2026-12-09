package engine

import (
	"bytes"
	"unicode/utf8"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/lexrun"
)

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

// Point is a row/column position in source text.
type Point struct {
	Row    uint32
	Column uint32
}

// Token is a lexed token with position info.
type Token struct {
	// Field order packs the three exported flags, the lex flag byte, and the
	// 16-bit symbol into one word so Token stays at 64 bytes. Tokens are
	// copied by value on every election and dispatch, so the size shows up
	// directly as copy cost.
	Text       string
	StartByte  uint32
	EndByte    uint32
	StartPoint Point
	EndPoint   Point
	// lexerLookaheadEndByte is the farthest byte inspected while selecting a
	// lexed token. Synthetic missing tokens retain that token's frontier.
	lexerLookaheadEndByte uint32
	// missingStackRef is a one-based index into the parser's missing-stack
	// anchor table, which records the stack position before padding for a
	// synthetic recovery token. Real/EOF tokens normally leave it zero; all
	// bits set marks a dropped unlexable prefix until token commitment.
	missingStackRef uint32
	// ExternalScannerStartByte is the byte offset where that scanner call
	// began, before scanner-side skip advances moved StartByte forward.
	ExternalScannerStartByte uint32
	lexerSkippedPrefixStart  uint32
	Symbol                   Symbol
	Missing                  bool
	// NoLookahead marks a synthetic EOF used to force EOF-table reductions
	// without consuming input, matching tree-sitter's lex_state = -1.
	NoLookahead bool
	// ExternalScannerToken marks tokens produced by an external scanner.
	ExternalScannerToken bool
	// lexFlags packs the unexported provenance bits; see tokenLexFlags.
	lexFlags tokenLexFlags
}

// tokenLexFlags packs the unexported Token provenance bits into one byte so
// Token stays at 64 bytes.
type tokenLexFlags uint8

const (
	// tokenFlagMissingDependencyExact marks a synthetic missing token whose
	// missing-stack anchor is exact.
	tokenFlagMissingDependencyExact tokenLexFlags = 1 << iota
	// tokenFlagSkippedPrefix records that the DFA consumed one or more skip
	// transitions before producing this token.
	tokenFlagSkippedPrefix
	// tokenFlagErrorModeLexed proves that the active DFA source produced this
	// recovery token while parser state zero selected the error lex mode.
	tokenFlagErrorModeLexed
	// tokenFlagInternalDFALexed proves that Lexer.scan accepted this token
	// from the internal DFA. External, generated, missing, and EOF tokens
	// omit it.
	tokenFlagInternalDFALexed
	// tokenFlagKeyword records the keyword promotion path.
	tokenFlagKeyword
	// tokenFlagDependsOnColumn records that the external scanner read
	// ExternalLexer.Column while it produced this token, so the token's
	// identity depends on its code-point column. It mirrors C
	// tree-sitter's Lexer.did_get_column (lexer.h), which parser.c copies
	// into called_get_column for a successful external scan only. Internal
	// DFA tokens never carry it.
	tokenFlagDependsOnColumn
	// tokenFlagErrorModeRetried records a normal DFA failure followed by
	// ERROR_STATE lexing. The token source must retry the external scanner
	// in that mode before accepting the internal fallback token.
	tokenFlagErrorModeRetried
	// tokenFlagExternalErrorFallback marks an external token accepted after
	// normal DFA lexing failed and the source retried in ERROR_STATE.
	tokenFlagExternalErrorFallback
)

// lexFlagIf returns flag when on is true and zero otherwise.
func lexFlagIf(on bool, flag tokenLexFlags) tokenLexFlags {
	if on {
		return flag
	}
	return 0
}

func (t *Token) setLexFlag(flag tokenLexFlags, on bool) {
	if on {
		t.lexFlags |= flag
	} else {
		t.lexFlags &^= flag
	}
}

func (t Token) missingDependencyExact() bool { return t.lexFlags&tokenFlagMissingDependencyExact != 0 }
func (t Token) lexerSkippedPrefix() bool     { return t.lexFlags&tokenFlagSkippedPrefix != 0 }
func (t Token) lexerErrorModeLexed() bool    { return t.lexFlags&tokenFlagErrorModeLexed != 0 }
func (t Token) lexerDroppedInput() bool      { return !t.Missing && t.missingStackRef == ^uint32(0) }

func (t Token) lexerInternalDFALexed() bool { return t.lexFlags&tokenFlagInternalDFALexed != 0 }
func (t Token) isKeyword() bool             { return t.lexFlags&tokenFlagKeyword != 0 }

// dependsOnColumn reports whether the external scanner read the code-point
// column while it produced this token. See tokenFlagDependsOnColumn.
func (t Token) dependsOnColumn() bool { return t.lexFlags&tokenFlagDependsOnColumn != 0 }

func bytesToStringNoCopy(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(b), len(b))
}

// Lexer tokenizes source text using a table-driven DFA.
type Lexer struct {
	states          []LexState
	language        *Language    // unconditional end states, if present
	asciiTable      [][128]int32 // ASCII fast-path transition table (nil = not available)
	source          []byte
	pos             int
	row             uint32
	col             uint32
	immediateTokens []bool // symbol IDs that are token.immediate(); rejected after whitespace skip
	zeroWidthTokens []bool // symbol IDs whose terminal pattern can intentionally match empty input

	// Set by scan on failure: where the token attempt began after the DFA
	// consumed skip (whitespace) transitions.
	failTokenStartPos int
	failTokenStartRow uint32
	failTokenStartCol uint32
	failTokenEndPos   int
	failTokenEndRow   uint32
	failTokenEndCol   uint32

	// The grammar's most permissive lex state (LexModes[0], C's ERROR_STATE
	// mode). NextWithErrorRuns only emits an error-run token when even this
	// state cannot lex at a position.
	errorRunLexState    uint32
	hasErrorRunLexState bool
	errorModeRetry      bool
}

// NewLexer creates a new Lexer that will tokenize source using the given
// DFA state table.
func NewLexer(states []LexState, source []byte) *Lexer {
	return &Lexer{
		states: states,
		source: source,
	}
}

// newLexer returns a lexer for the language's main DFA and its end states.
func (l *Language) newLexer(source []byte) *Lexer {
	return &Lexer{states: l.lexStates(), language: l, source: source}
}

// Next lexes the next token starting from the given lex state index.
// It automatically skips tokens from states where Skip=true (whitespace).
// Returns a zero-Symbol token with StartByte==EndByte at EOF.
func (l *Lexer) Next(startState uint32) Token {
	return l.next(startState, false)
}

// NextWithErrorRuns behaves like Next, except that bytes for which no
// accepting DFA state exists are not silently dropped: the whole unlexable
// run is consumed and returned as an errorSymbol token. This mirrors C
// ts_parser__lex, which surfaces skipped characters as an error subtree —
// the run starts after any whitespace the DFA legitimately skipped and ends
// at the first position where a token can be lexed (or EOF).
func (l *Lexer) NextWithErrorRuns(startState uint32) Token {
	return l.next(startState, true)
}

func (l *Lexer) next(startState uint32, emitErrorRuns bool) Token {
	return l.nextWithFrontier(startState, emitErrorRuns, 0)
}

// nextWithFrontier carries the largest lexer frontier observed by every
// attempt in one C-style lex call. C updates lookahead_end_byte after each
// internal, external, and error-mode attempt, including attempts that fail.
func (l *Lexer) nextWithFrontier(startState uint32, emitErrorRuns bool, lookaheadEndByte uint32) Token {
	l.skipLeadingBOM()
	callStartPos, callStartRow, callStartCol := l.pos, l.row, l.col
	const (
		prefixSkipped uint8 = 1 << iota
		prefixFailed
	)
	var prefixState uint8
	for {
		// EOF check.
		if l.pos >= len(l.source) {
			lookaheadEndByte = maxUint32(lookaheadEndByte, l.lookaheadEndByteAt(l.pos, false))
			tok := Token{
				StartByte:             uint32(l.pos),
				EndByte:               uint32(l.pos),
				StartPoint:            Point{Row: l.row, Column: l.col},
				EndPoint:              Point{Row: l.row, Column: l.col},
				lexerLookaheadEndByte: lookaheadEndByte,
			}
			if prefixState&prefixFailed != 0 {
				tok.missingStackRef = ^uint32(0)
			}
			if prefixState == prefixSkipped {
				tok.setLexFlag(tokenFlagSkippedPrefix, true)
				tok.lexerSkippedPrefixStart = uint32(callStartPos)
			}
			return tok
		}

		tokenStartPos := l.pos
		tokenStartRow := l.row
		tokenStartCol := l.col

		var tok Token
		ok := l.scanInto(startState, tokenStartPos, tokenStartRow, tokenStartCol, &tok)
		lookaheadEndByte = maxUint32(lookaheadEndByte, tok.lexerLookaheadEndByte)
		if ok {
			if tok.Symbol == 0 && (!tok.lexerInternalDFALexed() || l.pos >= len(l.source)) {
				if l.pos <= tokenStartPos {
					prefixState &^= prefixSkipped
					prefixState |= prefixFailed
					l.skipOneRune()
				} else {
					prefixState |= prefixSkipped
				}
				continue
			}
			if prefixState&prefixSkipped != 0 {
				tok.setLexFlag(tokenFlagSkippedPrefix, true)
				tok.lexerSkippedPrefixStart = uint32(callStartPos)
			}
			tok.lexerLookaheadEndByte = lookaheadEndByte
			if prefixState&prefixFailed != 0 {
				tok.missingStackRef = ^uint32(0)
			}
			return tok
		}
		prefixState &^= prefixSkipped

		if emitErrorRuns && l.hasErrorRunLexState && l.errorModeRetry && startState != l.errorRunLexState {
			l.pos, l.row, l.col = callStartPos, callStartRow, callStartCol
			tok := l.nextWithFrontier(l.errorRunLexState, true, lookaheadEndByte)
			tok.setLexFlag(tokenFlagErrorModeRetried, true)
			return tok
		}
		if emitErrorRuns && l.hasErrorRunLexState && !l.canLexAt(l.errorRunLexState, tokenStartPos, tokenStartRow, tokenStartCol, &lookaheadEndByte) {
			return l.errorRunToken(&lookaheadEndByte)
		}
		// No accepting state was found. Skip one rune as error recovery.
		prefixState |= prefixFailed
		l.skipOneRune()
	}
}

func (l *Lexer) skipLeadingBOM() {
	if l == nil || l.pos != 0 || !bytes.HasPrefix(l.source, utf8BOM) {
		return
	}
	l.pos = len(utf8BOM)
	l.col = uint32(len(utf8BOM))
}

// canLexAt reports whether the DFA can lex a token (or whitespace skip)
// starting at the given position, without moving the lexer.
func (l *Lexer) canLexAt(lexState uint32, pos int, row, col uint32, frontier *uint32) bool {
	savedPos, savedRow, savedCol := l.pos, l.row, l.col
	var tok Token
	ok := l.scanInto(lexState, pos, row, col, &tok)
	if frontier != nil {
		*frontier = maxUint32(*frontier, tok.lexerLookaheadEndByte)
	}
	l.pos, l.row, l.col = savedPos, savedRow, savedCol
	return ok
}

// errorRunToken consumes the unlexable run beginning at the last failed
// scan's token start (i.e. after any whitespace the DFA skipped) and returns
// it as an errorSymbol token.
func (l *Lexer) errorRunToken(frontier *uint32) Token {
	if l.failTokenStartPos > l.pos && l.failTokenStartPos <= len(l.source) {
		l.pos = l.failTokenStartPos
		l.row = l.failTokenStartRow
		l.col = l.failTokenStartCol
	}
	if l.pos >= len(l.source) {
		if frontier != nil {
			*frontier = maxUint32(*frontier, l.lookaheadEndByteAt(l.pos, false))
		}
		return Token{
			StartByte:             uint32(l.pos),
			EndByte:               uint32(l.pos),
			StartPoint:            Point{Row: l.row, Column: l.col},
			EndPoint:              Point{Row: l.row, Column: l.col},
			lexerLookaheadEndByte: frontierValue(frontier),
		}
	}
	startPos, startRow, startCol := l.pos, l.row, l.col

	l.advanceFailedErrorAttempt()
	for l.pos < len(l.source) {
		if l.canLexAt(l.errorRunLexState, l.pos, l.row, l.col, frontier) {
			break
		}
		l.advanceFailedErrorAttempt()
	}
	if frontier != nil {
		*frontier = maxUint32(*frontier, l.lookaheadEndByteAt(l.pos, false))
	}
	return Token{
		Symbol:                errorSymbol,
		Text:                  bytesToStringNoCopy(l.source[startPos:l.pos]),
		StartByte:             uint32(startPos),
		EndByte:               uint32(l.pos),
		StartPoint:            Point{Row: startRow, Column: startCol},
		EndPoint:              Point{Row: l.row, Column: l.col},
		lexerLookaheadEndByte: frontierValue(frontier),
	}
}

func (l *Lexer) advanceFailedErrorAttempt() {
	if l.errorModeRetry && l.failTokenEndPos > l.pos {
		l.pos, l.row, l.col = l.failTokenEndPos, l.failTokenEndRow, l.failTokenEndCol
		return
	}
	l.skipOneRune()
}

// scan runs the DFA from the given start state and position. It returns
// a token and true if an accepting state was reached, or false if not.
// On a skip (whitespace) match, it returns a zero-Symbol token and true.
func (l *Lexer) scan(startState uint32, startPos int, startRow, startCol uint32) (Token, bool) {
	var tok Token
	ok := l.scanInto(startState, startPos, startRow, startCol, &tok)
	return tok, ok
}

// scanInto replaces the complete output token, including when the scan fails.
func (l *Lexer) scanInto(startState uint32, startPos int, startRow, startCol uint32, tok *Token) bool {
	return l.scanContiguousInto(startState, startPos, startRow, startCol, tok)
}

func (l *Lexer) scanContiguous(startState uint32, startPos int, startRow, startCol uint32) (Token, bool) {
	var tok Token
	ok := l.scanContiguousInto(startState, startPos, startRow, startCol, &tok)
	return tok, ok
}

func (l *Lexer) scanContiguousInto(startState uint32, startPos int, startRow, startCol uint32, tok *Token) bool {
	curState := int32(startState)
	if curState < 0 || int(curState) >= len(l.states) {
		*tok = Token{}
		return false
	}

	scanPos := startPos
	scanRow := startRow
	scanCol := startCol
	tokenStartPos := startPos
	tokenStartRow := startRow
	tokenStartCol := startCol
	skippedPrefix := false

	// Track the last accepting state.
	acceptPos := -1
	acceptRow := uint32(0)
	acceptCol := uint32(0)
	acceptStartPos := 0
	acceptStartRow := uint32(0)
	acceptStartCol := uint32(0)
	acceptSymbol := Symbol(0)
	acceptSkip := false
	acceptPriorityBest := int16(32767) // max int16; any real priority beats this

	eofHops := 0
	// Walk the DFA in the same style as tree-sitter START_LEXER/ADVANCE/SKIP.
	for {
		if curState < 0 || int(curState) >= len(l.states) {
			break
		}
		st := &l.states[int(curState)]

		if st.AcceptToken > 0 || st.Skip || (st.AcceptEOF && scanPos >= len(l.source)) || l.language.LexerStateAcceptsEndBeforeEOF(int(curState)) {
			// Reject immediate tokens that matched after whitespace was
			// consumed. Immediate tokens must match at the original position.
			isImmediate := st.AcceptToken > 0 && int(st.AcceptToken) < len(l.immediateTokens) && l.immediateTokens[st.AcceptToken]
			skippedWhitespace := tokenStartPos > startPos
			zeroWidthVisible := st.AcceptToken > 0 && scanPos == tokenStartPos && !l.allowsZeroWidthToken(st.AcceptToken)
			if !(isImmediate && skippedWhitespace) && !zeroWidthVisible {
				newPrio := st.AcceptPriority
				if acceptPos < 0 || (acceptPos == acceptStartPos && scanPos > tokenStartPos) || newPrio < acceptPriorityBest || (newPrio == acceptPriorityBest && scanPos >= acceptPos) {
					acceptPos = scanPos
					acceptRow = scanRow
					acceptCol = scanCol
					acceptStartPos = tokenStartPos
					acceptStartRow = tokenStartRow
					acceptStartCol = tokenStartCol
					acceptSymbol = st.AcceptToken
					acceptSkip = st.Skip
					acceptPriorityBest = newPrio
				}
			}
		}

		if scanPos >= len(l.source) {
			if st.EOF >= 0 && eofHops <= len(l.states) {
				curState = int32(st.EOF)
				eofHops++
				continue
			}
			break
		}
		eofHops = 0

		b := l.source[scanPos]
		var r rune
		var size int
		if b < 0x80 {
			r = rune(b)
			size = 1
		} else {
			r, size = utf8.DecodeRune(l.source[scanPos:])
		}
		nextState := int32(-1)
		skipTransition := false
		if b < 0x80 && l.asciiTable != nil && int(curState) < len(l.asciiTable) {
			// ASCII fast-path: O(1) lookup instead of linear scan.
			v := l.asciiTable[curState][b]
			if v != lexAsciiNoMatch {
				nextState = v & ^lexAsciiSkipBit
				skipTransition = v&lexAsciiSkipBit != 0
			}
		} else {
			for i := range st.Transitions {
				tr := &st.Transitions[i]
				if r >= tr.Lo && r <= tr.Hi {
					nextState = int32(tr.NextState)
					skipTransition = tr.Skip
					break
				}
			}
		}
		// Default transitions are treated as non-skipping.
		skipTransition = skipTransition && nextState >= 0
		if nextState < 0 && st.Default >= 0 {
			nextState = int32(st.Default)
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

		// Staying in the same state preserves acceptance, priority and token start.
		// Evaluate its last acceptance after the run; earlier identical-priority
		// acceptances can only lose to that later byte position. Keep SKIP, newline,
		// Unicode, default and changed-state transitions on the scalar path.
		if b < 128 && r != '\n' && nextState == curState && !skipTransition && l.asciiTable != nil && int(curState) < len(l.asciiTable) {
			end := lexrun.ASCII(l.source, scanPos, &l.asciiTable[curState], curState)
			scanCol += uint32(end - scanPos)
			scanPos = end
		}

		if skipTransition {
			// tree-sitter SKIP(state) consumes and resets token start.
			skippedPrefix = true
			tokenStartPos = scanPos
			tokenStartRow = scanRow
			tokenStartCol = scanCol
			acceptPos = -1
			acceptSymbol = 0
			acceptSkip = false
		}

		curState = nextState
	}

	if acceptPos < 0 && (eofHops > 0 || (skippedPrefix && scanPos >= len(l.source) && tokenStartPos == scanPos)) {
		// Older blobs omit end-token acceptance, and SKIP(state) transitions
		// reaching EOF with no further input leave acceptPos unset even though
		// the grammar's own DFA consumed every trailing byte as trivia.
		acceptPos = scanPos
		acceptRow = scanRow
		acceptCol = scanCol
		acceptStartPos = tokenStartPos
		acceptStartRow = tokenStartRow
		acceptStartCol = tokenStartCol
		acceptSymbol = 0
		acceptSkip = true
	}

	lookaheadEndByte := l.lookaheadEndByteAt(scanPos, true)
	if lookaheadEndByte < uint32(max(acceptPos, 0)) {
		lookaheadEndByte = uint32(max(acceptPos, 0))
	}

	if acceptPos < 0 {
		l.failTokenStartPos = tokenStartPos
		l.failTokenStartRow = tokenStartRow
		l.failTokenStartCol = tokenStartCol
		l.failTokenEndPos = scanPos
		l.failTokenEndRow = scanRow
		l.failTokenEndCol = scanCol
		*tok = Token{lexerLookaheadEndByte: lookaheadEndByte}
		return false
	}

	// Rewind (or advance) to the accept position.
	l.pos = acceptPos
	l.row = acceptRow
	l.col = acceptCol

	if acceptSkip {
		// Return a zero-Symbol token to signal "skip".
		*tok = Token{
			StartByte:               uint32(acceptStartPos),
			EndByte:                 uint32(acceptPos),
			StartPoint:              Point{Row: acceptStartRow, Column: acceptStartCol},
			EndPoint:                Point{Row: acceptRow, Column: acceptCol},
			lexFlags:                lexFlagIf(skippedPrefix, tokenFlagSkippedPrefix),
			lexerSkippedPrefixStart: uint32(startPos),
			lexerLookaheadEndByte:   lookaheadEndByte,
		}
		return true
	}

	*tok = Token{
		Symbol:                  acceptSymbol,
		Text:                    bytesToStringNoCopy(l.source[acceptStartPos:acceptPos]),
		StartByte:               uint32(acceptStartPos),
		EndByte:                 uint32(acceptPos),
		StartPoint:              Point{Row: acceptStartRow, Column: acceptStartCol},
		EndPoint:                Point{Row: acceptRow, Column: acceptCol},
		lexFlags:                lexFlagIf(skippedPrefix, tokenFlagSkippedPrefix) | tokenFlagInternalDFALexed,
		lexerSkippedPrefixStart: uint32(startPos),
		lexerLookaheadEndByte:   lookaheadEndByte,
	}
	return true
}

func tokenLookaheadEndByte(token Token) uint32 {
	if token.lexerLookaheadEndByte > token.EndByte {
		return token.lexerLookaheadEndByte
	}
	return token.EndByte
}

func maxUint32(left, right uint32) uint32 {
	if left >= right {
		return left
	}
	return right
}

func frontierValue(frontier *uint32) uint32 {
	if frontier == nil {
		return 0
	}
	return *frontier
}

// lookaheadEndByteAt mirrors ts_lexer_finish. The C lexer records one byte
// beyond the current cursor, plus four bytes when the current lookahead is an
// invalid UTF-8 sequence. Included-range EOF must not inspect the source gap.
func (l *Lexer) lookaheadEndByteAt(pos int, inspectInvalid bool) uint32 {
	if pos < 0 {
		pos = 0
	}
	frontier := uint64(pos) + 1
	// Only a non-ASCII lead byte can be an invalid sequence; skip the decode
	// for the ASCII case, which is every token boundary in most sources.
	if inspectInvalid && pos < len(l.source) && l.source[pos] >= utf8.RuneSelf {
		r, size := utf8.DecodeRune(l.source[pos:])
		if r == utf8.RuneError && size == 1 {
			frontier += 4
		}
	}
	if frontier > uint64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(frontier)
}

// skipOneRune advances the lexer position by one rune, updating row/column.
func (l *Lexer) skipOneRune() {
	if l.pos >= len(l.source) {
		return
	}
	r, size := utf8.DecodeRune(l.source[l.pos:])
	l.pos += size
	if r == '\n' {
		l.row++
		l.col = 0
	} else {
		l.col += uint32(size)
	}
}

func (l *Lexer) allowsZeroWidthToken(sym Symbol) bool {
	if l == nil || len(l.zeroWidthTokens) == 0 {
		return true
	}
	return int(sym) < len(l.zeroWidthTokens) && l.zeroWidthTokens[sym]
}
