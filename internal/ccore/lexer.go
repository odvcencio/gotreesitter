package ccore

// Lexing: C/parser.c ts_parser__lex (lex modes, error retry, error skip,
// keyword promotion, token cache, leaf construction) is core code. The
// automaton walk is lexdfa.go.

import (
	"unicode"
	"unicode/utf8"
)

// Token is one lexed token.
type Token struct {
	Symbol     Symbol
	BuiltinEnd bool // an explicit builtin end acceptance, even with source left
	// DroppedImmediate reports that the scan matched an immediate token after
	// a skipped prefix or an included-range gap and dropped it, although the
	// token would have replaced the returned one. The returned token then
	// predates the skip; nativeLex uses the flag to try the after-whitespace
	// mode. It is a rule for tables from the grammar generator (C tables have
	// no immediate-token list).
	DroppedImmediate bool
	StartByte        uint32
	EndByte          uint32
	StartRow         uint32
	StartCol         uint32
	EndRow           uint32
	EndCol           uint32
	LookaheadEnd     uint32 // the farthest byte inspected while selecting the token
}

// scan runs the main lex automaton (the generated ts_lex of the grammar) and
// records where a failed attempt began and ended. When a scan provider is bound
// (scanprovider.go) it answers in place of the automaton walk; the keyword
// automaton, the external scanner, the error-mode retry and the leaf
// construction stay here.
func (p *Parser) scan(lexState uint32, pos int, row, col uint32, out *Token) bool {
	return p.scanWithImmediate(lexState, pos, row, col, false, out)
}

func (p *Parser) scanWithImmediate(lexState uint32, pos int, row, col uint32, disallowImmediate bool, out *Token) bool {
	if p.scanProv != nil {
		if ts, ok := p.scanProv.(*TableScan); ok {
			return ts.scanWithImmediate(lexState, pos, row, col, disallowImmediate, out, &p.fail)
		}
		return p.scanProv.Scan(lexState, pos, row, col, out, &p.fail)
	}
	if len(p.t.lexStates) != 0 && len(p.t.LexAscii16) == len(p.t.lexStates) {
		if p.scanLine(lexState, pos, row, col, out) {
			return true
		}
		return scanDFA16WithImmediate(p.t.lexStates, p.t.LexStates, p.t.LexAscii16, p.src, lexState, pos, row, col, p.t.ImmediateTokens, disallowImmediate, out, &p.fail)
	}
	return scanDFAWithImmediate(p.t.LexStates, p.t.LexAscii, p.src, lexState, pos, row, col, p.t.ImmediateTokens, disallowImmediate, out, &p.fail)
}

func (p *Parser) scanIncluded(lexState uint32, pos int, row, col uint32, out *Token) (bool, bool) {
	ok, atEnd, _ := p.scanIncludedWithImmediate(lexState, pos, row, col, false, out)
	return ok, atEnd
}

func (p *Parser) scanIncludedWithImmediate(lexState uint32, pos int, row, col uint32, disallowImmediate bool, out *Token) (bool, bool, bool) {
	cursor := p.resetIncludedCursor(NewLength(uint32(pos), row, col))
	gapDisplaced := cursor.pos.bytes > uint32(pos)
	if p.scanProv != nil {
		var ok, atEnd bool
		if ts, isTS := p.scanProv.(*TableScan); isTS {
			ok, atEnd = ts.scanIncludedWithImmediate(lexState, ScannerCursor{cursor}, uint32(pos), disallowImmediate, out, &p.fail)
		} else {
			ok, atEnd = p.scanProv.(RangedScanProvider).ScanIncluded(lexState, ScannerCursor{cursor}, out, &p.fail)
		}
		lastEnd := p.includedRanges[len(p.includedRanges)-1].EndByte
		if ok && out.EndByte > lastEnd {
			p.setIncludedCursor(includedCursor{
				src:    p.src,
				ranges: p.includedRanges,
				pos:    NewLength(out.EndByte, out.EndRow, out.EndCol),
				index:  len(p.includedRanges),
			})
		} else {
			p.includedLexValid = false
		}
		return ok, atEnd, gapDisplaced
	}
	ok, atEnd := scanIncludedDFAWithImmediate(p.t.LexStates, p.t.LexAscii, p.t.LexAscii16, &cursor, lexState, uint32(pos), p.t.ImmediateTokens, disallowImmediate, out, &p.fail)
	p.setIncludedCursor(cursor)
	return ok, atEnd, gapDisplaced
}

// keywordAcceptsEndOnly reports whether a keyword DFA is the single-state
// unconditional ACCEPT_TOKEN(ts_builtin_sym_end) emitted when a grammar sets
// keyword_capture_token with zero keywords.
//
// HEURISTIC. The blob format encodes ACCEPT_TOKEN(0) in KeywordLexStates as
// AcceptEOF on state 0. Checked on all 23,057 pinned keyword lex states across
// 88 grammars in lex_exact (178 files): 2 states match (beancount and foam,
// both single-state unconditional ACCEPT_TOKEN(ts_builtin_sym_end)), 0 differ
// from pinned C.
func keywordAcceptsEndOnly(states []LexDFAState) bool {
	if len(states) != 1 {
		return false
	}
	st := &states[0]
	return (st.AcceptEnd || st.AcceptEOF) && st.AcceptToken == 0 && !st.Skip &&
		st.Default < 0 && st.EOF < 0 && len(st.Trans) == 0
}

// C/parser.c:505 ts_parser__lex: external scan, internal scan, error-mode
// retry, error skip, keyword promotion and leaf construction.
func (p *Parser) lex(version int, parseState uint16) (Handle, bool) {
	p.lexCalls++
	if p.streamProv != nil {
		return p.streamLex(version, parseState)
	}
	return p.nativeLex(version, parseState)
}

// streamLex serves C/parser.c:505 ts_parser__lex from a caller TokenStream,
// bypassing lexExternal, internal DFA, keyword promotion, and DFA error-skip
// while preserving C/parser.c:510-514 non-terminal extra lookahead suppression,
// C/parser.c:648-655 padding/size leaf construction, and C/parser.c:1798-1815
// invalid-lookahead handling in advance.
func (p *Parser) streamLex(version int, parseState uint16) (Handle, bool) {
	if int(parseState) >= len(p.t.LexModes) {
		p.stop = "needs recovery: no lex mode"
		return 0, false
	}
	mode := p.t.LexModes[parseState]
	if mode.LexState == 0xFFFF {
		if p.logf != nil {
			p.log("no_lookahead_after_non_terminal_extra")
		}
		return 0, true
	}
	start := p.nodes[p.heads[version].node].position
	cursor := p.heads[version].streamCursor
	var glrBuf [maxVersionCount + maxVersionOverflow + 4]uint16
	glrLen := 0
	if len(p.heads) > 1 {
		for i := range p.heads {
			if p.heads[i].status == headActive && glrLen < len(glrBuf) {
				glrBuf[glrLen] = p.nodes[p.heads[i].node].state
				glrLen++
			}
		}
	}
	st := &p.streamTok
	const maxSkippedNoLookahead = 1024
	for skippedNoLookahead := 0; ; skippedNoLookahead++ {
		*st = StreamToken{}
		if !p.streamProv.NextToken(parseState, glrBuf[:glrLen], start, cursor, st) {
			if p.stop == "" {
				p.stop = stopProgress
			}
			return 0, false
		}
		if !st.NoLookahead {
			break
		}
		// Non-terminal extra lookahead suppression (C/parser.c:510-514,
		// mode.LexState == 0xFFFF) is handled natively above before calling
		// streamProv.NextToken. Any synthetic NoLookahead marker delivered by a
		// legacy TokenSource in an ordinary lex state (mode.LexState != 0xFFFF)
		// must be skipped rather than triggering an EOF reduction in that state.
		cursor++
		p.heads[version].streamCursor = cursor
		if skippedNoLookahead >= maxSkippedNoLookahead {
			// Bounded termination if a misbehaving stream emits NoLookahead forever.
			*st = StreamToken{
				Token: Token{
					Symbol:       0,
					StartByte:    start.bytes,
					EndByte:      start.bytes,
					StartRow:     start.row,
					StartCol:     start.col,
					EndRow:       start.row,
					EndCol:       start.col,
					LookaheadEnd: start.bytes + 1,
				},
			}
			break
		}
	}
	tokStart := Length{bytes: st.StartByte, row: st.StartRow, col: st.StartCol}
	tokEnd := Length{bytes: st.EndByte, row: st.EndRow, col: st.EndCol}
	if tokStart.bytes < start.bytes {
		tokStart = start
	}
	if tokEnd.bytes < tokStart.bytes {
		tokEnd = tokStart
	}
	padding := lenSub(tokStart, start)
	size := lenSub(tokEnd, tokStart)
	var lookahead uint32
	if st.LookaheadEnd > tokEnd.bytes {
		lookahead = st.LookaheadEnd - tokEnd.bytes
	} else if st.Symbol == 0 {
		lookahead = 1
	}
	sym := st.Symbol
	var result Handle
	switch {
	case st.Error || sym == symError || (sym != 0 && uint32(sym) >= p.t.TokenCount):
		result = p.newErrorLeaf(padding, size, lookahead, parseState)
	case st.Missing:
		result = p.newMissingLeaf(sym, parseState, padding, lookahead)
	default:
		result = p.newLeaf(sym, padding, size, lookahead, parseState, false, st.External, false)
	}
	p.cacheStreamCursor = cursor
	if p.logf != nil {
		p.log("lexed_lookahead sym:%s, size:%d", escape(p.symName(p.symbol(result))), p.totalSize(result).bytes)
	}
	return result, true
}

// followsWhitespace reports whether pos immediately follows a shifted
// whitespace extra token on version's stack. Non-extra tokens that end in
// whitespace (such as string literal content ending with a space) do not
// count as whitespace layout.
func (p *Parser) followsWhitespace(version, pos int) bool {
	if pos <= 0 || pos > len(p.src) {
		return false
	}
	ch := p.src[pos-1]
	if ch < utf8.RuneSelf {
		if ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' && ch != '\v' && ch != '\f' {
			return false
		}
	} else {
		r, _ := utf8.DecodeLastRune(p.src[:pos])
		if !unicode.IsSpace(r) {
			return false
		}
	}
	for n := p.heads[version].node; n >= 0 && p.nodes[n].linkCount > 0; n = p.nodes[n].link0Node {
		sub := p.nodes[n].link0Sub
		if sub == 0 {
			return false
		}
		if p.size(sub).bytes > 0 {
			return p.extra(sub)
		}
		if p.padding(sub).bytes > 0 {
			return false
		}
	}
	return false
}

func (p *Parser) nativeLex(version int, parseState uint16) (Handle, bool) {
	if int(parseState) >= len(p.t.LexModes) {
		p.stop = "needs recovery: no lex mode"
		return 0, false
	}
	mode := p.t.LexModes[parseState]
	if mode.LexState == 0xFFFF {
		if p.logf != nil {
			p.log("no_lookahead_after_non_terminal_extra")
		}
		return 0, true
	}
	start := p.nodes[p.heads[version].node].position
	pos, row, col := int(start.bytes), start.row, start.col
	errorMode := parseState == 0
	tok := &p.lexTok // scratch in the Parser: a pointer passed to an interface method would escape
	*tok = Token{}
	var lookaheadEnd uint32 // C lookahead_end_byte
	var foundExternal, calledGetColumn bool
	var ext extResult
retry:
	if mode.ExternalLexState != 0 {
		if foundExternal = p.lexExternal(version, parseState, mode, start, errorMode, &ext, &lookaheadEnd, &calledGetColumn); foundExternal {
			*tok = ext.tok
		} else if p.stop != "" {
			return 0, false
		}
	}
	if !foundExternal && p.logf != nil {
		p.log("lex_internal state:%d, row:%d, column:%d", mode.LexState, start.row, start.col)
	}
	for !foundExternal {
		var lexed bool
		afterWS := mode.afterWhitespaceIndex()
		followedWS := (afterWS != 0 || len(p.t.ImmediateTokens) != 0) && (pos > int(start.bytes) || p.followsWhitespace(version, pos))
		lexIdx := mode.Index
		if afterWS != 0 && followedWS {
			lexIdx = afterWS
		}
		var gapDisplaced bool
		if p.includedRanges == nil {
			lexed = p.scanWithImmediate(lexIdx, pos, row, col, followedWS, tok)
		} else {
			var includedEnd bool
			lexed, includedEnd, gapDisplaced = p.scanIncludedWithImmediate(lexIdx, pos, row, col, followedWS, tok)
			if includedEnd {
				break
			}
		}
		if afterWS != 0 && !followedWS {
			// The scan can also drop an immediate token after a skipped prefix
			// and return a token that predates the skip, whose start is pos.
			if lexed && (tok.StartByte > uint32(pos) || gapDisplaced || tok.DroppedImmediate) {
				var afterTok Token
				var afterOK bool
				if p.includedRanges == nil {
					afterOK = p.scanWithImmediate(afterWS, pos, row, col, followedWS, &afterTok)
				} else {
					var afterEnd bool
					afterOK, afterEnd, _ = p.scanIncludedWithImmediate(afterWS, pos, row, col, followedWS, &afterTok)
					if afterEnd {
						afterOK = false
					}
				}
				if tok.LookaheadEnd > afterTok.LookaheadEnd {
					afterTok.LookaheadEnd = tok.LookaheadEnd
				}
				if tok.StartByte > uint32(pos) {
					if afterOK {
						*tok = afterTok
					} else {
						tok.LookaheadEnd = afterTok.LookaheadEnd
						lexed = false
					}
				} else if afterOK && (afterTok.EndByte > afterTok.StartByte || afterTok.BuiltinEnd) {
					*tok = afterTok
				} else if afterTok.LookaheadEnd > tok.LookaheadEnd {
					tok.LookaheadEnd = afterTok.LookaheadEnd
				}
			} else if !lexed {
				var afterTok Token
				var afterOK bool
				if p.includedRanges == nil {
					afterOK = p.scanWithImmediate(afterWS, pos, row, col, followedWS, &afterTok)
				} else {
					var afterEnd bool
					afterOK, afterEnd, _ = p.scanIncludedWithImmediate(afterWS, pos, row, col, followedWS, &afterTok)
					if afterEnd {
						afterOK = false
					}
				}
				if tok.LookaheadEnd > afterTok.LookaheadEnd {
					afterTok.LookaheadEnd = tok.LookaheadEnd
				}
				if afterOK && afterTok.StartByte > uint32(pos) {
					*tok = afterTok
					lexed = true
				} else {
					tok.LookaheadEnd = afterTok.LookaheadEnd
				}
			}
		}
		if lexed && int(tok.Symbol) < len(p.t.ImmediateTokens) && p.t.ImmediateTokens[tok.Symbol] && (tok.StartByte > start.bytes || followedWS) {
			lexed = false
		}
		if !lexed && errorMode && p.includedRanges != nil {
			cursor := p.resetIncludedCursor(NewLength(uint32(pos), row, col))
			if cursor.eof() {
				end := cursor.pos
				*tok = Token{StartByte: end.bytes, EndByte: end.bytes, StartRow: end.row, EndRow: end.row,
					StartCol: end.col, EndCol: end.col, LookaheadEnd: cursor.frontier()}
				break
			}
		}
		if !lexed && errorMode && pos >= len(p.src) {
			// HEURISTIC. In C the error-state lex function accepts the end token at
			// the end of input, so the error skip below never starts there. A blob
			// from the grammar generator can leave end-token acceptance out of its
			// lex states (it keeps it in the parser's own end check), and then the
			// walk fails at the end of input and the error skip would add empty
			// ERROR leaves for ever. The walk's failure is read as the empty end
			// token. Cannot differ on a C table: 239 of 240 error-state lex states
			// have "if (eof)" (the other, swift, a bare "lookahead == 0").
			lexed = true
			*tok = Token{}
		}
		if lexed && p.includedRanges == nil && pos >= len(p.src) {
			// C/lexer.c:251-263: the walk ran at the end of input; if it accepted no
			// token, the end token is empty and the lookahead end is one byte past.
			if tok.Symbol == 0 {
				*tok = Token{StartByte: uint32(pos), EndByte: uint32(pos), StartRow: row, StartCol: col, EndRow: row, EndCol: col, LookaheadEnd: uint32(pos) + 1}
			}
			break
		}
		if !lexed {
			// C/parser.c:601 ts_lexer_finish runs after a failed main lex too, so its
			// lookahead end counts toward the token that is lexed next.
			if tok.LookaheadEnd > lookaheadEnd {
				lookaheadEnd = tok.LookaheadEnd
			}
			if !errorMode {
				// C/parser.c:604-609: retry from the start in the error state's lex mode.
				errorMode = true
				mode = p.t.LexModes[0]
				pos, row, col = int(start.bytes), start.row, start.col
				goto retry
			}
			// C/parser.c:611-627: skip characters into an ERROR leaf (lexErrorSkip below).
			result := p.lexErrorSkip(version, parseState, start, mode, lookaheadEnd, &calledGetColumn)
			if p.stop != "" {
				return 0, false
			}
			if p.logf != nil {
				p.log("lexed_lookahead sym:%s, size:%d", escape(p.symName(symError)), p.totalSize(result).bytes)
			}
			return result, true
		}
		if tok.Symbol == 0 && !tok.BuiltinEnd {
			if int(tok.EndByte) <= pos {
				p.stop = "needs recovery: lexer made no progress"
				return 0, false
			}
			pos, row, col = int(tok.EndByte), tok.EndRow, tok.EndCol
			continue
		}
		break
	}
	if !foundExternal && tok.BuiltinEnd {
		p.scannedBuiltinEnd = true
	}
	tokStart := Length{bytes: tok.StartByte, row: tok.StartRow, col: tok.StartCol}
	tokEnd := Length{bytes: tok.EndByte, row: tok.EndRow, col: tok.EndCol}
	padding := lenSub(tokStart, start)
	size := lenSub(tokEnd, tokStart)
	if tok.LookaheadEnd > lookaheadEnd {
		lookaheadEnd = tok.LookaheadEnd
	}
	var lookahead uint32
	if lookaheadEnd > tok.EndByte {
		lookahead = lookaheadEnd - tok.EndByte
	}
	sym := tok.Symbol
	isKeyword := false
	if !foundExternal && sym == p.t.KeywordCapture && sym != 0 && len(p.t.KeywordLexStates) != 0 {
		if p.t.kwEndOnly || (len(p.t.kwLexStates) == 0 && keywordAcceptsEndOnly(p.t.KeywordLexStates)) {
			// C/parser.c:653-670: ts_lex_keywords resets to token_start_position and
			// returns true with result_symbol 0 (ts_builtin_sym_end) at token_start.
			if p.includedRanges != nil {
				p.resetIncludedCursor(tokStart)
			}
			isKeyword = true
			if tok.StartByte == tok.EndByte && (p.hasActions(parseState, 0) || p.isReserved(parseState, 0)) {
				sym = 0
			}
			goto doneKeyword
		}
		if p.includedRanges == nil && p.t.kwAsciiStartSimple && int(tok.StartByte) < len(p.src) {
			if b0 := p.src[tok.StartByte]; b0 < 0x80 {
				v0 := p.t.KeywordLexAscii16[0][b0]
				if v0 == lexAscii16NoMatch {
					goto doneKeyword
				}
				if v0 >= 0 {
					if kwSym, kwEnd, handled := scanKeywordAscii16(p.t.kwLexStates, p.t.KeywordLexAscii16, p.src, int(tok.StartByte), int32(v0)); handled {
						if kwSym != 0 {
							isKeyword = true
							if kwEnd == tok.EndByte && (p.hasActions(parseState, kwSym) || p.isReserved(parseState, kwSym)) {
								sym = kwSym
							}
						}
						goto doneKeyword
					}
				}
			}
		}
		kt := &p.kwTok
		*kt = Token{}
		var keyword bool
		if p.includedRanges == nil {
			if len(p.t.kwLexStates) != 0 && len(p.t.KeywordLexAscii16) == len(p.t.kwLexStates) {
				keyword = scanDFA16(p.t.kwLexStates, p.t.KeywordLexStates, p.t.KeywordLexAscii16, p.src, 0, int(tok.StartByte), tok.StartRow, tok.StartCol, kt, &p.kwFail)
			} else {
				keyword = scanDFA(p.t.KeywordLexStates, p.t.KeywordLexAscii, p.src, 0, int(tok.StartByte), tok.StartRow, tok.StartCol, kt, &p.kwFail)
			}
		} else {
			cursor := p.resetIncludedCursor(tokStart)
			keyword, _ = scanIncludedDFA(p.t.KeywordLexStates, p.t.KeywordLexAscii, p.t.KeywordLexAscii16, &cursor, 0, kt, &p.kwFail)
			p.setIncludedCursor(cursor)
		}
		// C/parser.c:658-669: is_keyword is the return value of ts_lex_keywords,
		// including when it accepts ts_builtin_sym_end (symbol 0, BuiltinEnd).
		if keyword && (kt.Symbol != 0 || kt.BuiltinEnd) {
			isKeyword = true
			if kt.EndByte == tok.EndByte && (p.hasActions(parseState, kt.Symbol) || p.isReserved(parseState, kt.Symbol)) {
				sym = kt.Symbol
			}
		}
	}
doneKeyword:
	result := p.newLeaf(sym, padding, size, lookahead, parseState, isKeyword, foundExternal, calledGetColumn)
	if foundExternal {
		p.extAttach(result, &ext)
	}
	if p.logf != nil {
		p.log("lexed_lookahead sym:%s, size:%d", escape(p.symName(p.symbol(result))), p.totalSize(result).bytes)
	}
	return result, true
}

// C/parser.c:470 ts_parser__can_reuse_first_leaf.
func (p *Parser) canReuseFirstLeaf(state uint16, tree Handle, entry *ActionEntry) bool {
	if tree&1 != 0 {
		leafSym := p.symbol(tree)
		leafState := p.parseState(tree)
		return p.canReuseFirstLeafFields(state, leafSym, leafState, uint64(tree)&inlKeyword != 0, leafState, uint32(tree>>56)&0xff, entry)
	}
	r := p.rec(tree)
	var leafSym Symbol
	var leafState uint16
	if r.childCount == 0 {
		leafSym, leafState = r.symbol, r.parseState
	} else {
		m := p.recMeta(tree)
		leafSym, leafState = m.firstLeafSymbol, m.firstLeafState
	}
	return p.canReuseFirstLeafFields(state, leafSym, leafState, r.flags&heapKeyword != 0, r.parseState, r.size.bytes, entry)
}

func (p *Parser) canReuseFirstLeafFields(state uint16, leafSym Symbol, leafState uint16, isKw bool, nodeState uint16, sizeBytes uint32, entry *ActionEntry) bool {
	cur := p.t.LexModes[state]
	leaf := p.t.LexModes[leafState]
	if cur.LexState == 0xFFFF {
		return false
	}
	if len(entry.Actions) > 0 && leaf == cur &&
		(leafSym != p.t.KeywordCapture || (!isKw && nodeState == state)) {
		return true
	}
	if sizeBytes == 0 && leafSym != 0 {
		return false
	}
	return cur.ExternalLexState == 0 && entry.Reusable
}

// C/parser.c:703 ts_parser__get_cached_token.
func (p *Parser) cachedToken(state uint16, position uint32, lastExternal Handle, entry **ActionEntry) Handle {
	if p.tokenCached(position, lastExternal) {
		e := p.tableEntry(state, p.symbol(p.cacheTok))
		*entry = e
		if p.canReuseFirstLeaf(state, p.cacheTok, e) {
			return p.cacheTok
		}
	}
	return 0
}

// tokenCached reports whether the last token was read at position after lastExternal. A token
// without text leaves the position as it is, but the state of the external scanner can be new.
func (p *Parser) tokenCached(position uint32, lastExternal Handle) bool {
	return p.cacheTok != 0 && p.cacheAt == position && p.extStateEq(p.ext.cacheLast, lastExternal)
}

// lexErrorSkip is the error branch of C/parser.c:505 ts_parser__lex after
// the lex in the error state's mode failed: skip characters until a token
// can be lexed (or the input ends) and return them as one ERROR leaf.
func (p *Parser) lexErrorSkip(version int, parseState uint16, start Length, mode LexMode, lookaheadEnd uint32, calledGetColumn *bool) Handle {
	if p.logf != nil {
		p.log("skip_unrecognized_character")
	}
	errStart, cur := p.fail[0], p.fail[1]
	errEnd := errStart
	// The failed scans' lookahead ends are already in lookaheadEnd (C/parser.c:601).
	for {
		if cur.bytes == errEnd.bytes {
			var ok bool
			cur, ok = p.advanceErrorRune(cur)
			if !ok {
				break
			}
		}
		errEnd = cur
		if mode.ExternalLexState != 0 { // loop top of C/parser.c:505: the scanner runs again after each skipped character
			var ext extResult
			if p.lexExternal(version, parseState, mode, cur, true, &ext, &lookaheadEnd, calledGetColumn) {
				break
			}
			if p.stop != "" {
				break
			}
		}
		if p.logf != nil {
			p.log("lex_internal state:%d, row:%d, column:%d", mode.LexState, cur.row, cur.col)
		}
		found, failEnd, la := p.scanFrom(mode, cur)
		if la > lookaheadEnd {
			lookaheadEnd = la
		}
		if found {
			break
		}
		cur = failEnd
	}
	padding := lenSub(errStart, start)
	size := lenSub(errEnd, errStart)
	var lookahead uint32
	if lookaheadEnd > errEnd.bytes {
		lookahead = lookaheadEnd - errEnd.bytes
	}
	return p.newErrorLeaf(padding, size, lookahead, parseState)
}

func (p *Parser) advanceErrorRune(at Length) (Length, bool) {
	if p.includedRanges != nil {
		cursor := p.resetIncludedCursor(at)
		if cursor.eof() {
			return at, false
		}
		cursor.advance(cursor.lookahead())
		p.setIncludedCursor(cursor)
		return cursor.pos, true
	}
	if int(at.bytes) >= len(p.src) {
		return at, false
	}
	r, size := utf8.DecodeRune(p.src[at.bytes:])
	at.bytes += uint32(size)
	if r == '\n' {
		at.row++
		at.col = 0
	} else {
		at.col += uint32(size)
	}
	return at, true
}

// scanFrom runs the lexer from a position as the clean path's lex does
// (whitespace skips, end of input); it reports whether a token was found,
// and on failure the position where the failed scan stopped.
func (p *Parser) scanFrom(mode LexMode, at Length) (bool, Length, uint32) {
	pos, row, col := int(at.bytes), at.row, at.col
	tok := &p.skipTok
	*tok = Token{}
	for {
		var matched bool
		if p.includedRanges == nil {
			if pos >= len(p.src) {
				return true, Length{}, uint32(pos) + 1
			}
			matched = p.scan(mode.Index, pos, row, col, tok)
		} else {
			var includedEnd bool
			matched, includedEnd = p.scanIncluded(mode.Index, pos, row, col, tok)
			if includedEnd {
				return true, Length{}, tok.LookaheadEnd
			}
		}
		if !matched {
			return false, p.fail[1], tok.LookaheadEnd
		}
		if tok.Symbol == 0 && !tok.BuiltinEnd {
			if int(tok.EndByte) <= pos {
				return false, Length{bytes: uint32(pos), row: row, col: col}, tok.LookaheadEnd
			}
			pos, row, col = int(tok.EndByte), tok.EndRow, tok.EndCol
			continue
		}
		return true, Length{}, tok.LookaheadEnd
	}
}
