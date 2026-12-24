package scanner

import (
	"bytes"
	"unicode/utf8"
)

// byteOrderMarkRune is the decoded rune value of a UTF-8 byte order mark
// (the bytes 0xEF 0xBB 0xBF). C tree-sitter excludes it from the column
// count when it is the first character of the source.
const byteOrderMarkRune = '\uFEFF'

// Lexer is the scanner-facing lexer state and engine backing gotreesitter's
// ExternalLexer. It mirrors the essential tree-sitter scanner API: lookahead,
// advance, mark_end, column, and result_symbol.
type Lexer struct {
	source []byte

	startPos int
	pos      int
	endPos   int

	startPoint Point
	point      Point
	endPoint   Point

	// columnData caches the number of code points seen since the start of
	// the current line, matching C tree-sitter's column_data cache. It is
	// invalid after any positional jump (Reset, ClearSource) and gets
	// recomputed lazily the next time Column() runs. Advance, AdvanceSpaces,
	// and AdvanceUntilNewline keep it up to date in place when it is valid.
	columnData uint32

	// lookaheadEndByte records the largest lexer frontier observed while this
	// scanner attempt ran. The token source carries it across scanner retries.
	lookaheadEndByte uint32

	// look is the character at pos, as C's lexer->lookahead holds it (lexer.c:106-141): the
	// code point, 0 at the end of the selected input, and -1 (TS_DECODE_ERROR) for a byte
	// that is not valid UTF-8. hasLook is false at the end of the selected input. Every
	// method that sets pos calls readLookahead, so a scanner that looks at a character
	// several times decodes it once.
	look    int32
	hasLook bool

	resultSymbol Symbol

	endMarked       bool
	columnDataValid bool

	// didGetColumn records that this scan attempt read Column at least
	// once. It mirrors C tree-sitter's Lexer.did_get_column (lexer.h:34),
	// which ts_lexer__get_column sets (lexer.c:324) and ts_lexer_start
	// clears at the start of every scan attempt (lexer.c:434). Reset is
	// this runtime's ts_lexer_start, so it clears the field.
	didGetColumn bool

	// advancedContent is set when Advance(false) is called at least once.
	// It is only used to preserve an explicit MarkEnd position when later
	// Advance(true) calls move startPos past that mark.
	advancedContent bool

	hasResult bool

	// rangeCursor navigates non-contiguous included ranges during a scan.
	rangeCursor RangeCursor
}

// NewLexer allocates and initializes a Lexer at (pos, row, col).
func NewLexer(source []byte, pos int, row, col uint32) *Lexer {
	l := &Lexer{}
	l.Reset(source, pos, row, col)
	return l
}

// Reset re-initializes l for a new scan attempt at (pos, row, col), matching
// C tree-sitter's ts_lexer_start.
func (l *Lexer) Reset(source []byte, pos int, row, col uint32) {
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
	l.rangeCursor = nil
	l.readLookahead()
}

// readLookahead sets look and hasLook for the character at pos (C/lexer.c:106-141
// ts_lexer__get_lookahead).
func (l *Lexer) readLookahead() {
	if uint(l.pos) >= uint(len(l.source)) || l.rangeCursor != nil && l.rangeCursor.AtSelectedEnd(uint32(l.pos)) {
		l.look, l.hasLook = 0, false
		return
	}
	l.hasLook = true
	if b := l.source[l.pos]; b < utf8.RuneSelf {
		l.look = int32(b)
		return
	}
	r, size := utf8.DecodeRune(l.source[l.pos:])
	if r == utf8.RuneError && size == 1 {
		r = -1
	}
	l.look = r
}

// ResetIncluded re-initializes l for a scan over included ranges navigated by
// cursor. When cursor is non-nil and the scan starts at byte 0 of non-empty
// input, it mirrors C's leading-BOM skip and column-zero initialization.
func (l *Lexer) ResetIncluded(source []byte, pos int, row, col uint32, cursor RangeCursor) {
	l.Reset(source, pos, row, col)
	if cursor != nil {
		l.rangeCursor = cursor
		l.readLookahead()
		if pos == 0 && l.hasLook {
			if l.Lookahead() == byteOrderMarkRune {
				l.Advance(true)
			}
			l.columnData, l.columnDataValid = 0, true
		}
	}
}

// ClearSource zeroes l so pooled parsers retain no reference to the document
// slice or included-range cursor.
func (l *Lexer) ClearSource() {
	if l != nil {
		*l = Lexer{}
	}
}

// Result extracts the token recorded in l after a scan. It returns (zero, false)
// when no result symbol was set. Calling Result has no side effects.
func (l *Lexer) Result() (ScanResult, bool) {
	if l == nil || !l.hasResult {
		return ScanResult{}, false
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
	lookaheadEndByte := max(l.lookaheadEndByte, l.lookaheadEndByteAtCursor())
	if lookaheadEndByte < uint32(endPos) {
		lookaheadEndByte = uint32(endPos)
	}
	// When endPos < startPos the scanner marked a position before skip
	// advanced startPos past it. This yields a zero-width token at the
	// mark position — the parser will re-position the lexer there so the
	// skipped bytes are re-encountered on the next scan, matching C
	// tree-sitter semantics.
	if endPos < l.startPos {
		return ScanResult{
			Symbol:           l.resultSymbol,
			StartByte:        uint32(endPos),
			EndByte:          uint32(endPos),
			StartPoint:       endPoint,
			EndPoint:         endPoint,
			LookaheadEndByte: lookaheadEndByte,
			DependsOnColumn:  l.didGetColumn,
		}, true
	}
	startSlice := min(l.startPos, len(l.source))
	endSlice := min(endPos, len(l.source))
	var text []byte
	if startSlice < endSlice {
		text = l.source[startSlice:endSlice]
	}
	return ScanResult{
		Symbol:           l.resultSymbol,
		Text:             text,
		StartByte:        uint32(l.startPos),
		EndByte:          uint32(endPos),
		StartPoint:       l.startPoint,
		EndPoint:         endPoint,
		LookaheadEndByte: lookaheadEndByte,
		DependsOnColumn:  l.didGetColumn,
	}, true
}

// ResultSymbol returns the currently recorded result symbol and whether one
// has been set on l.
func (l *Lexer) ResultSymbol() (Symbol, bool) {
	if l == nil || !l.hasResult {
		return 0, false
	}
	return l.resultSymbol, true
}

// ClearResult clears any result symbol recorded on l.
func (l *Lexer) ClearResult() {
	if l != nil {
		l.resultSymbol = 0
		l.hasResult = false
	}
}

// DidGetColumn reports whether Column (or GetColumn) was called during this
// scan attempt.
func (l *Lexer) DidGetColumn() bool {
	return l != nil && l.didGetColumn
}

// LookaheadEndByte returns the lookahead frontier byte at l's current cursor,
// matching C tree-sitter's ts_lexer_finish.
func (l *Lexer) LookaheadEndByte() uint32 {
	return l.lookaheadEndByteAtCursor()
}

// Snapshot returns a side-effect-free view of l's state. Calling Snapshot does
// not trigger lazy Column computation or alter any lexer bookkeeping.
func (l *Lexer) Snapshot() LexerState {
	if l == nil {
		return LexerState{}
	}
	frontier := max(l.lookaheadEndByte, l.lookaheadEndByteAtCursor())
	return LexerState{
		Source:           l.source,
		StartPos:         l.startPos,
		Pos:              l.pos,
		EndPos:           l.endPos,
		StartPoint:       l.startPoint,
		Point:            l.point,
		EndPoint:         l.endPoint,
		ResultSymbol:     l.resultSymbol,
		HasResult:        l.hasResult,
		EndMarked:        l.endMarked,
		DidGetColumn:     l.didGetColumn,
		LookaheadEndByte: frontier,
		HasRangeCursor:   l.rangeCursor != nil,
	}
}

// AtEOF reports whether l is at the end of the selected input.
func (l *Lexer) AtEOF() bool {
	return l == nil || !l.hasLook
}

// CLookahead returns l's current lookahead as C sees it: the code point, 0 at
// EOF or on a NUL byte, and -1 (TS_DECODE_ERROR) on an invalid UTF-8 byte.
func (l *Lexer) CLookahead() int32 {
	if l == nil {
		return 0
	}
	return l.look
}

// AtRangeStart reports whether l sits at the start of an included range
// (C's lexer->is_at_included_range_start).
func (l *Lexer) AtRangeStart() bool {
	return l != nil && l.atRangeStart()
}

// Lookahead returns the current rune, U+FFFD for an invalid UTF-8 byte, or 0 at EOF.
func (l *Lexer) Lookahead() rune {
	if l.look < 0 {
		return utf8.RuneError
	}
	return l.look
}

// EOF reports whether the cursor is at the end of the input, as C's
// lexer->eof(lexer) does. Lookahead returns 0 both at the end of the input and
// for a NUL byte inside it; EOF tells them apart. It records no read.
func (l *Lexer) EOF() bool { return !l.hasLook }

// Previous returns the rune immediately before the current lexer position.
// It returns 0 only at the start of the source (pos <= 0) or when pos is out
// of range. For invalid UTF-8 immediately before pos, it returns
// utf8.RuneError (U+FFFD), matching utf8.DecodeLastRune -- never 0.
func (l *Lexer) Previous() rune {
	if l == nil || l.pos <= 0 || l.pos > len(l.source) {
		return 0
	}
	r, _ := utf8.DecodeLastRune(l.source[:l.pos])
	return r
}

// Advance consumes one rune. When skip is true, consumed bytes are excluded
// from the token span (scanner whitespace skipping behavior).
func (l *Lexer) Advance(skip bool) {
	if cursor := l.rangeCursor; cursor != nil {
		l.advanceIncluded(cursor, skip)
		return
	}
	if !l.hasLook {
		return
	}

	r, size := l.look, 1
	if uint32(r) >= utf8.RuneSelf {
		r, size = utf8.DecodeRune(l.source[l.pos:])
	}
	isBOM := l.pos == 0 && r == byteOrderMarkRune
	l.pos += size
	l.readLookahead()
	pt := l.point
	if r == '\n' {
		pt.Row++
		pt.Column = 0
		l.columnData = 0
		l.columnDataValid = true
	} else {
		if l.columnDataValid && !isBOM {
			l.columnData++
		}
		pt.Column += uint32(size)
	}
	l.point = pt

	if skip {
		l.startPos = l.pos
		l.startPoint = pt
		// Note: endPos/endPoint are NOT updated here. In C tree-sitter,
		// ts_lexer_advance(skip=true) only moves token_start_position, not
		// token_end_position. MarkEnd() is the sole way to advance endPos.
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
func (l *Lexer) AdvanceSpaces(skip bool) int {
	if l == nil {
		return 0
	}
	if cursor := l.rangeCursor; cursor != nil {
		var n int
		for l.Lookahead() == ' ' {
			w := l.advanceIncluded(cursor, skip)
			if w == 0 {
				break
			}
			n += w
		}
		return n
	}
	if l.pos >= len(l.source) || l.source[l.pos] != ' ' {
		return 0
	}
	start := l.pos
	for l.pos < len(l.source) && l.source[l.pos] == ' ' {
		l.pos++
	}
	l.readLookahead()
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
func (l *Lexer) AdvanceUntilNewline(skip bool) int {
	if l == nil {
		return 0
	}
	if cursor := l.rangeCursor; cursor != nil {
		var n int
		for l.hasLook && l.look != '\n' {
			w := l.advanceIncluded(cursor, skip)
			if w == 0 {
				break
			}
			n += w
		}
		return n
	}
	if l.pos >= len(l.source) || l.source[l.pos] == '\n' {
		return 0
	}
	start := l.pos
	for l.pos < len(l.source) && l.source[l.pos] != '\n' {
		l.pos++
	}
	l.readLookahead()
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

// ByteSet is a set of bytes.
type ByteSet [256]bool

// NewByteSet returns the set of the bytes in s.
func NewByteSet(s string) *ByteSet {
	set := new(ByteSet)
	for i := range len(s) {
		set[s[i]] = true
	}
	return set
}

// AdvanceUntil consumes the characters before the next byte of stop, or all that are left, and
// reports whether there were any. It does what Advance(false) does for each of them. If stop has a
// byte that is not ASCII, it must have all of them, so that the run cannot end inside a character. In
// included ranges it consumes nothing, so the caller must be able to go on with Advance.
func (l *Lexer) AdvanceUntil(stop *ByteSet) bool {
	if l.rangeCursor != nil {
		return false
	}
	start, end := l.pos, l.pos
	for end < len(l.source) && !stop[l.source[end]] {
		end++
	}
	if start == end {
		return false
	}
	l.pos = end
	l.readLookahead()
	run := l.source[start:end]
	if n := bytes.LastIndexByte(run, '\n') + 1; n > 0 {
		l.point = Point{Row: l.point.Row + uint32(bytes.Count(run[:n], []byte{'\n'}))}
		l.columnData, l.columnDataValid = 0, true
		start, run = start+n, run[n:]
	}
	l.point.Column += uint32(len(run))
	if l.columnDataValid {
		if start == 0 && hasBOMPrefix(run) {
			run = run[3:]
		}
		l.columnData += uint32(utf8.RuneCount(run))
	}
	l.advancedContent = true
	return true
}

// AdvanceLineContent consumes valid UTF-8 before CR, LF, NUL, an invalid
// UTF-8 byte, or EOF. It returns consumed bytes, rune count, and the last rune.
// Invalid bytes remain for the caller's existing scalar path.
func (l *Lexer) AdvanceLineContent(skip bool) (int, int, rune) {
	if l == nil {
		return 0, 0, 0
	}
	if cursor := l.rangeCursor; cursor != nil {
		var n, count int
		var last rune
		for {
			ch := l.look
			if ch <= 0 || ch == '\r' || ch == '\n' {
				return n, count, last
			}
			w := l.advanceIncluded(cursor, skip)
			if w == 0 {
				break
			}
			n += w
			count++
			last = rune(ch)
		}
		return n, count, last
	}
	if l.pos >= len(l.source) {
		return 0, 0, 0
	}
	start := l.pos
	n, count, last := lineContent(l.source[start:])
	if n == 0 {
		return 0, 0, 0
	}
	l.pos += n
	l.readLookahead()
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
func (l *Lexer) MarkEnd() {
	// Many scanners call this after every character. The order of the copies keeps the compiler from
	// reading l.point with one load of eight bytes. Advance has just written it as two halves, and a
	// load that needs both has to wait until they are in the cache.
	l.endPoint.Column = l.point.Column
	l.endPos = l.pos
	l.endPoint.Row = l.point.Row
	if l.rangeCursor != nil {
		l.endPos, l.endPoint = l.tokenEnd()
	}
	l.endMarked = true
}

// SetResultSymbol sets the token symbol to emit when Scan returns true.
func (l *Lexer) SetResultSymbol(sym Symbol) {
	l.resultSymbol = sym
	l.hasResult = true
}

// Column returns the number of code points since the start of the current
// line at the scanner cursor (0-based), matching C tree-sitter's
// ts_lexer__get_column.
func (l *Lexer) Column() uint32 {
	l.didGetColumn = true
	if !l.columnDataValid {
		l.computeColumnData()
	}
	return l.columnData
}

// GetColumn returns the current column (0-based) at the scanner cursor.
//
// Deprecated: use Column.
func (l *Lexer) GetColumn() uint32 {
	return l.Column()
}

// HasPreviousBytes reports whether the bytes immediately before the scanner
// cursor match text.
func (l *Lexer) HasPreviousBytes(text string) bool {
	if text == "" {
		return true
	}
	if l == nil {
		return false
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

// lookaheadEndByteAtCursor mirrors ts_lexer_finish for an external scanner.
// Tree-sitter records one byte beyond the current cursor, plus four bytes when
// the current lookahead is an invalid UTF-8 sequence.
func (l *Lexer) lookaheadEndByteAtCursor() uint32 {
	if l == nil {
		return 0
	}
	pos := l.pos
	if pos < 0 {
		pos = 0
	}
	frontier := uint64(pos) + 1
	if l.look < 0 {
		frontier += 4
	}
	if frontier > uint64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(frontier)
}

// computeColumnData recomputes columnData by walking the current line's
// bytes from its start up to the cursor, mirroring C's lazy recomputation
// in ts_lexer__get_column: back up to the line start, then count code
// points up to the goal byte.
func (l *Lexer) computeColumnData() {
	if cursor := l.rangeCursor; cursor != nil {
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
			l.readLookahead()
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

// lineContent returns the byte and rune counts and last rune of the valid
// UTF-8 prefix before CR, LF, NUL, an invalid UTF-8 byte, or EOF.
func lineContent(source []byte) (bytes, runes int, last rune) {
	for bytes < len(source) {
		b := source[bytes]
		if b == 0 || b == '\r' || b == '\n' {
			break
		}
		if b < utf8.RuneSelf {
			bytes++
			runes++
			last = rune(b)
			continue
		}
		r, size := utf8.DecodeRune(source[bytes:])
		if r == utf8.RuneError && size == 1 {
			break
		}
		bytes += size
		runes++
		last = r
	}
	return
}

// atRangeStart is C's is_at_included_range_start scanner callback.
func (l *Lexer) atRangeStart() bool {
	if cursor := l.rangeCursor; cursor != nil {
		return cursor.AtRangeStart(uint32(l.pos), l.point)
	}
	return l.pos == 0 && l.hasLook
}

func (l *Lexer) advanceIncluded(cursor RangeCursor, skip bool) int {
	r, width, nextPos, nextPt := cursor.AdvanceFrom(uint32(l.pos), l.point)
	if width == 0 {
		return 0
	}
	isBOM := l.pos == 0 && r == byteOrderMarkRune
	l.pos = int(nextPos)
	l.point = nextPt
	l.readLookahead()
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

func (l *Lexer) tokenEnd() (int, Point) {
	if cursor := l.rangeCursor; cursor != nil && l.hasLook {
		endPos, endPt := cursor.MarkEndFrom(uint32(l.pos), l.point)
		return int(endPos), endPt
	}
	return l.pos, l.point
}

func (l *Lexer) computeIncludedColumn(cursor RangeCursor) {
	goal := uint32(l.pos)
	lineStart := max(l.pos-int(l.point.Column), 0)
	atPos, atPt, eof := cursor.Seek(uint32(lineStart), Point{Row: l.point.Row, Column: 0})
	l.columnData, l.columnDataValid = 0, true
	for !eof && atPos < goal {
		curPos := atPos
		r, width, nextPos, nextPt, nextEOF := cursor.Advance()
		if width == 0 {
			break
		}
		atPos, atPt, eof = nextPos, nextPt, nextEOF
		if r == '\n' {
			l.columnData = 0
		} else if curPos != 0 || r != byteOrderMarkRune {
			l.columnData++
		}
	}
	l.pos = int(atPos)
	l.readLookahead()
	l.point = atPt
}
