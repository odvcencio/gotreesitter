//go:build !grammar_subset || grammar_subset_purescript

package grammarruntime

import (
	"encoding/binary"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// Exact port of the pinned tree-sitter-purescript C scanner (C/src/scanner.c and
// C/src/unicode.h at commit f541f95ffd6852fbbe88636317c613285bc105af), used when
// the Go core enables scanmode on the payload.

// psExactUnicodeSymbol ports unicode_symbol (C/src/unicode.h:21).
func psExactUnicodeSymbol(c int32) bool {
	if c < 0 {
		return false
	}
	r := rune(c)
	lo, hi := 0, len(psUnicodeSymbolRanges)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		switch {
		case r < psUnicodeSymbolRanges[m].lo:
			hi = m
		case r > psUnicodeSymbolRanges[m].hi:
			lo = m + 1
		default:
			return true
		}
	}
	return false
}

// psSerializeExact ports tree_sitter_purescript_external_scanner_serialize
// (C/src/scanner.c:1371-1379) and reports whether the full indent stack fit.
func psSerializeExact(indents []uint16, buf []byte) (int, bool) {
	const limit = 1024 // TREE_SITTER_SERIALIZATION_BUFFER_SIZE
	toCopy := 2 * len(indents)
	if toCopy > limit || toCopy > len(buf) {
		return 0, false
	}
	for i, v := range indents {
		binary.LittleEndian.PutUint16(buf[2*i:], v)
	}
	return toCopy, true
}

// psDeserializeExact ports tree_sitter_purescript_external_scanner_deserialize
// (C/src/scanner.c:1386-1394). Note that C only replaces the stack when
// length / 2 > 0 (leaving prior entries intact on length 0 or 1), and copies
// only the complete uint16 elements here to avoid C's odd-length heap overrun.
func psDeserializeExact(indents []uint16, buf []byte) []uint16 {
	els := len(buf) / 2
	if els == 0 {
		return indents
	}
	if cap(indents) < els {
		indents = make([]uint16, 0, els)
	} else {
		indents = indents[:0]
	}
	for i := 0; i < els; i++ {
		indents = append(indents, binary.LittleEndian.Uint16(buf[2*i:2*i+2]))
	}
	return indents
}

const (
	psExactSymOp = iota
	psExactSymStar
	psExactSymTilde
	psExactSymEquals
	psExactSymAtsign
	psExactSymImplicit
	psExactSymBar
	psExactSymComment
	psExactSymInvalid
)

type psExactScan struct {
	lx      *gotreesitter.ExternalLexer
	vs      []bool
	indents *[]uint16
}

func (e *psExactScan) la() int32          { return scanmode.CLookahead(e.lx) }
func (e *psExactScan) isEOF() bool        { return scanmode.AtEOF(e.lx) }
func (e *psExactScan) adv()               { e.lx.Advance(false) }
func (e *psExactScan) skip()              { e.lx.Advance(true) }
func (e *psExactScan) mark()              { e.lx.MarkEnd() }
func (e *psExactScan) sym(tok int) bool   { return tok >= 0 && tok < len(e.vs) && e.vs[tok] }
func (e *psExactScan) column() uint32     { if e.isEOF() { return 0 }; return e.lx.Column() }
func (e *psExactScan) indentExists() bool { return len(*e.indents) != 0 }
func (e *psExactScan) back() uint16       { return (*e.indents)[len(*e.indents)-1] }

// push ports push (C/src/scanner.c:618-621).
func (e *psExactScan) push(ind uint16) { *e.indents = append(*e.indents, ind) }

// pop ports pop (C/src/scanner.c:626-631).
func (e *psExactScan) pop() {
	if e.indentExists() {
		*e.indents = (*e.indents)[:len(*e.indents)-1]
	}
}

// allSyms ports all_syms (C/src/scanner.c:128-133).
func (e *psExactScan) allSyms() bool {
	for i := 0; i <= psTokEmpty; i++ {
		if !e.sym(i) {
			return false
		}
	}
	return true
}

// psExactVaridStartChar ports varid_start_char (C/src/scanner.c:261).
func psExactVaridStartChar(c int32) bool {
	return c == '_' || (c >= 'a' && c <= 'z')
}

// seq ports seq (C/src/scanner.c:274-283).
func (e *psExactScan) seq(s string) bool {
	for i := 0; i < len(s); i++ {
		if int32(s[i]) != e.la() {
			return false
		}
		e.adv()
	}
	return true
}

// psExactIsWS ports isws (C/src/scanner.c:333-338).
func psExactIsWS(c int32) bool {
	switch c {
	case ' ', '\f', '\n', '\r', '\t', '\v':
		return true
	default:
		return false
	}
}

// psExactTokenEnd ports token_end (C/src/scanner.c:343-355).
func psExactTokenEnd(c int32) bool {
	switch c {
	case ' ', '\f', '\n', '\r', '\t', '\v', 0, '(', ')', '[', ']':
		return true
	default:
		return false
	}
}

// token ports token (C/src/scanner.c:361-363).
func (e *psExactScan) token(s string) bool {
	return e.seq(s) && psExactTokenEnd(e.la())
}

// keepLayout ports keep_layout (C/src/scanner.c:375-377).
func (e *psExactScan) keepLayout(indent uint16) bool {
	return e.indentExists() && indent >= e.back()
}

// sameIndent ports same_indent (C/src/scanner.c:382).
func (e *psExactScan) sameIndent(indent uint32) bool {
	return e.indentExists() && indent == uint32(e.back())
}

// smallerIndent ports smaller_indent (C/src/scanner.c:387-389).
func (e *psExactScan) smallerIndent(indent uint32) bool {
	return e.indentExists() && indent < uint32(e.back())
}

// indentLessEq ports indent_lesseq (C/src/scanner.c:391).
func (e *psExactScan) indentLessEq(indent uint32) bool {
	return e.indentExists() && indent <= uint32(e.back())
}

// isNewlineWhere ports is_newline_where (C/src/scanner.c:402-407).
func (e *psExactScan) isNewlineWhere(indent uint32) bool {
	return e.keepLayout(uint16(indent)) &&
		(e.sym(psTokSemicolon) || e.sym(psTokEnd)) &&
		!e.sym(psTokWhere) &&
		e.la() == 'w'
}

// psExactIsNewline ports is_newline (C/src/scanner.c:414-421).
func psExactIsNewline(c int32) bool {
	return c == '\n' || c == '\r' || c == '\f'
}

// psExactSymbolicWithoutBar checks SYMBOLICS_WITHOUT_BAR (C/src/scanner.c:435-454).
func psExactSymbolicWithoutBar(c int32) bool {
	switch c {
	case '!', '#', '$', '%', '&', '*', '+', '.', '/', '<', '>', '?', '^', ':', '=', '-', '~', '@', '\\':
		return true
	default:
		return false
	}
}

// psExactSymbolic ports symbolic (C/src/scanner.c:460-467).
func psExactSymbolic(c int32) bool {
	if psExactSymbolicWithoutBar(c) || c == '|' {
		return true
	}
	return psExactUnicodeSymbol(c)
}

// psExactValidSymopTwoChars ports valid_symop_two_chars (C/src/scanner.c:472-485).
func psExactValidSymopTwoChars(first, second int32) bool {
	switch first {
	case '-':
		return second != '-' && second != '>'
	case '=':
		return second != '>'
	case '<':
		return second != '-'
	case ':':
		return second != ':'
	default:
		return true
	}
}

// psExactExpressionOp ports expression_op (C/src/scanner.c:508-516).
func psExactExpressionOp(typ int) bool {
	return typ == psExactSymOp || typ == psExactSymStar
}

// readSymop ports read_symop + s_symop (C/src/scanner.c:534-563, :883-888).
func (e *psExactScan) readSymop() int {
	var buf [8]int32
	s := buf[:0]
	for psExactSymbolic(e.la()) {
		s = append(s, e.la())
		e.adv()
	}
	if len(s) == 0 || s[0] == 0 {
		return psExactSymInvalid
	}
	c := s[0]
	if len(s) == 1 {
		if c == '#' && psExactVaridStartChar(e.la()) {
			return psExactSymInvalid
		}
		if c == '?' && psExactVaridStartChar(e.la()) {
			return psExactSymImplicit
		}
		if c == '|' {
			return psExactSymBar
		}
		switch c {
		case '*':
			return psExactSymStar
		case '~':
			return psExactSymTilde
		case '=':
			return psExactSymEquals
		case '@':
			return psExactSymAtsign
		case '.', '\\':
			return psExactSymInvalid
		default:
			return psExactSymOp
		}
	}
	if s[0] == '-' && s[1] == '-' {
		return psExactSymComment
	}
	if len(s) == 2 && !psExactValidSymopTwoChars(s[0], s[1]) {
		return psExactSymInvalid
	}
	return psExactSymOp
}

// skipspace ports skipspace (C/src/scanner.c:636-647).
func (e *psExactScan) skipspace() {
	for e.la() == ' ' || e.la() == '\t' {
		e.skip()
	}
}

// layoutEnd ports layout_end (C/src/scanner.c:652-658).
func (e *psExactScan) layoutEnd() psResult {
	if e.sym(psTokEnd) {
		e.pop()
		return psResFinish(psTokEnd)
	}
	return psResCont
}

// endOrSemicolon ports end_or_semicolon (C/src/scanner.c:663-667).
func (e *psExactScan) endOrSemicolon() psResult {
	if res := e.layoutEnd(); res.finished {
		return res
	}
	if e.sym(psTokSemicolon) {
		return psResFinish(psTokSemicolon)
	}
	return psResCont
}

// countIndent ports count_indent (C/src/scanner.c:684-704).
func (e *psExactScan) countIndent() uint32 {
	var indent uint32
	for {
		switch e.la() {
		case '\n', '\r', '\f':
			e.skip()
			indent = 0
		case ' ':
			e.skip()
			indent++
		case '\t':
			e.skip()
			indent += 8
		default:
			return indent
		}
	}
}

// eof ports eof (C/src/scanner.c:715-725).
func (e *psExactScan) eof() psResult {
	if e.isEOF() {
		if e.sym(psTokEmpty) {
			return psResFinish(psTokEmpty)
		}
		if res := e.endOrSemicolon(); res.finished {
			return res
		}
		return psResFail
	}
	return psResCont
}

// initialize ports initialize (C/src/scanner.c:733-742).
func (e *psExactScan) initialize(col uint32) psResult {
	if !e.indentExists() {
		e.mark()
		if e.token("module") {
			return psResFail
		}
		e.push(uint16(col))
		return psResFinish(psTokIndent)
	}
	return psResCont
}

// initializeInit ports initialize_init (C/src/scanner.c:744-750).
func (e *psExactScan) initializeInit() psResult {
	if !e.indentExists() {
		col := e.column()
		if col == 0 {
			return e.initialize(col)
		}
	}
	return psResCont
}

// dot ports dot (C/src/scanner.c:752-759).
func (e *psExactScan) dot() psResult {
	if e.sym(psTokDot) && e.la() == '.' {
		e.adv()
		e.mark()
		if e.sym(psTokDot) {
			return psResFinish(psTokDot)
		}
	}
	return psResCont
}

// dedent ports dedent (C/src/scanner.c:767-770).
func (e *psExactScan) dedent(indent uint32) psResult {
	if e.smallerIndent(indent) {
		return e.layoutEnd()
	}
	return psResCont
}

// newlineWhere ports newline_where (C/src/scanner.c:777-786).
func (e *psExactScan) newlineWhere(indent uint32) psResult {
	if e.isNewlineWhere(indent) {
		e.mark()
		if e.token("where") {
			return e.endOrSemicolon()
		}
		return psResFail
	}
	return psResCont
}

// newlineSemicolon ports newline_semicolon (C/src/scanner.c:791-796).
func (e *psExactScan) newlineSemicolon(indent uint32) psResult {
	if e.sym(psTokSemicolon) && e.sameIndent(indent) {
		return psResFinish(psTokSemicolon)
	}
	return psResCont
}

// newlineInfix ports end_on_infix + newline_infix (C/src/scanner.c:809-821).
func (e *psExactScan) newlineInfix(indent uint32, typ int) psResult {
	if e.indentLessEq(indent) && (psExactExpressionOp(typ) || e.la() == '`') {
		return e.layoutEnd()
	}
	return psResCont
}

// where ports where (C/src/scanner.c:828-837).
func (e *psExactScan) where() psResult {
	if e.token("where") {
		if e.sym(psTokWhere) {
			e.mark()
			return psResFinish(psTokWhere)
		}
		return e.layoutEnd()
	}
	return psResCont
}

// in ports in (C/src/scanner.c:842-849).
func (e *psExactScan) in() psResult {
	if e.sym(psTokIn) && e.token("in") {
		e.mark()
		e.pop()
		return psResFinish(psTokIn)
	}
	return psResCont
}

// elseTok ports else_ (C/src/scanner.c:854-856), preserving the exact evaluation
// order of !token("else instance") && token("else").
func (e *psExactScan) elseTok() psResult {
	if !e.token("else instance") && e.token("else") {
		return e.endOrSemicolon()
	}
	return psResCont
}

// inlineComment ports inline_comment (C/src/scanner.c:862-877).
func (e *psExactScan) inlineComment() psResult {
	for {
		switch e.la() {
		case '\n', '\r', '\f', 0:
			e.mark()
			return psResFinish(psTokComment)
		default:
			e.adv()
		}
	}
}

// symopMarked ports symop_marked (C/src/scanner.c:891-908).
func (e *psExactScan) symopMarked(typ int) psResult {
	switch typ {
	case psExactSymInvalid, psExactSymStar, psExactSymTilde, psExactSymImplicit:
		return psResFail
	case psExactSymAtsign:
		return psResFinish(psTokAtsign)
	case psExactSymEquals:
		return psResFinish(psTokEquals)
	case psExactSymComment:
		return e.inlineComment()
	default:
		return psResCont
	}
}

// symop ports symop (C/src/scanner.c:918-936).
func (e *psExactScan) symop(typ int) psResult {
	if typ == psExactSymBar {
		if e.sym(psTokBar) {
			e.mark()
			return psResFinish(psTokBar)
		}
		if res := e.layoutEnd(); res.finished {
			return res
		}
		return psResFail
	}
	e.mark()
	if res := e.symopMarked(typ); res.finished {
		return res
	}
	return psResFail
}

// minus ports minus (C/src/scanner.c:947-952).
func (e *psExactScan) minus() psResult {
	if !e.seq("--") {
		return psResCont
	}
	for e.la() == '-' {
		e.adv()
	}
	if psExactSymbolic(e.la()) {
		return psResFail
	}
	return e.inlineComment()
}

// multilineComment ports multiline_comment (C/src/scanner.c:957-987).
func (e *psExactScan) multilineComment() psResult {
	for {
		switch e.la() {
		case '-':
			e.adv()
			if e.la() == '}' {
				e.adv()
				e.mark()
				return psResFinish(psTokComment)
			}
		case 0:
			if res := e.eof(); res.finished {
				return res
			}
			return psResFail
		default:
			e.adv()
		}
	}
}

// brace ports brace (C/src/scanner.c:993-999).
func (e *psExactScan) brace() psResult {
	if e.la() != '{' {
		return psResFail
	}
	e.adv()
	if e.la() != '-' {
		return psResFail
	}
	e.adv()
	return e.multilineComment()
}

// comment ports comment (C/src/scanner.c:1004-1018).
func (e *psExactScan) comment() psResult {
	switch e.la() {
	case '-':
		if res := e.minus(); res.finished {
			return res
		}
		return psResFail
	case '{':
		if res := e.brace(); res.finished {
			return res
		}
		return psResFail
	}
	return psResCont
}

// closeLayoutInList ports close_layout_in_list (C/src/scanner.c:1031-1052).
func (e *psExactScan) closeLayoutInList() psResult {
	switch e.la() {
	case ']':
		if e.sym(psTokEnd) {
			e.pop()
			return psResFinish(psTokEnd)
		}
	case ',':
		e.adv()
		if e.sym(psTokComma) {
			e.mark()
			return psResFinish(psTokComma)
		}
		if res := e.layoutEnd(); res.finished {
			return res
		}
		return psResFail
	}
	return psResCont
}

// inlineTokens ports inline_tokens (C/src/scanner.c:1062-1102).
func (e *psExactScan) inlineTokens() psResult {
	c := e.la()
	isSymbolic := false
	switch c {
	case 'w':
		if res := e.where(); res.finished {
			return res
		}
		return psResFail
	case 'i':
		if res := e.in(); res.finished {
			return res
		}
		return psResFail
	case 'e':
		if res := e.elseTok(); res.finished {
			return res
		}
		return psResFail
	case ')':
		if res := e.layoutEnd(); res.finished {
			return res
		}
		return psResFail
	case '!', '#', '$', '%', '&', '*', '+', '.', '/', '<', '>', '?', '^', ':', '=', '-', '~', '@', '\\':
		isSymbolic = true
		fallthrough
	case '{':
		if res := e.comment(); res.finished {
			return res
		}
	}
	if isSymbolic || psExactUnicodeSymbol(c) {
		s := e.readSymop()
		return e.symop(s)
	}
	return e.closeLayoutInList()
}

// layoutStart ports layout_start (C/src/scanner.c:1116-1131).
func (e *psExactScan) layoutStart(col uint32) psResult {
	if e.sym(psTokStart) {
		if e.la() == '-' {
			if res := e.minus(); res.finished {
				return res
			}
		}
		e.push(uint16(col))
		return psResFinish(psTokStart)
	}
	return psResCont
}

// postEndSemicolon ports post_end_semicolon (C/src/scanner.c:1148-1152).
func (e *psExactScan) postEndSemicolon(col uint32) psResult {
	if e.sym(psTokSemicolon) && e.indentLessEq(col) {
		return psResFinish(psTokSemicolon)
	}
	return psResCont
}

// repeatEnd ports repeat_end (C/src/scanner.c:1157-1162).
func (e *psExactScan) repeatEnd(col uint32) psResult {
	if e.sym(psTokEnd) && e.smallerIndent(col) {
		return e.layoutEnd()
	}
	return psResCont
}

// newlineIndent ports newline_indent (C/src/scanner.c:1167-1173).
func (e *psExactScan) newlineIndent(indent uint32) psResult {
	if res := e.dedent(indent); res.finished {
		return res
	}
	if res := e.closeLayoutInList(); res.finished {
		return res
	}
	return e.newlineSemicolon(indent)
}

// newlineToken ports newline_token (C/src/scanner.c:1178-1197).
func (e *psExactScan) newlineToken(indent uint32) psResult {
	c := e.la()
	isSymbolic := psExactSymbolicWithoutBar(c) || c == '|' || c == '`'
	if isSymbolic || psExactUnicodeSymbol(c) {
		s := e.readSymop()
		if res := e.newlineInfix(indent, s); res.finished {
			return res
		}
		return psResFail
	}
	if res := e.newlineWhere(indent); res.finished {
		return res
	}
	if e.la() == 'i' {
		return e.in()
	}
	return psResCont
}

// newline ports newline (C/src/scanner.c:1202-1212).
func (e *psExactScan) newline(indent uint32) psResult {
	if res := e.eof(); res.finished {
		return res
	}
	if res := e.initialize(indent); res.finished {
		return res
	}
	if res := e.comment(); res.finished {
		return res
	}
	if res := e.newlineToken(indent); res.finished {
		return res
	}
	return e.newlineIndent(indent)
}

// immediate ports immediate (C/src/scanner.c:1223-1231).
func (e *psExactScan) immediate(col uint32) psResult {
	if res := e.layoutStart(col); res.finished {
		return res
	}
	if res := e.postEndSemicolon(col); res.finished {
		return res
	}
	if res := e.repeatEnd(col); res.finished {
		return res
	}
	return e.inlineTokens()
}

// initScan ports init (C/src/scanner.c:1240-1250).
func (e *psExactScan) initScan() psResult {
	if res := e.eof(); res.finished {
		return res
	}
	if e.allSyms() {
		return psResFail
	}
	if res := e.initializeInit(); res.finished {
		return res
	}
	if res := e.dot(); res.finished {
		return res
	}
	return psResCont
}

// scanMain ports scan_main (C/src/scanner.c:1255-1267).
func (e *psExactScan) scanMain() psResult {
	e.skipspace()
	if res := e.eof(); res.finished {
		return res
	}
	e.mark()
	if psExactIsNewline(e.la()) {
		e.skip()
		indent := e.countIndent()
		return e.newline(indent)
	}
	col := e.column()
	return e.immediate(col)
}

// psScanExact ports scan_all + eval (C/src/scanner.c:1272-1334).
func psScanExact(indents *[]uint16, lexer *gotreesitter.ExternalLexer, validSymbols []bool, syms *[psTokenCount]gotreesitter.Symbol) bool {
	e := &psExactScan{lx: lexer, vs: validSymbols, indents: indents}
	res := e.initScan()
	if !res.finished {
		res = e.scanMain()
	}
	if res.finished && res.sym != psTokFail {
		if res.sym >= 0 && res.sym < psTokenCount {
			lexer.SetResultSymbol(syms[res.sym])
		}
		return true
	}
	return false
}
