//go:build !grammar_subset || grammar_subset_crystal

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
)

// Exact port of the pinned tree-sitter-crystal C scanner (C/src/scanner.c and
// C/src/unicode.c at commit 51ad1411de9414b4600227553bb70953c352a627).

// Token indices matching enum Token in C/src/scanner.c:17-99.
const (
	cryExactLineBreak                  = 0
	cryExactLineContinuation           = 1
	cryExactStartOfBraceBlock          = 2
	cryExactStartOfHashOrTuple         = 3
	cryExactStartOfNamedTuple          = 4
	cryExactStartOfTupleType           = 5
	cryExactStartOfNamedTupleType      = 6
	cryExactStartOfIndexOperator       = 7
	cryExactEndOfWithExpression        = 8
	cryExactUnaryPlus                  = 9
	cryExactUnaryMinus                 = 10
	cryExactBinaryPlus                 = 11
	cryExactBinaryMinus                = 12
	cryExactUnaryWrappingPlus          = 13
	cryExactUnaryWrappingMinus         = 14
	cryExactBinaryWrappingPlus         = 15
	cryExactBinaryWrappingMinus        = 16
	cryExactUnaryStar                  = 17
	cryExactBinaryStar                 = 18
	cryExactUnaryDoubleStar            = 19
	cryExactBinaryDoubleStar           = 20
	cryExactBlockAmpersand             = 21
	cryExactBinaryAmpersand            = 22
	cryExactBeginlessRangeOperator     = 23
	cryExactRegexStart                 = 24
	cryExactBinarySlash                = 25
	cryExactBinaryDoubleSlash          = 26
	cryExactRegularIfKeyword           = 27
	cryExactModifierIfKeyword          = 28
	cryExactRegularUnlessKeyword       = 29
	cryExactModifierUnlessKeyword      = 30
	cryExactRegularRescueKeyword       = 31
	cryExactModifierRescueKeyword      = 32
	cryExactRegularEnsureKeyword       = 33
	cryExactModifierEnsureKeyword      = 34
	cryExactModuloOperator             = 35
	cryExactStringLiteralStart         = 36
	cryExactDelimitedStringContents    = 37
	cryExactStringLiteralEnd           = 38
	cryExactStringPercentLiteralStart  = 39
	cryExactCommandPercentLiteralStart = 40
	cryExactStringArrayPercentLitStart = 41
	cryExactSymbolArrayPercentLitStart = 42
	cryExactRegexPercentLiteralStart   = 43
	cryExactPercentLiteralEnd          = 44
	cryExactDelimitedArrayElementStart = 45
	cryExactDelimitedArrayElementEnd   = 46
	cryExactHeredocStart               = 47
	cryExactHeredocBodyStart           = 48
	cryExactHeredocContent             = 49
	cryExactHeredocEnd                 = 50
	cryExactRegexModifier              = 51
	cryExactStartOfParenlessArgs       = 52
	cryExactEndOfRange                 = 53
	cryExactErrorRecovery              = 54
	cryExactNone                       = 55
)

// cryExactCodepointToUTF8 ports codepoint_to_utf8 (C/src/unicode.c:33-69).
func cryExactCodepointToUTF8(cp int32, dst []byte) int {
	if (cp|0x7FF) == 0xDFFF || cp > 0x10FFFF || cp < 0 {
		return 0
	}
	var n int
	switch {
	case (cp >> 7) == 0:
		dst[0] = byte(cp)
		return 1
	case (cp >> 11) == 0:
		dst[0] = 0xC0 | byte(cp>>6)
		dst[1] = 0x80 | byte(cp&0x3F)
		n = 2
	case (cp >> 16) == 0:
		dst[0] = 0xE0 | byte(cp>>12)
		dst[1] = 0x80 | byte((cp>>6)&0x3F)
		dst[2] = 0x80 | byte(cp&0x3F)
		n = 3
	default:
		dst[0] = 0xF0 | byte(cp>>18)
		dst[1] = 0x80 | byte((cp>>12)&0x3F)
		dst[2] = 0x80 | byte((cp>>6)&0x3F)
		dst[3] = 0x80 | byte(cp&0x3F)
		n = 4
	}
	return n
}

// cryExactUTF8CodepointSize ports utf8_codepoint_size (C/src/unicode.c:87-101).
func cryExactUTF8CodepointSize(b byte) int {
	if (b & 0x80) == 0 {
		return 1
	}
	if (b & 0xE0) == 0xC0 {
		return 2
	}
	if (b & 0xF0) == 0xE0 {
		return 3
	}
	return 4
}

// cryExactUTF8ToCodepoints ports utf8_to_codepoints (C/src/unicode.c:103-143).
func cryExactUTF8ToCodepoints(dst []int32, text []byte) int {
	at := func(idx int) uint32 {
		if idx < len(text) {
			return uint32(text[idx])
		}
		return 0
	}
	n := 0
	for i := 0; i < len(text) && n < len(dst); {
		bytes := cryExactUTF8CodepointSize(text[i])
		switch bytes {
		case 1:
			dst[n] = int32(at(i) & 0x7F)
		case 2:
			b0 := at(i) & 0x1F
			b1 := at(i+1) & 0x3F
			dst[n] = int32((b0 << 6) | b1)
		case 3:
			b0 := at(i) & 0x0F
			b1 := at(i+1) & 0x3F
			b2 := at(i+2) & 0x3F
			dst[n] = int32((b0 << 12) | (b1 << 6) | b2)
		case 4:
			b0 := at(i) & 0x0F
			b1 := at(i+1) & 0x3F
			b2 := at(i+2) & 0x3F
			b3 := at(i+3) & 0x3F
			dst[n] = int32((b0 << 18) | (b1 << 12) | (b2 << 6) | b3)
		}
		i += bytes
		n++
	}
	return n
}

// crySerializeExact ports tree_sitter_crystal_external_scanner_serialize
// (C/src/scanner.c:2108-2146) and reports whether the full state was encoded.
func crySerializeExact(s *cryScannerState, buf []byte) (int, bool) {
	const limit = 1024 // TREE_SITTER_SERIALIZATION_BUFFER_SIZE
	if len(s.literals) > 255 || len(s.heredocs) > 255 {
		return 0, false
	}
	need := 3 + 4*len(s.literals) + 1
	for i := range s.heredocs {
		if len(s.heredocs[i].identifier) > 255 {
			return 0, false
		}
		need += 3 + len(s.heredocs[i].identifier)
	}
	if need > limit || need > len(buf) {
		return 0, false
	}
	offset := 0
	buf[offset] = boolToByte(s.hasLeadingWhitespace)
	offset++
	buf[offset] = boolToByte(s.previousLineContinued)
	offset++
	buf[offset] = byte(len(s.literals))
	offset++
	for i := range s.literals {
		lit := &s.literals[i]
		buf[offset] = lit.openingChar
		buf[offset+1] = lit.closingChar
		buf[offset+2] = lit.nestingLevel
		buf[offset+3] = lit.litType
		offset += 4
	}
	buf[offset] = byte(len(s.heredocs))
	offset++
	for i := range s.heredocs {
		hd := &s.heredocs[i]
		buf[offset] = boolToByte(hd.allowEscapes)
		buf[offset+1] = boolToByte(hd.started)
		buf[offset+2] = byte(len(hd.identifier))
		offset += 3
		offset += copy(buf[offset:], hd.identifier)
	}
	return offset, true
}

// cryDeserializeExact ports tree_sitter_crystal_external_scanner_deserialize
// (C/src/scanner.c:2158-2205). Short or forged buffers stop at len(buf) rather
// than reading out of bounds or aborting on C's assert(offset == length).
func cryDeserializeExact(s *cryScannerState, buf []byte) {
	s.literals = s.literals[:0]
	s.heredocs = s.heredocs[:0]
	if len(buf) == 0 {
		s.hasLeadingWhitespace = false
		s.previousLineContinued = false
		return
	}
	offset := 0
	next := func() (byte, bool) {
		if offset >= len(buf) {
			return 0, false
		}
		b := buf[offset]
		offset++
		return b, true
	}
	b, ok := next()
	if !ok {
		return
	}
	s.hasLeadingWhitespace = b != 0
	if b, ok = next(); !ok {
		return
	}
	s.previousLineContinued = b != 0
	nLit, ok := next()
	if !ok {
		return
	}
	for i := 0; i < int(nLit); i++ {
		if offset+4 > len(buf) {
			return
		}
		s.literals = append(s.literals, cryPercentLiteral{
			openingChar:  buf[offset],
			closingChar:  buf[offset+1],
			nestingLevel: buf[offset+2],
			litType:      buf[offset+3],
		})
		offset += 4
	}
	nHd, ok := next()
	if !ok {
		return
	}
	for i := 0; i < int(nHd); i++ {
		if offset+3 > len(buf) {
			return
		}
		allowEscapes := buf[offset] != 0
		started := buf[offset+1] != 0
		idLen := int(buf[offset+2])
		offset += 3
		if offset+idLen > len(buf) {
			return
		}
		src := buf[offset : offset+idLen]
		offset += idLen
		n := len(s.heredocs)
		if n < cap(s.heredocs) {
			s.heredocs = s.heredocs[:n+1]
			slot := &s.heredocs[n]
			slot.allowEscapes = allowEscapes
			slot.started = started
			slot.identifier = append(slot.identifier[:0], src...)
		} else {
			s.heredocs = append(s.heredocs, cryHeredoc{
				allowEscapes: allowEscapes,
				started:      started,
				identifier:   append([]byte(nil), src...),
			})
		}
	}
}

type cryExactScan struct {
	st     *cryScannerState
	lx     *gotreesitter.ExternalLexer
	vs     []bool
	syms   *[cryTokenCount]gotreesitter.Symbol
	resSym int
}

func (e *cryExactScan) la() int32          { return cLookahead(e.lx) }
func (e *cryExactScan) eof() bool          { return e.lx.EOF() }
func (e *cryExactScan) adv()               { e.lx.Advance(false) }
func (e *cryExactScan) skip()              { e.st.hasLeadingWhitespace = true; e.lx.Advance(true) }
func (e *cryExactScan) mark()              { e.lx.MarkEnd() }
func (e *cryExactScan) valid(tok int) bool { return tok < len(e.vs) && e.vs[tok] }
func (e *cryExactScan) setRes(tok int) {
	e.resSym = tok
	if tok != cryExactNone {
		e.lx.SetResultSymbol(e.syms[tok])
	}
}

func (e *cryExactScan) hasActiveLiteral() bool { return len(e.st.literals) > 0 }
func (e *cryExactScan) activeLiteral() *cryPercentLiteral {
	return &e.st.literals[len(e.st.literals)-1]
}
func (e *cryExactScan) pushLiteral(lit cryPercentLiteral) {
	e.st.literals = append(e.st.literals, lit)
}
func (e *cryExactScan) popLiteral() {
	e.st.literals = e.st.literals[:len(e.st.literals)-1]
}

// hasActiveHeredoc ports has_active_heredoc (C/src/scanner.c:177-184).
func (e *cryExactScan) hasActiveHeredoc() bool {
	for i := range e.st.heredocs {
		if e.st.heredocs[i].started {
			return true
		}
	}
	return false
}

// hasUnstartedHeredoc ports has_unstarted_heredoc (C/src/scanner.c:187-193).
func (e *cryExactScan) hasUnstartedHeredoc() bool {
	return len(e.st.heredocs) > 0 && !e.st.heredocs[0].started
}

// heredocCurrentBufferSize ports heredoc_current_buffer_size (C/src/scanner.c:196-202).
func (e *cryExactScan) heredocCurrentBufferSize() int {
	bytes := 0
	for i := range e.st.heredocs {
		bytes += len(e.st.heredocs[i].identifier)
	}
	return bytes
}

// popHeredoc ports pop_heredoc (C/src/scanner.c:205-213), swap-rotating the
// popped identifier buffer into the tail spare slot to retain capacity without
// aliasing live entries.
func (e *cryExactScan) popHeredoc() {
	n := len(e.st.heredocs)
	if n == 0 {
		return
	}
	last := n - 1
	popped := e.st.heredocs[0].identifier[:0]
	copy(e.st.heredocs[:last], e.st.heredocs[1:])
	e.st.heredocs[last].identifier = popped
	e.st.heredocs = e.st.heredocs[:last]
}

// hasRoomForHeredoc ports has_room_for_heredoc (C/src/scanner.c:216-223).
func (e *cryExactScan) hasRoomForHeredoc(hd cryHeredoc) bool {
	if len(e.st.heredocs) >= cryMaxHeredocCount {
		return false
	}
	return e.heredocCurrentBufferSize()+len(hd.identifier) <= cryHeredocBufferSize
}

// pushHeredoc ports push_heredoc (C/src/scanner.c:228-245), reusing spare
// slice capacity when available so caller-borrowed identifier buffers stay
// disjoint across shifts.
func (e *cryExactScan) pushHeredoc(hd cryHeredoc) {
	if e.hasActiveHeredoc() {
		idx := 0
		for ; idx < len(e.st.heredocs); idx++ {
			if e.st.heredocs[idx].started {
				break
			}
		}
		n := len(e.st.heredocs)
		if n < cap(e.st.heredocs) {
			e.st.heredocs = e.st.heredocs[:n+1]
		} else {
			e.st.heredocs = append(e.st.heredocs, cryHeredoc{})
		}
		copy(e.st.heredocs[idx+1:], e.st.heredocs[idx:n])
		e.st.heredocs[idx] = hd
	} else {
		n := len(e.st.heredocs)
		if n < cap(e.st.heredocs) {
			e.st.heredocs = e.st.heredocs[:n+1]
			e.st.heredocs[n] = hd
		} else {
			e.st.heredocs = append(e.st.heredocs, hd)
		}
	}
}

// nextCharIsIdentifier ports next_char_is_identifier (C/src/scanner.c:265-273).
func (e *cryExactScan) nextCharIsIdentifier() bool {
	la := e.la()
	return cIsAlnum(rune(la)) || la == '_' || la == '?' || la == '!' || la >= 0xa0
}

// checkForHeredocStart ports check_for_heredoc_start (C/src/scanner.c:278-295).
func (e *cryExactScan) checkForHeredocStart() bool {
	if e.valid(cryExactHeredocBodyStart) &&
		e.hasUnstartedHeredoc() &&
		!e.st.previousLineContinued &&
		!e.eof() &&
		e.lx.Column() == 0 {
		e.st.heredocs[0].started = true
		e.setRes(cryExactHeredocBodyStart)
		return true
	}
	return false
}

// scanWhitespace ports scan_whitespace (C/src/scanner.c:297-357).
func (e *cryExactScan) scanWhitespace() bool {
	crossedNewline := false
	for {
		switch e.la() {
		case ' ', '\t', '\r':
			e.skip()
		case '\n':
			if e.valid(cryExactHeredocBodyStart) && e.hasUnstartedHeredoc() {
				e.st.heredocs[0].started = true
				e.skip()
				e.setRes(cryExactHeredocBodyStart)
				return true
			} else if e.valid(cryExactLineBreak) && !crossedNewline {
				e.adv()
				e.mark()
				crossedNewline = true
			} else {
				e.skip()
			}
		case '\v', '\f':
			if e.hasActiveLiteral() {
				e.skip()
				continue
			}
			return false
		default:
			if crossedNewline {
				if e.la() == '.' {
					e.adv()
					if e.la() == '.' {
						e.setRes(cryExactLineBreak)
					}
				} else if e.la() == '#' {
					// Comments do not interrupt line continuations.
				} else {
					e.setRes(cryExactLineBreak)
				}
			}
			return true
		}
	}
}

// scanStringContents ports scan_string_contents (C/src/scanner.c:360-486).
func (e *cryExactScan) scanStringContents() bool {
	foundContent := false
	e.setRes(cryExactDelimitedStringContents)
	for {
		if e.eof() {
			return foundContent
		}
		active := e.activeLiteral()
		activeType := active.litType
		switch e.la() {
		case '\\':
			switch activeType {
			case cryLitString, cryLitCommand, cryLitRegex:
				return foundContent
			case cryLitStringNoEsc:
			case cryLitStringArray, cryLitSymbolArray:
				e.mark()
				e.adv()
				if cIsSpace(rune(e.la())) || int32(active.closingChar) == e.la() {
					return foundContent
				}
				foundContent = true
				e.mark()
				continue
			}
		case '#':
			if activeType != cryLitStringNoEsc && activeType != cryLitStringArray && activeType != cryLitSymbolArray {
				e.mark()
				e.adv()
				if e.la() == '{' {
					return foundContent
				}
				foundContent = true
				e.mark()
				continue
			}
		case ' ', '\t', '\n', '\r', '\v', '\f':
			if activeType == cryLitStringArray || activeType == cryLitSymbolArray {
				if foundContent {
					return true
				}
				if e.valid(cryExactDelimitedArrayElementEnd) {
					e.setRes(cryExactDelimitedArrayElementEnd)
					return true
				}
			}
		case '"', '|':
			if int32(active.closingChar) == e.la() {
				if foundContent {
					return true
				}
				if e.valid(cryExactDelimitedArrayElementEnd) {
					e.setRes(cryExactDelimitedArrayElementEnd)
					return true
				}
				return false
			}
		case '(', '[', '{', '<':
			if int32(active.openingChar) == e.la() {
				active.nestingLevel++
			}
		case ')', ']', '}', '>':
			if int32(active.closingChar) == e.la() {
				if active.nestingLevel == 0 {
					if foundContent {
						return true
					}
					if e.valid(cryExactDelimitedArrayElementEnd) {
						e.setRes(cryExactDelimitedArrayElementEnd)
						return true
					}
					return false
				}
				active.nestingLevel--
			}
		}
		e.adv()
		e.mark()
		foundContent = true
	}
}

// scanHeredocContents ports scan_heredoc_contents (C/src/scanner.c:491-638).
// When called synthetically with no started heredoc (C/src/scanner.c:497 asserts
// has_active_heredoc), this fails closed and returns false.
func (e *cryExactScan) scanHeredocContents() bool {
	if !e.hasActiveHeredoc() {
		return false
	}
	foundContent := false
	var activeHeredoc *cryHeredoc
	heredocPendingStart := false
	if e.st.heredocs[0].started {
		activeHeredoc = &e.st.heredocs[0]
	} else {
		heredocPendingStart = true
		for i := 1; i < len(e.st.heredocs); i++ {
			if e.st.heredocs[i].started {
				activeHeredoc = &e.st.heredocs[i]
				break
			}
		}
	}
	if activeHeredoc == nil {
		return false
	}

	var codepoints [cryMaxHeredocWordSize]int32
	for {
	startOfLine:
		if foundContent && heredocPendingStart {
			return true
		}
		if e.valid(cryExactHeredocEnd) && !e.eof() && e.lx.Column() == 0 {
			if foundContent {
				e.mark()
				for e.la() == '\t' || e.la() == ' ' {
					e.adv()
				}
			} else {
				for e.la() == '\t' || e.la() == ' ' {
					e.skip()
				}
				e.mark()
			}
			cpCount := cryExactUTF8ToCodepoints(codepoints[:], activeHeredoc.identifier)
			matched := 0
			for ; matched < cpCount; matched++ {
				if e.la() == codepoints[matched] {
					e.adv()
				} else {
					break
				}
			}
			endOfLine := e.la() == '\n' || e.la() == '\r' || e.eof()
			if matched == cpCount && endOfLine {
				if foundContent {
					return true
				}
				if len(e.st.heredocs) == 0 || !e.st.heredocs[0].started {
					return false
				}
				e.popHeredoc()
				e.mark()
				e.setRes(cryExactHeredocEnd)
				return true
			}
			if matched > 0 {
				foundContent = true
				e.mark()
			}
		}
		e.setRes(cryExactHeredocContent)
		for {
			if e.eof() {
				return foundContent
			}
			switch e.la() {
			case '\\':
				if activeHeredoc.allowEscapes {
					return foundContent
				}
			case '#':
				if activeHeredoc.allowEscapes {
					e.mark()
					e.adv()
					if e.la() == '{' {
						return foundContent
					}
					foundContent = true
					e.mark()
					continue
				}
			case '\r':
				e.adv()
				e.mark()
				foundContent = true
				if e.la() != '\n' {
					continue
				}
				e.adv()
				e.mark()
				foundContent = true
				goto startOfLine
			case '\n':
				e.adv()
				e.mark()
				foundContent = true
				goto startOfLine
			}
			e.adv()
			e.mark()
			foundContent = true
		}
	}
}

// scanRegexModifier ports scan_regex_modifier (C/src/scanner.c:640-664).
func (e *cryExactScan) scanRegexModifier() bool {
	if !e.st.hasLeadingWhitespace {
		foundModifier := false
		for {
			switch e.la() {
			case 'i', 'm', 'x':
				foundModifier = true
				e.adv()
				continue
			}
			if foundModifier {
				e.setRes(cryExactRegexModifier)
				return true
			}
			break
		}
	}
	return false
}

// skipSpace ports skip_space (C/src/scanner.c:666-670).
func (e *cryExactScan) skipSpace() {
	for e.la() == ' ' || e.la() == '\t' {
		e.skip()
	}
}

// skipSpaceAndNewline ports skip_space_and_newline (C/src/scanner.c:672-679).
func (e *cryExactScan) skipSpaceAndNewline() {
	for e.la() == ' ' || e.la() == '\t' || e.la() == '\r' || e.la() == '\n' {
		e.skip()
	}
}

// cryExactIsIdentPart ports is_ident_part (C/src/scanner.c:681-689).
func cryExactIsIdentPart(cp int32) bool {
	return ('0' <= cp && cp <= '9') ||
		('A' <= cp && cp <= 'Z') ||
		('a' <= cp && cp <= 'z') ||
		cp == '_' ||
		(0x00a0 <= cp && cp <= 0x10ffffff)
}

// consumeConst ports consume_const (C/src/scanner.c:691-699).
func (e *cryExactScan) consumeConst() {
	if 'A' <= e.la() && e.la() <= 'Z' {
		e.adv()
		for cryExactIsIdentPart(e.la()) {
			e.adv()
		}
	}
}

// consumeStringLiteral ports consume_string_literal (C/src/scanner.c:701-790).
func (e *cryExactScan) consumeStringLiteral() {
	canEscape := true
	canNest := false
	var openingChar, closingChar int32
	nestingLevel := 0

	if e.la() == '"' {
		openingChar = '"'
		closingChar = '"'
		canNest = false
	} else if e.la() == '%' {
		e.adv()
		if e.la() == 'q' {
			canEscape = false
			e.adv()
		} else if e.la() == 'Q' {
			e.adv()
		}
		switch e.la() {
		case '{':
			openingChar, closingChar, canNest = '{', '}', true
		case '(':
			openingChar, closingChar, canNest = '(', ')', true
		case '[':
			openingChar, closingChar, canNest = '[', ']', true
		case '<':
			openingChar, closingChar, canNest = '<', '>', true
		case '|':
			openingChar, closingChar, canNest = '|', '|', false
		}
	}
	if openingChar == 0 {
		return
	}
	e.adv()
	for {
		if e.eof() {
			return
		}
		if e.la() == '\\' && canEscape {
			e.adv()
			e.adv()
			continue
		}
		if e.la() == closingChar {
			e.adv()
			if nestingLevel == 0 {
				return
			}
			nestingLevel--
			continue
		}
		if e.la() == openingChar && canNest {
			e.adv()
			nestingLevel++
			continue
		}
		e.adv()
	}
}

// lookaheadDelimiterOrTypeSuffix ports lookahead_delimiter_or_type_suffix (C/src/scanner.c:793-860).
func (e *cryExactScan) lookaheadDelimiterOrTypeSuffix() int {
	for {
		if e.eof() {
			return cryLookaheadType
		}
		switch e.la() {
		case '.':
			e.adv()
			e.skipSpaceAndNewline()
			if e.la() != 'c' {
				return cryLookaheadUnknown
			}
			e.adv()
			if e.la() != 'l' {
				return cryLookaheadUnknown
			}
			e.adv()
			if e.la() != 'a' {
				return cryLookaheadUnknown
			}
			e.adv()
			if e.la() != 's' {
				return cryLookaheadUnknown
			}
			e.adv()
			if e.la() != 's' {
				return cryLookaheadUnknown
			}
			e.adv()
			if cryExactIsIdentPart(e.la()) {
				return cryLookaheadUnknown
			}
			return cryLookaheadType
		case '?', '*':
			e.adv()
			continue
		case '-':
			e.adv()
			if e.la() == '>' {
				return cryLookaheadType
			}
			return cryLookaheadUnknown
		case '=':
			e.adv()
			switch e.la() {
			case '>':
				return cryLookaheadType
			case '=', '~':
				return cryLookaheadUnknown
			default:
				return cryLookaheadType
			}
		case '|', ',', ';', '\n', '(', ')', '[', ']':
			return cryLookaheadType
		default:
			return cryLookaheadUnknown
		}
	}
}

// lookaheadStartOfNamedTupleEntry ports lookahead_start_of_named_tuple_entry (C/src/scanner.c:863-906).
func (e *cryExactScan) lookaheadStartOfNamedTupleEntry(started bool) int {
	la := e.la()
	if started ||
		('a' <= la && la <= 'z') ||
		('A' <= la && la <= 'Z') ||
		la == '_' ||
		(0x00a0 <= la && la <= 0x10ffffff) {
		for cryExactIsIdentPart(e.la()) {
			e.adv()
		}
		if e.la() == '!' || e.la() == '?' {
			e.adv()
		}
		if e.la() == ':' {
			e.adv()
			if e.la() == ':' {
				return cryLookaheadUnknown
			}
			return cryLookaheadNamedTuple
		}
	}
	if e.la() == '"' || e.la() == '%' {
		e.consumeStringLiteral()
		if e.la() == ':' {
			e.adv()
			if e.la() == ':' {
				return cryLookaheadUnknown
			}
			return cryLookaheadNamedTuple
		}
	}
	return cryLookaheadUnknown
}

// lookaheadStartOfType ports lookahead_start_of_type (C/src/scanner.c:912-1049).
// The recursive splat branch in C (C/src/scanner.c:1032,912-1049) is iterated
// instead: sawSplat records that a '*' frame was traversed, so finish
// preserves cryLookaheadType and converts every other result (including
// named-tuple results beneath a splat) to cryLookaheadUnknown, as the
// enclosing C splat frame does (callers: C/src/scanner.c:1163-1193).
func (e *cryExactScan) lookaheadStartOfType() int {
	sawSplat := false
	finish := func(result int) int {
		if sawSplat && result != cryLookaheadType {
			return cryLookaheadUnknown
		}
		return result
	}
	for {
		e.skipSpace()
		if e.eof() {
			return finish(cryLookaheadUnknown)
		}
		for e.la() == '{' || e.la() == '(' {
			e.adv()
			e.skipSpaceAndNewline()
		}

		if e.la() == 't' {
			e.adv()
			if e.la() == 'y' {
				e.adv()
				if e.la() == 'p' {
					e.adv()
					if e.la() == 'e' {
						e.adv()
						if e.la() == 'o' {
							e.adv()
							if e.la() == 'f' {
								e.adv()
								if e.la() == ':' {
									return finish(cryLookaheadNamedTuple)
								}
								if cryExactIsIdentPart(e.la()) || e.la() == '!' || e.la() == '?' {
									return finish(e.lookaheadStartOfNamedTupleEntry(true))
								}
								return finish(cryLookaheadType)
							}
						}
					}
				}
			}
		} else if e.la() == 's' {
			e.adv()
			if e.la() == 'e' {
				e.adv()
				if e.la() == 'l' {
					e.adv()
					if e.la() == 'f' {
						e.adv()
						if e.la() == ':' {
							return finish(cryLookaheadNamedTuple)
						}
						if cryExactIsIdentPart(e.la()) || e.la() == '!' {
							return finish(e.lookaheadStartOfNamedTupleEntry(true))
						}
						e.skipSpace()
						return finish(e.lookaheadDelimiterOrTypeSuffix())
					}
				}
			}
		} else if ('a' <= e.la() && e.la() <= 'z') || (0x00a0 <= e.la() && e.la() <= 0x10ffffff) {
			return finish(e.lookaheadStartOfNamedTupleEntry(false))
		}

		for 'A' <= e.la() && e.la() <= 'Z' {
			e.consumeConst()
			if e.la() == ':' {
				e.adv()
				if e.la() == ':' {
					e.adv()
					e.skipSpaceAndNewline()
				} else {
					return finish(cryLookaheadNamedTuple)
				}
			} else {
				e.skipSpace()
				return finish(e.lookaheadDelimiterOrTypeSuffix())
			}
		}

		switch e.la() {
		case '_':
			e.adv()
			if !cIsAlnum(rune(e.la())) {
				return finish(cryLookaheadType)
			}
		case '-':
			e.adv()
			if e.la() == '>' {
				return finish(cryLookaheadType)
			}
		case '*':
			e.adv()
			e.skipSpaceAndNewline()
			if e.la() == '*' {
				return finish(cryLookaheadUnknown)
			}
			sawSplat = true
			continue
		case '"', '%':
			return finish(e.lookaheadStartOfNamedTupleEntry(false))
		}
		return finish(cryLookaheadUnknown)
	}
}

// cryScanExact ports inner_scan (C/src/scanner.c:1051-2001).
func cryScanExact(st *cryScannerState, lexer *gotreesitter.ExternalLexer, validSymbols []bool, syms *[cryTokenCount]gotreesitter.Symbol) bool {
	e := &cryExactScan{st: st, lx: lexer, vs: validSymbols, syms: syms, resSym: cryExactNone}
	st.hasLeadingWhitespace = false

	if e.checkForHeredocStart() {
		return true
	}
	if st.previousLineContinued {
		st.previousLineContinued = false
	}
	if e.valid(cryExactDelimitedStringContents) && e.hasActiveLiteral() && e.scanStringContents() {
		return true
	}
	if e.valid(cryExactHeredocContent) && len(st.heredocs) > 0 && e.scanHeredocContents() {
		return true
	}

	e.resSym = cryExactNone
	if !e.scanWhitespace() {
		return false
	}
	if e.resSym != cryExactNone {
		return true
	}

	if e.valid(cryExactPercentLiteralEnd) && e.hasActiveLiteral() {
		if e.la() == int32(e.activeLiteral().closingChar) {
			e.adv()
			e.popLiteral()
			e.setRes(cryExactPercentLiteralEnd)
			return true
		}
	}
	if e.valid(cryExactStringLiteralEnd) && e.hasActiveLiteral() {
		if e.la() == int32(e.activeLiteral().closingChar) {
			e.adv()
			e.popLiteral()
			e.setRes(cryExactStringLiteralEnd)
			return true
		}
	}
	if e.valid(cryExactDelimitedArrayElementStart) && e.hasActiveLiteral() {
		e.setRes(cryExactDelimitedArrayElementStart)
		return true
	}
	if e.valid(cryExactRegexModifier) && e.scanRegexModifier() {
		return true
	}

	switch e.la() {
	case '{':
		braceBlock := e.valid(cryExactStartOfBraceBlock)
		braceExpr := e.valid(cryExactStartOfHashOrTuple) || e.valid(cryExactStartOfNamedTuple)
		braceType := e.valid(cryExactStartOfTupleType) || e.valid(cryExactStartOfNamedTupleType)

		if braceBlock || braceExpr || braceType {
			if braceBlock && braceExpr && braceType {
				return false
			} else if braceBlock && braceExpr {
				e.adv()
				e.setRes(cryExactStartOfBraceBlock)
				return true
			} else if braceBlock && braceType {
				e.adv()
				e.mark()
				switch e.lookaheadStartOfType() {
				case cryLookaheadType:
					e.setRes(cryExactStartOfTupleType)
					return true
				case cryLookaheadNamedTuple:
					e.setRes(cryExactStartOfBraceBlock)
					return true
				default:
					e.setRes(cryExactStartOfBraceBlock)
					return true
				}
			} else if braceExpr && braceType {
				e.adv()
				e.mark()
				switch e.lookaheadStartOfType() {
				case cryLookaheadType:
					e.setRes(cryExactStartOfTupleType)
					return true
				case cryLookaheadNamedTuple:
					e.setRes(cryExactStartOfNamedTuple)
					return true
				default:
					e.setRes(cryExactStartOfHashOrTuple)
					return true
				}
			} else if braceExpr {
				e.adv()
				e.mark()
				e.skipSpaceAndNewline()
				switch e.lookaheadStartOfNamedTupleEntry(false) {
				case cryLookaheadNamedTuple:
					e.setRes(cryExactStartOfNamedTuple)
					return true
				default:
					e.setRes(cryExactStartOfHashOrTuple)
					return true
				}
			} else if braceType {
				e.adv()
				e.mark()
				e.skipSpaceAndNewline()
				switch e.lookaheadStartOfNamedTupleEntry(false) {
				case cryLookaheadNamedTuple:
					e.setRes(cryExactStartOfNamedTupleType)
					return true
				default:
					e.setRes(cryExactStartOfTupleType)
					return true
				}
			} else if braceBlock {
				e.adv()
				e.setRes(cryExactStartOfBraceBlock)
				return true
			}
		}

	case '[':
		if e.valid(cryExactStartOfIndexOperator) {
			if st.hasLeadingWhitespace && e.valid(cryExactStartOfParenlessArgs) {
				return false
			}
			e.adv()
			e.setRes(cryExactStartOfIndexOperator)
			return true
		}

	case '<':
		if e.valid(cryExactHeredocStart) {
			e.adv()
			if e.la() == '<' {
				e.adv()
				if e.la() == '-' {
					e.adv()
					quoted := false
					gotEndQuote := false
					if e.la() == '\'' {
						quoted = true
						e.adv()
					}
					curBytes := e.heredocCurrentBufferSize()
					if curBytes >= cryHeredocBufferSize {
						return false
					}
					maxWordSize := cryHeredocBufferSize - curBytes
					if maxWordSize < 1 {
						return false
					}
					if maxWordSize > cryMaxHeredocWordSize {
						maxWordSize = cryMaxHeredocWordSize
					}
					var word [cryMaxHeredocWordSize + 4]byte
					wordLen := 0
					if cryExactIsIdentPart(e.la()) {
						bs := cryExactCodepointToUTF8(e.la(), word[0:4])
						if bs == 0 {
							return false
						}
						wordLen = bs
						e.adv()
					} else {
						return false
					}
					for wordLen <= maxWordSize {
						if e.la() == '\r' || e.la() == '\n' || e.eof() {
							break
						}
						if e.la() == '\'' && quoted {
							gotEndQuote = true
							e.adv()
							break
						}
						if quoted || cryExactIsIdentPart(e.la()) {
							bs := cryExactCodepointToUTF8(e.la(), word[wordLen:wordLen+4])
							if bs == 0 {
								return false
							}
							wordLen += bs
							e.adv()
						} else {
							break
						}
					}
					if wordLen == 0 {
						return false
					}
					if wordLen > maxWordSize || (wordLen == maxWordSize && cryExactIsIdentPart(e.la())) {
						return false
					}
					if quoted && !gotEndQuote {
						return false
					}
					if len(e.st.heredocs) >= cryMaxHeredocCount || e.heredocCurrentBufferSize()+wordLen > cryHeredocBufferSize {
						return false
					}
					hd := cryHeredoc{
						allowEscapes: !quoted,
						started:      false,
					}
					if n := len(e.st.heredocs); n < cap(e.st.heredocs) {
						dst := e.st.heredocs[:n+1][n].identifier[:0]
						hd.identifier = append(dst, word[:wordLen]...)
					} else {
						hd.identifier = append([]byte(nil), word[:wordLen]...)
					}
					e.pushHeredoc(hd)
					e.setRes(cryExactHeredocStart)
					return true
				}
			}
		}

	case '+':
		if e.valid(cryExactUnaryPlus) || e.valid(cryExactBinaryPlus) {
			e.adv()
			if e.la() == '=' {
				return false
			}
			unaryPriority := (st.hasLeadingWhitespace && !cIsSpace(rune(e.la()))) || e.valid(cryExactEndOfRange)
			if e.valid(cryExactUnaryPlus) && unaryPriority {
				e.setRes(cryExactUnaryPlus)
			} else if e.valid(cryExactBinaryPlus) {
				e.setRes(cryExactBinaryPlus)
			} else {
				e.setRes(cryExactUnaryPlus)
			}
			return true
		}

	case '-':
		if e.valid(cryExactUnaryMinus) || e.valid(cryExactBinaryMinus) {
			e.adv()
			if e.la() == '=' || e.la() == '>' {
				return false
			}
			unaryPriority := (st.hasLeadingWhitespace && !cIsSpace(rune(e.la()))) || e.valid(cryExactEndOfRange)
			if e.valid(cryExactUnaryMinus) && unaryPriority {
				e.setRes(cryExactUnaryMinus)
			} else if e.valid(cryExactBinaryMinus) {
				e.setRes(cryExactBinaryMinus)
			} else {
				e.setRes(cryExactUnaryMinus)
			}
			return true
		}

	case '*':
		if e.valid(cryExactUnaryStar) || e.valid(cryExactBinaryStar) || e.valid(cryExactUnaryDoubleStar) || e.valid(cryExactBinaryDoubleStar) {
			e.adv()
			if e.la() == '=' {
				return false
			}
			if e.la() == '*' {
				e.adv()
				if e.la() == '=' {
					return false
				}
				unaryPriority := st.hasLeadingWhitespace && !cIsSpace(rune(e.la()))
				if e.valid(cryExactUnaryDoubleStar) && unaryPriority {
					e.setRes(cryExactUnaryDoubleStar)
					return true
				} else if e.valid(cryExactBinaryDoubleStar) {
					e.setRes(cryExactBinaryDoubleStar)
					return true
				} else if e.valid(cryExactUnaryDoubleStar) && !cIsSpace(rune(e.la())) {
					e.setRes(cryExactUnaryDoubleStar)
					return true
				}
				return false
			}
			unaryPriority := st.hasLeadingWhitespace && !cIsSpace(rune(e.la()))
			if e.valid(cryExactUnaryStar) && unaryPriority {
				e.setRes(cryExactUnaryStar)
				return true
			} else if e.valid(cryExactBinaryStar) {
				e.setRes(cryExactBinaryStar)
				return true
			} else if e.valid(cryExactUnaryStar) && !cIsSpace(rune(e.la())) {
				e.setRes(cryExactUnaryStar)
				return true
			}
		}

	case '&':
		if e.valid(cryExactUnaryWrappingPlus) ||
			e.valid(cryExactUnaryWrappingMinus) ||
			e.valid(cryExactBinaryWrappingPlus) ||
			e.valid(cryExactBinaryWrappingMinus) ||
			e.valid(cryExactBlockAmpersand) ||
			e.valid(cryExactBinaryAmpersand) {
			e.adv()
			e.mark()
			if e.la() == '+' {
				e.adv()
				if e.la() == '=' {
					return false
				}
				if e.valid(cryExactBinaryWrappingPlus) {
					e.mark()
					e.setRes(cryExactBinaryWrappingPlus)
					return true
				} else if e.valid(cryExactUnaryWrappingPlus) {
					e.mark()
					e.setRes(cryExactUnaryWrappingPlus)
					return true
				}
				return false
			}
			if e.la() == '-' {
				e.adv()
				if e.la() == '=' {
					return false
				}
				if e.la() == '>' {
					unaryPriority := st.hasLeadingWhitespace
					if unaryPriority && e.valid(cryExactBlockAmpersand) {
						e.setRes(cryExactBlockAmpersand)
						return true
					} else if e.valid(cryExactBinaryAmpersand) {
						e.setRes(cryExactBinaryAmpersand)
						return true
					} else if e.valid(cryExactBlockAmpersand) {
						e.setRes(cryExactBlockAmpersand)
						return true
					}
					return false
				}
				if e.valid(cryExactBinaryWrappingMinus) {
					e.mark()
					e.setRes(cryExactBinaryWrappingMinus)
					return true
				} else if e.valid(cryExactUnaryWrappingMinus) {
					e.mark()
					e.setRes(cryExactUnaryWrappingMinus)
					return true
				}
				return false
			}
			if e.la() == '*' || e.la() == '&' || e.la() == '=' {
				return false
			}
			if e.la() == '.' {
				if e.valid(cryExactBlockAmpersand) {
					e.setRes(cryExactBlockAmpersand)
					return true
				}
				return false
			}
			unaryPriority := st.hasLeadingWhitespace && !cIsSpace(rune(e.la()))
			if unaryPriority && e.valid(cryExactBlockAmpersand) {
				e.setRes(cryExactBlockAmpersand)
				return true
			} else if e.valid(cryExactBinaryAmpersand) {
				e.setRes(cryExactBinaryAmpersand)
				return true
			} else if e.valid(cryExactBlockAmpersand) {
				e.setRes(cryExactBlockAmpersand)
				return true
			}
		}

	case '/':
		if e.valid(cryExactRegexStart) || e.valid(cryExactBinarySlash) || e.valid(cryExactBinaryDoubleSlash) {
			e.adv()
			if e.la() == '=' {
				return false
			}
			if e.la() == '/' && e.valid(cryExactBinaryDoubleSlash) {
				e.adv()
				if e.la() == '=' {
					return false
				}
				e.setRes(cryExactBinaryDoubleSlash)
				return true
			}
			if e.valid(cryExactBinarySlash) && !e.valid(cryExactRegexStart) {
				e.setRes(cryExactBinarySlash)
				return true
			} else if e.valid(cryExactRegexStart) && !e.valid(cryExactBinarySlash) {
				e.setRes(cryExactRegexStart)
				return true
			} else if e.valid(cryExactRegexStart) && e.valid(cryExactBinarySlash) {
				if st.hasLeadingWhitespace && !(e.la() == ' ' || e.la() == '\t' || e.la() == '\n' || e.la() == '\r') {
					e.setRes(cryExactRegexStart)
					return true
				}
				e.setRes(cryExactBinarySlash)
				return true
			}
		}

	case '%':
		if e.valid(cryExactStringPercentLiteralStart) ||
			e.valid(cryExactCommandPercentLiteralStart) ||
			e.valid(cryExactStringArrayPercentLitStart) ||
			e.valid(cryExactSymbolArrayPercentLitStart) ||
			e.valid(cryExactRegexPercentLiteralStart) {
			e.adv()
			if e.la() == '=' {
				return false
			}
			litType := byte(cryLitString)
			returnSym := cryExactStringPercentLiteralStart
			switch e.la() {
			case 'Q':
				e.adv()
			case 'q':
				e.adv()
				litType = cryLitStringNoEsc
			case 'x':
				e.adv()
				litType = cryLitCommand
				returnSym = cryExactCommandPercentLiteralStart
			case 'w':
				e.adv()
				litType = cryLitStringArray
				returnSym = cryExactStringArrayPercentLitStart
			case 'i':
				e.adv()
				litType = cryLitSymbolArray
				returnSym = cryExactSymbolArrayPercentLitStart
			case 'r':
				e.adv()
				litType = cryLitRegex
				returnSym = cryExactRegexPercentLiteralStart
			}
			var openingChar, closingChar byte
			switch e.la() {
			case '{':
				openingChar, closingChar = '{', '}'
			case '(':
				openingChar, closingChar = '(', ')'
			case '[':
				openingChar, closingChar = '[', ']'
			case '<':
				openingChar, closingChar = '<', '>'
			case '|':
				openingChar, closingChar = '|', '|'
			default:
				if e.valid(cryExactModuloOperator) {
					e.setRes(cryExactModuloOperator)
					return true
				}
			}
			if openingChar != 0 {
				e.adv()
				if !e.valid(returnSym) {
					return false
				}
				e.setRes(returnSym)
				if len(st.literals) >= cryMaxLiteralCount {
					return false
				}
				e.pushLiteral(cryPercentLiteral{
					openingChar:  openingChar,
					closingChar:  closingChar,
					litType:      litType,
					nestingLevel: 0,
				})
				return true
			}
		} else if e.valid(cryExactModuloOperator) {
			e.adv()
			if e.la() == '=' {
				return false
			}
			e.setRes(cryExactModuloOperator)
			return true
		}

	case '"':
		if e.valid(cryExactStringLiteralStart) {
			e.adv()
			e.pushLiteral(cryPercentLiteral{
				openingChar:  '"',
				closingChar:  '"',
				litType:      cryLitString,
				nestingLevel: 0,
			})
			e.setRes(cryExactStringLiteralStart)
			return true
		} else if e.valid(cryExactStringLiteralEnd) {
			e.adv()
			e.setRes(cryExactStringLiteralEnd)
			return true
		}

	case '\\':
		if e.valid(cryExactLineContinuation) {
			if e.hasActiveLiteral() || e.hasActiveHeredoc() {
				return false
			}
			e.adv()
			if e.la() == '\r' {
				e.adv()
			}
			if e.la() == '\n' {
				e.adv()
				e.setRes(cryExactLineContinuation)
				st.previousLineContinued = true
				return true
			}
		}

	case '.':
		if e.valid(cryExactBeginlessRangeOperator) && !e.valid(cryExactStartOfParenlessArgs) {
			e.adv()
			if e.la() != '.' {
				return false
			}
			e.adv()
			if e.la() == '.' {
				e.adv()
			}
			e.setRes(cryExactBeginlessRangeOperator)
			return true
		}

	case 'e':
		if e.valid(cryExactRegularEnsureKeyword) || e.valid(cryExactModifierEnsureKeyword) {
			e.adv()
			if e.la() != 'n' {
				return false
			}
			e.adv()
			if e.la() != 's' {
				return false
			}
			e.adv()
			if e.la() != 'u' {
				return false
			}
			e.adv()
			if e.la() != 'r' {
				return false
			}
			e.adv()
			if e.la() != 'e' {
				return false
			}
			e.adv()
			if e.nextCharIsIdentifier() {
				return false
			}
			if e.valid(cryExactModifierEnsureKeyword) && !e.valid(cryExactRegularEnsureKeyword) {
				e.setRes(cryExactModifierEnsureKeyword)
				return true
			} else if e.valid(cryExactRegularEnsureKeyword) && !e.valid(cryExactModifierEnsureKeyword) {
				e.setRes(cryExactRegularEnsureKeyword)
				return true
			}
			e.setRes(cryExactModifierEnsureKeyword)
			return true
		}

	case 'i':
		if e.valid(cryExactRegularIfKeyword) || e.valid(cryExactModifierIfKeyword) {
			e.adv()
			if e.la() != 'f' {
				return false
			}
			e.adv()
			if e.nextCharIsIdentifier() {
				return false
			}
			if e.valid(cryExactModifierIfKeyword) && !e.valid(cryExactRegularIfKeyword) {
				e.setRes(cryExactModifierIfKeyword)
				return true
			} else if e.valid(cryExactRegularIfKeyword) && !e.valid(cryExactModifierIfKeyword) {
				e.setRes(cryExactRegularIfKeyword)
				return true
			}
			e.setRes(cryExactModifierIfKeyword)
			return true
		}

	case 'r':
		if e.valid(cryExactRegularRescueKeyword) || e.valid(cryExactModifierRescueKeyword) {
			e.adv()
			if e.la() != 'e' {
				return false
			}
			e.adv()
			if e.la() != 's' {
				return false
			}
			e.adv()
			if e.la() != 'c' {
				return false
			}
			e.adv()
			if e.la() != 'u' {
				return false
			}
			e.adv()
			if e.la() != 'e' {
				return false
			}
			e.adv()
			if e.nextCharIsIdentifier() {
				return false
			}
			if e.valid(cryExactModifierRescueKeyword) && !e.valid(cryExactRegularRescueKeyword) {
				e.setRes(cryExactModifierRescueKeyword)
				return true
			} else if e.valid(cryExactRegularRescueKeyword) && !e.valid(cryExactModifierRescueKeyword) {
				e.setRes(cryExactRegularRescueKeyword)
				return true
			}
			e.setRes(cryExactModifierRescueKeyword)
			return true
		}

	case 'u':
		if e.valid(cryExactRegularUnlessKeyword) || e.valid(cryExactModifierUnlessKeyword) {
			e.adv()
			if e.la() != 'n' {
				return false
			}
			e.adv()
			if e.la() != 'l' {
				return false
			}
			e.adv()
			if e.la() != 'e' {
				return false
			}
			e.adv()
			if e.la() != 's' {
				return false
			}
			e.adv()
			if e.la() != 's' {
				return false
			}
			e.adv()
			if e.nextCharIsIdentifier() {
				return false
			}
			if e.valid(cryExactModifierUnlessKeyword) && !e.valid(cryExactRegularUnlessKeyword) {
				e.setRes(cryExactModifierUnlessKeyword)
				return true
			} else if e.valid(cryExactRegularUnlessKeyword) && !e.valid(cryExactModifierUnlessKeyword) {
				e.setRes(cryExactRegularUnlessKeyword)
				return true
			}
			e.setRes(cryExactModifierUnlessKeyword)
			return true
		}

	case 'y':
		if e.valid(cryExactEndOfWithExpression) {
			e.mark()
			e.adv()
			if e.la() != 'i' {
				return false
			}
			e.adv()
			if e.la() != 'e' {
				return false
			}
			e.adv()
			if e.la() != 'l' {
				return false
			}
			e.adv()
			if e.la() != 'd' {
				return false
			}
			e.adv()
			if e.nextCharIsIdentifier() {
				return false
			}
			e.setRes(cryExactEndOfWithExpression)
			return true
		}
	}

	return false
}
