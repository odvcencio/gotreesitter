package gotreesitter

import (
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
	"github.com/odvcencio/gotreesitter/internal/scannerspan"
)

// byteOrderMarkRune is the decoded rune value of a UTF-8 byte order mark
// (the bytes 0xEF 0xBB 0xBF). C tree-sitter excludes it from the column
// count when it is the first character of the source.
const byteOrderMarkRune = '\uFEFF'

// ExternalLexer is the scanner-facing lexer API used by external scanners.
// It mirrors the essential tree-sitter scanner API: lookahead, advance,
// mark_end, and result_symbol.
type ExternalLexer struct {
	source []byte

	startPos int
	pos      int
	endPos   int

	startPoint Point
	point      Point
	endPoint   Point

	// columnData caches the number of code points seen since the start of
	// the current line, matching C tree-sitter's column_data cache. It is
	// invalid after any positional jump (reset, clearSource) and gets
	// recomputed lazily the next time Column() runs. Advance, AdvanceSpaces,
	// and AdvanceUntilNewline keep it up to date in place when it is valid.
	columnData uint32

	// lookaheadEndByte records the largest lexer frontier observed while this
	// scanner attempt ran. The token source carries it across scanner retries.
	lookaheadEndByte uint32
	resultSymbol     Symbol

	// Group the flags so the scanner cursor fits in the padding of the old
	// layout. The legacy DFA token source embeds two external lexers.
	endMarked       bool
	columnDataValid bool

	// didGetColumn records that this scan attempt read Column at least
	// once. It mirrors C tree-sitter's Lexer.did_get_column (lexer.h:34),
	// which ts_lexer__get_column sets (lexer.c:324) and ts_lexer_start
	// clears at the start of every scan attempt (lexer.c:434). reset is
	// this runtime's ts_lexer_start, so it clears the field.
	didGetColumn bool

	// advancedContent is set when Advance(false) is called at least once.
	// It is only used to preserve an explicit MarkEnd position when later
	// Advance(true) calls move startPos past that mark.
	advancedContent bool

	hasResult bool

	// A scan owns these observers. Value-copy rollback must not erase reads or
	// lose the shared cursor used to navigate the included ranges.
	readFrontier *externalReadFrontier
	rangeCursor  *ccore.ScannerCursor
}

type externalReadFrontier struct {
	lookahead uint32
	examined  uint32
	// Forward byte dependencies cannot certify source reads before a scan.
	// Keep this outside value-copy rollback, like the examined frontier.
	nonlocal bool
}

func (l *ExternalLexer) clearSource() {
	observer := l.readFrontier
	if observer != nil {
		*observer = externalReadFrontier{}
	}
	*l = ExternalLexer{readFrontier: observer}
}

func (l *ExternalLexer) reset(source []byte, pos int, row, col uint32) {
	pt := Point{Row: row, Column: col}
	l.source = source
	l.startPos = pos
	l.pos = pos
	l.endPos = pos
	l.startPoint = pt
	l.point = pt
	l.endPoint = pt
	l.endMarked = false
	l.advancedContent = false
	l.resultSymbol = 0
	l.hasResult = false
	l.lookaheadEndByte = 0
	l.columnDataValid = false
	l.columnData = 0
	l.didGetColumn = false
}

func newExternalLexer(source []byte, pos int, row, col uint32) *ExternalLexer {
	l := &ExternalLexer{}
	l.reset(source, pos, row, col)
	return l
}

// Lookahead returns the current rune or 0 at EOF.
func (l *ExternalLexer) Lookahead() rune {
	l.recordReadFrontier()
	if l.atEOF() {
		return 0
	}
	b := l.source[l.pos]
	if b < utf8.RuneSelf {
		return rune(b)
	}
	r, _ := utf8.DecodeRune(l.source[l.pos:])
	return r
}

// EOF reports whether the cursor is at the end of the input, as C's
// lexer->eof(lexer) does. Lookahead returns 0 both at the end of the input and
// for a NUL byte inside it; EOF tells them apart. It records no read.
func (l *ExternalLexer) EOF() bool { return l.atEOF() }

// Previous returns the rune immediately before the current lexer position.
// It returns 0 only at the start of the source (pos <= 0) or when pos is out
// of range. For invalid UTF-8 immediately before pos, it returns
// utf8.RuneError (U+FFFD), matching utf8.DecodeLastRune -- never 0.
//
// Warning: a scanner that reads Previous() looks behind the current scan
// position, which is a byte, not a grammar token. A caller cannot assume the
// preceding byte belongs to the token that logically precedes this position:
// extras (comments, whitespace) the core lexer matches between two scanner
// invocations are invisible to the scanner, so the byte immediately before
// pos can be the tail of a comment rather than the true previous token. A
// scanner that relies on Previous() to decide something as history-sensitive
// as this must track token-boundary state itself across calls (see
// grammars/swift_scanner.go) rather than trust a single raw byte read.
// This lookbehind also breaks external-scanner quiescence obligation 2 (see
// external_scanner_quiescence.go): Scan must depend only on bytes at or after
// the current position plus the valid-symbol set, not on bytes before it. A
// scanner that calls Previous() must not claim StatelessExternalScanner.
func (l *ExternalLexer) Previous() rune {
	if l != nil && l.readFrontier != nil {
		l.readFrontier.nonlocal = true
	}
	if l == nil || l.pos <= 0 || l.pos > len(l.source) {
		return 0
	}
	r, _ := utf8.DecodeLastRune(l.source[:l.pos])
	return r
}

// Advance consumes one rune. When skip is true, consumed bytes are excluded
// from the token span (scanner whitespace skipping behavior).
func (l *ExternalLexer) Advance(skip bool) {
	if cursor := l.includedCursor(); cursor != nil {
		l.advanceIncluded(cursor, skip)
		return
	}
	if l.pos >= len(l.source) {
		l.recordReadFrontier()
		return
	}

	b := l.source[l.pos]
	r := rune(b)
	size := 1
	if b >= utf8.RuneSelf {
		r, size = utf8.DecodeRune(l.source[l.pos:])
	}
	isBOM := l.pos == 0 && r == byteOrderMarkRune
	l.pos += size
	l.recordReadFrontier()
	if r == '\n' {
		l.point.Row++
		l.point.Column = 0
		l.columnData = 0
		l.columnDataValid = true
	} else {
		if l.columnDataValid && !isBOM {
			l.columnData++
		}
		l.point.Column += uint32(size)
	}

	if skip {
		l.startPos = l.pos
		l.startPoint = l.point
		// Note: endPos/endPoint are NOT updated here.  In C tree-sitter,
		// ts_lexer_advance(skip=true) only moves token_start_position, not
		// token_end_position.  MarkEnd() is the sole way to advance endPos.
		// This matters for scanners (e.g. YAML) that mark the end before
		// skipping whitespace and then return a zero-width token: the parser
		// must re-position at the mark, not past the skipped bytes.
	} else {
		l.advancedContent = true
	}
}

// AdvanceSpaces consumes consecutive ASCII spaces and returns the number of
// bytes consumed. It is equivalent to repeated Advance(skip) while Lookahead is
// a space, but avoids per-byte rune decoding in external scanners that skip
// indentation runs.
func (l *ExternalLexer) AdvanceSpaces(skip bool) int {
	if l == nil {
		return 0
	}
	if cursor := l.includedCursor(); cursor != nil {
		var n int
		for l.Lookahead() == ' ' {
			n += l.advanceIncluded(cursor, skip)
		}
		return n
	}
	l.recordReadFrontier()
	if l.pos >= len(l.source) || l.source[l.pos] != ' ' {
		return 0
	}
	start := l.pos
	for l.pos < len(l.source) && l.source[l.pos] == ' ' {
		l.pos++
	}
	l.recordReadFrontier()
	n := l.pos - start
	l.point.Column += uint32(n)
	if l.columnDataValid {
		l.columnData += uint32(n)
	}
	if skip {
		l.startPos = l.pos
		l.startPoint = l.point
	} else {
		l.advancedContent = true
	}
	return n
}

// AdvanceUntilNewline consumes bytes up to, but not including, '\n' or EOF and
// returns the number of bytes consumed. For non-newline bytes, Advance updates
// Column by the UTF-8 width, which is equal to the byte count for the whole
// consumed span.
func (l *ExternalLexer) AdvanceUntilNewline(skip bool) int {
	if l == nil {
		return 0
	}
	if cursor := l.includedCursor(); cursor != nil {
		var n int
		for !l.atEOF() && l.Lookahead() != '\n' {
			n += l.advanceIncluded(cursor, skip)
		}
		return n
	}
	l.recordReadFrontier()
	if l.pos >= len(l.source) || l.source[l.pos] == '\n' {
		return 0
	}
	start := l.pos
	for l.pos < len(l.source) && l.source[l.pos] != '\n' {
		l.pos++
	}
	l.recordReadFrontier()
	n := l.pos - start
	l.point.Column += uint32(n)
	if l.columnDataValid {
		segment := l.source[start:l.pos]
		if start == 0 && hasBOMPrefix(segment) {
			segment = segment[3:]
		}
		l.columnData += uint32(utf8.RuneCount(segment))
	}
	if skip {
		l.startPos = l.pos
		l.startPoint = l.point
	} else {
		l.advancedContent = true
	}
	return n
}

// AdvanceLineContent consumes valid UTF-8 before CR, LF, NUL, an invalid
// UTF-8 byte, or EOF. It returns consumed bytes, rune count, and the last rune.
// Invalid bytes remain for the caller's existing scalar path.
func (l *ExternalLexer) AdvanceLineContent(skip bool) (int, int, rune) {
	if l == nil {
		return 0, 0, 0
	}
	if cursor := l.includedCursor(); cursor != nil {
		var n, count int
		var last rune
		for {
			ch := l.cLookahead()
			if ch <= 0 || ch == '\r' || ch == '\n' {
				return n, count, last
			}
			n += l.advanceIncluded(cursor, skip)
			count++
			last = rune(ch)
		}
	}
	if l.pos >= len(l.source) {
		l.recordReadFrontier()
		return 0, 0, 0
	}
	start := l.pos
	n, count, last := scannerspan.LineContent(l.source[start:])
	if n == 0 {
		l.recordReadFrontier()
		return 0, 0, 0
	}
	l.pos += n
	// All consumed rune starts are valid UTF-8, so each contributes only
	// cursor+1. The final cursor dominates them and still records an invalid
	// boundary's extra four bytes before the caller takes the scalar path.
	l.recordReadFrontier()
	l.point.Column += uint32(n)
	if l.columnDataValid {
		columns := count
		if start == 0 && hasBOMPrefix(l.source[:n]) {
			columns--
		}
		l.columnData += uint32(columns)
	}
	if skip {
		l.startPos = l.pos
		l.startPoint = l.point
	} else {
		l.advancedContent = true
	}
	return n, count, last
}

// MarkEnd marks the current scanner position as the token end.
func (l *ExternalLexer) MarkEnd() {
	l.endPos, l.endPoint = l.pos, l.point
	if l.includedCursor() != nil {
		l.endPos, l.endPoint = l.tokenEnd()
	}
	l.endMarked = true
}

// SetResultSymbol sets the token symbol to emit when Scan returns true.
func (l *ExternalLexer) SetResultSymbol(sym Symbol) {
	l.resultSymbol = sym
	l.hasResult = true
}

// lookaheadEndByteAtCursor mirrors ts_lexer_finish for an external scanner.
// Tree-sitter records one byte beyond the current cursor, plus four bytes when
// the current lookahead is an invalid UTF-8 sequence.
func (l *ExternalLexer) lookaheadEndByteAtCursor() uint32 {
	if l == nil {
		return 0
	}
	pos := l.pos
	if pos < 0 {
		pos = 0
	}
	frontier := uint64(pos) + 1
	// Only a non-ASCII lead byte can be an invalid sequence; skip the decode
	// for the ASCII case.
	if pos < len(l.source) && l.source[pos] >= utf8.RuneSelf && !l.atEOF() {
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

// recordReadFrontier updates the observer's frontier/examined maxima for the
// current cursor position. It is called on essentially every ExternalLexer
// primitive (Lookahead, Advance, AdvanceSpaces, AdvanceUntilNewline, and at
// EOF), including more than once per position when a scanner peeks or marks
// without advancing in between -- a benchmark host's harness measured that
// recomputing lookaheadEndByteAtCursor's decode plus both maxUint32 updates
// on every one of those calls costs YAML 25% flat.
//
// The lazy skip below must reproduce EXACTLY what the eager form above always
// computed: the running max of lookaheadEndByteAtCursor(pos) over every call.
// A skip is only sound when THIS position's contribution provably cannot
// exceed what an earlier call already recorded -- earlier meaning temporally
// earlier, not necessarily at a smaller pos, since a scanner can roll back
// its cursor after a speculative read (rf outlives any single value-copy of
// the ExternalLexer; see the readFrontier field doc comment).
// lookaheadEndByteAtCursor's own frontier for a given pos is exactly pos+1
// for an ASCII byte (or at EOF, where there is no byte to decode) and can
// reach pos+5 for a non-ASCII lead byte that turns out to be invalid UTF-8 --
// and that penalty was never evaluated for THIS pos if the previously
// recorded max came from decoding a DIFFERENT, farther-ahead position. So:
//
//   - ASCII byte at pos, or pos at/past EOF: the contribution is exactly
//     pos+1, no ambiguity, so skip once the recorded frontier already
//     reaches pos+1. This covers the common cases -- a repeated peek at an
//     unchanged pos, and backtracking into ASCII territory an earlier
//     forward scan already covered -- with one cheap byte read.
//   - Non-ASCII byte at pos: skip only once the recorded frontier already
//     clears pos+5, the worst case regardless of this byte's actual
//     validity. Otherwise fall through to the exact computation.

// recordReadFrontierObserverForTest, when non-nil, is called with the cursor
// position on every recordReadFrontier invocation, including one the lazy
// skip below short-circuits. It exists solely so an external differential
// test (external_lexer_frontier_differential_test.go) can independently
// replay the exact position sequence a real scan visits through the eager
// formula and compare the result against the lazy path's actual output. It
// is nil outside that test, costing one nil check per call.
var recordReadFrontierObserverForTest func(pos int)

func (l *ExternalLexer) recordReadFrontier() {
	if l.readFrontier != nil || recordReadFrontierObserverForTest != nil {
		l.updateReadFrontier()
	}
}

func (l *ExternalLexer) updateReadFrontier() {
	if recordReadFrontierObserverForTest != nil {
		recordReadFrontierObserverForTest(l.pos)
	}
	rf := l.readFrontier
	if rf == nil {
		return
	}
	pos := l.pos
	if pos < 0 {
		pos = 0
	}
	deterministic := pos >= len(l.source) || l.source[pos] < utf8.RuneSelf
	if deterministic {
		if uint64(pos)+1 <= uint64(rf.lookahead) {
			return
		}
	} else if uint64(pos)+5 <= uint64(rf.lookahead) {
		return
	}
	frontier := l.lookaheadEndByteAtCursor()
	rf.lookahead = maxUint32(rf.lookahead, frontier)
	rf.examined = maxUint32(rf.examined, tokenInvariantExaminedEnd(l.source, frontier))
}

// Column returns the number of code points since the start of the current
// line at the scanner cursor (0-based), matching C tree-sitter's
// ts_lexer__get_column. This is a code-point count, not a byte offset:
// each multi-byte UTF-8 rune before the cursor on this line counts once. A
// leading byte order mark at the very start of the source does not count.
// Token StartPoint/EndPoint columns remain byte offsets; use those for byte
// positions and Column only for code-point-based scanner logic (for example,
// fixed-column layouts).
func (l *ExternalLexer) Column() uint32 {
	if l.readFrontier != nil {
		l.readFrontier.nonlocal = true
	}
	l.didGetColumn = true
	if !l.columnDataValid {
		l.computeColumnData()
	}
	return l.columnData
}

// computeColumnData recomputes columnData by walking the current line's
// bytes from its start up to the cursor, mirroring C's lazy recomputation
// in ts_lexer__get_column: back up to the line start, then count code
// points up to the goal byte.
func (l *ExternalLexer) computeColumnData() {
	if cursor := l.includedCursor(); cursor != nil {
		l.computeIncludedColumn(cursor)
		return
	}
	lineStart := l.pos - int(l.point.Column)
	if lineStart < 0 {
		lineStart = 0
	}
	end := l.pos
	if end > len(l.source) {
		end = len(l.source)
	}
	if lineStart > end {
		lineStart = end
	}
	// Replaying the line as C does reaches the end of the current rune
	// if the original cursor fell between its bytes.
	if end > lineStart && end < len(l.source) && !utf8.RuneStart(l.source[end]) {
		start := end - 1
		lower := max(lineStart, end-utf8.UTFMax+1)
		for start > lower && !utf8.RuneStart(l.source[start]) {
			start--
		}
		_, width := utf8.DecodeRune(l.source[start:])
		if boundary := start + width; boundary > end {
			l.point.Column += uint32(boundary - end)
			l.pos, end = boundary, boundary
		}
	}
	segment := l.source[lineStart:end]
	if lineStart == 0 && hasBOMPrefix(segment) {
		segment = segment[3:]
	}
	l.columnData = uint32(utf8.RuneCount(segment))
	l.columnDataValid = true
}

// hasBOMPrefix reports whether b starts with the UTF-8 byte order mark
// (0xEF 0xBB 0xBF).
func hasBOMPrefix(b []byte) bool {
	return len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF
}

// GetColumn returns the current column (0-based) at the scanner cursor.
//
// Deprecated: use Column.
func (l *ExternalLexer) GetColumn() uint32 {
	return l.Column()
}

// HasPreviousBytes reports whether the bytes immediately before the scanner
// cursor match text. External scanners use this to guard context-sensitive
// content tokens when merged parser states expose them too broadly.
func (l *ExternalLexer) HasPreviousBytes(text string) bool {
	if text == "" {
		return true
	}
	if l.readFrontier != nil {
		l.readFrontier.nonlocal = true
	}
	start := l.pos - len(text)
	if start < 0 {
		return false
	}
	for i := 0; i < len(text); i++ {
		if l.source[start+i] != text[i] {
			return false
		}
	}
	return true
}

func (l *ExternalLexer) token() (Token, bool) {
	if !l.hasResult {
		return Token{}, false
	}
	endPos := l.endPos
	endPoint := l.endPoint
	if !l.endMarked {
		// C tree-sitter calls mark_end(current_position) during lexer_finish
		// when a successful external scan never marked an end explicitly.
		// That means skip-only scans default to the cursor after skipped
		// whitespace, not back at the scan start.
		endPos, endPoint = l.tokenEnd()
	}
	// When endPos < startPos the scanner marked a position before skip
	// advanced startPos past it.  This yields a zero-width token at the
	// mark position — the parser will re-position the lexer there so the
	// skipped bytes are re-encountered on the next scan, matching C
	// tree-sitter semantics.
	if endPos < l.startPos {
		lookaheadEndByte := maxUint32(l.lookaheadEndByte, l.lookaheadEndByteAtCursor())
		if lookaheadEndByte < uint32(endPos) {
			lookaheadEndByte = uint32(endPos)
		}
		return Token{
			Symbol:                l.resultSymbol,
			StartByte:             uint32(endPos),
			EndByte:               uint32(endPos),
			StartPoint:            endPoint,
			EndPoint:              endPoint,
			lexerLookaheadEndByte: lookaheadEndByte,
			lexFlags:              lexFlagIf(l.didGetColumn, tokenFlagDependsOnColumn),
		}, true
	}

	lookaheadEndByte := maxUint32(l.lookaheadEndByte, l.lookaheadEndByteAtCursor())
	if lookaheadEndByte < uint32(endPos) {
		lookaheadEndByte = uint32(endPos)
	}
	return Token{
		Symbol:                l.resultSymbol,
		Text:                  bytesToStringNoCopy(l.source[min(l.startPos, len(l.source)):min(endPos, len(l.source))]),
		StartByte:             uint32(l.startPos),
		EndByte:               uint32(endPos),
		StartPoint:            l.startPoint,
		EndPoint:              endPoint,
		lexerLookaheadEndByte: lookaheadEndByte,
		lexFlags:              lexFlagIf(l.didGetColumn, tokenFlagDependsOnColumn),
	}, true
}

// atEOF reports whether the cursor is at the end of the selected input. It records no
// read, as C's lexer->eof(lexer) reads no character.
func (l *ExternalLexer) atEOF() bool {
	if l.pos >= len(l.source) {
		return true
	}
	cursor := l.includedCursor()
	return cursor != nil && cursor.AtSelectedEnd(uint32(l.pos))
}

// cLookahead is the lookahead as C sees it: -1 (TS_DECODE_ERROR) for a byte that
// is not valid UTF-8, where Lookahead returns U+FFFD.
func (l *ExternalLexer) cLookahead() int32 {
	r := l.Lookahead()
	if r == utf8.RuneError && l.pos < len(l.source) {
		if _, size := utf8.DecodeRune(l.source[l.pos:]); size == 1 {
			return -1
		}
	}
	return int32(r)
}

// atRangeStart is C's is_at_included_range_start scanner callback.
func (l *ExternalLexer) atRangeStart() bool {
	if cursor := l.includedCursor(); cursor != nil {
		return cursor.At(l.includedPosition()).AtRangeStart()
	}
	return l.pos == 0 && !l.atEOF()
}

func (l *ExternalLexer) includedCursor() *ccore.ScannerCursor {
	return l.rangeCursor
}

func (l *ExternalLexer) includedPosition() ccore.Length {
	return ccore.NewLength(uint32(l.pos), l.point.Row, l.point.Column)
}

func (l *ExternalLexer) moveToIncludedPosition(position ccore.Length) {
	l.pos = int(position.Bytes())
	l.point = Point{Row: position.Row(), Column: position.Col()}
}

func (l *ExternalLexer) advanceIncluded(start *ccore.ScannerCursor, skip bool) int {
	cursor := start.At(l.includedPosition())
	r, width := cursor.Advance()
	if width == 0 {
		return 0
	}
	isBOM := l.pos == 0 && r == byteOrderMarkRune
	// A scanner can restore a value copy of ExternalLexer. The next use
	// locates its saved position independently of this cached cursor.
	*start = cursor
	l.moveToIncludedPosition(cursor.Position())
	if r == '\n' {
		l.columnData, l.columnDataValid = 0, true
	} else if l.columnDataValid && !isBOM {
		l.columnData++
	}
	if skip {
		l.startPos, l.startPoint = l.pos, l.point
	} else {
		l.advancedContent = true
	}
	return int(width)
}

func (l *ExternalLexer) tokenEnd() (int, Point) {
	if start := l.includedCursor(); start != nil && !l.atEOF() {
		end := start.At(l.includedPosition()).MarkEnd()
		return int(end.Bytes()), Point{Row: end.Row(), Column: end.Col()}
	}
	return l.pos, l.point
}

func (l *ExternalLexer) computeIncludedColumn(start *ccore.ScannerCursor) {
	goal := uint32(l.pos)
	lineStart := max(l.pos-int(l.point.Column), 0)
	cursor := start.At(ccore.NewLength(uint32(lineStart), l.point.Row, 0))
	l.columnData, l.columnDataValid = 0, true
	for !cursor.EOF() && cursor.Position().Bytes() < goal {
		at := cursor.Position()
		r, _ := cursor.Advance()
		if r == '\n' {
			l.columnData = 0
		} else if at.Bytes() != 0 || r != byteOrderMarkRune {
			l.columnData++
		}
	}
	*start = cursor
	l.moveToIncludedPosition(cursor.Position())
}

func init() {
	scanmode.SetProbes(
		func(lexer any) bool { el, ok := lexer.(*ExternalLexer); return ok && el.atEOF() },
		func(lexer any) int32 {
			if el, ok := lexer.(*ExternalLexer); ok {
				return el.cLookahead()
			}
			return int32(lexer.(interface{ Lookahead() rune }).Lookahead())
		},
		func(lexer any) bool { el, ok := lexer.(*ExternalLexer); return ok && el.atRangeStart() },
	)
}
