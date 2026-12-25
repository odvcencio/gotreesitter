package scanner

import (
	"bytes"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"
	"unicode/utf8"
)

func resultAfterSymbol(t *testing.T, l *Lexer, sym Symbol) ScanResult {
	t.Helper()
	l.SetResultSymbol(sym)
	res, ok := l.Result()
	if !ok {
		t.Fatal("Result() returned !ok")
	}
	return res
}

func TestExternalLexerDefaultEndWithoutMarkEnd(t *testing.T) {
	l := NewLexer([]byte("abc"), 0, 0, 0)
	l.Advance(false) // consume 'a'
	l.SetResultSymbol(1)

	res, ok := l.Result()
	if !ok {
		t.Fatal("Result() returned !ok")
	}
	if got, want := res.StartByte, uint32(0); got != want {
		t.Fatalf("StartByte=%d want=%d", got, want)
	}
	if got, want := res.EndByte, uint32(1); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
}

func TestExternalLexerCarriesCurrentLookaheadFrontier(t *testing.T) {
	l := NewLexer([]byte{'a', 0xff}, 0, 0, 0)
	l.Advance(false)
	l.MarkEnd()
	l.SetResultSymbol(1)

	res, ok := l.Result()
	if !ok {
		t.Fatal("Result() returned !ok")
	}
	if got, want := res.LookaheadEndByte, uint32(6); got != want {
		t.Fatalf("lookahead end = %d, want invalid UTF-8 frontier %d", got, want)
	}
}

func TestExternalLexerCarriesEOFLookaheadFrontier(t *testing.T) {
	l := NewLexer([]byte("a"), 0, 0, 0)
	l.Advance(false)
	l.SetResultSymbol(1)

	res, ok := l.Result()
	if !ok {
		t.Fatal("Result() returned !ok")
	}
	if got, want := res.LookaheadEndByte, uint32(2); got != want {
		t.Fatalf("lookahead end = %d, want EOF frontier %d", got, want)
	}
}

func TestExternalLexerAdvanceSpacesSkip(t *testing.T) {
	l := NewLexer([]byte("   x"), 0, 2, 4)
	if got := l.AdvanceSpaces(true); got != 3 {
		t.Fatalf("AdvanceSpaces consumed %d, want 3", got)
	}
	if l.Lookahead() != 'x' {
		t.Fatalf("Lookahead after AdvanceSpaces = %q, want x", l.Lookahead())
	}
	res := resultAfterSymbol(t, l, 7)
	if res.StartByte != 3 || res.EndByte != 3 {
		t.Fatalf("token range = %d..%d, want 3..3", res.StartByte, res.EndByte)
	}
	if res.StartPoint.Row != 2 || res.StartPoint.Column != 7 {
		t.Fatalf("token start point = %d:%d, want 2:7", res.StartPoint.Row, res.StartPoint.Column)
	}
}

func TestExternalLexerAdvanceUntilNewlineSkip(t *testing.T) {
	l := NewLexer([]byte("abcπ\nx"), 0, 1, 2)
	if got := l.AdvanceUntilNewline(true); got != len("abcπ") {
		t.Fatalf("AdvanceUntilNewline consumed %d, want %d", got, len("abcπ"))
	}
	if l.Lookahead() != '\n' {
		t.Fatalf("Lookahead after AdvanceUntilNewline = %q, want newline", l.Lookahead())
	}
	res := resultAfterSymbol(t, l, 11)
	if res.StartByte != uint32(len("abcπ")) || res.EndByte != uint32(len("abcπ")) {
		t.Fatalf("token range = %d..%d, want %d..%d", res.StartByte, res.EndByte, len("abcπ"), len("abcπ"))
	}
	if res.StartPoint.Row != 1 || res.StartPoint.Column != uint32(2+len("abcπ")) {
		t.Fatalf("token start point = %d:%d, want 1:%d", res.StartPoint.Row, res.StartPoint.Column, 2+len("abcπ"))
	}
}

func TestExternalLexerAdvanceLineContentMatchesRunePath(t *testing.T) {
	for _, source := range []string{"abcé😀\r\nnext", "\xef\xbb\xbfαé\xfftail", "aé\x00b", "é😀", "\xff", ""} {
		for _, skip := range []bool{false, true} {
			span := NewLexer([]byte(source), 0, 0, 0)
			step := NewLexer([]byte(source), 0, 0, 0)
			for _, lexer := range []*Lexer{span, step} {
				lexer.Column()
				lexer.MarkEnd()
			}

			n, count, last := span.AdvanceLineContent(skip)
			var wantBytes, wantCount int
			var wantLast rune
			for {
				ch := step.Lookahead()
				if ch == 0 || ch == '\r' || ch == '\n' {
					break
				}
				_, width := utf8.DecodeRune(step.source[step.pos:])
				if ch == utf8.RuneError && width == 1 {
					break
				}
				wantBytes += width
				wantCount++
				wantLast = ch
				step.Advance(skip)
			}

			if n != wantBytes || count != wantCount || last != wantLast {
				t.Fatalf("source %q skip=%t: span (%d, %d, %U), rune path (%d, %d, %U)",
					source, skip, n, count, last, wantBytes, wantCount, wantLast)
			}
			if !reflect.DeepEqual(span, step) {
				t.Fatalf("source %q skip=%t: lexer state differs from the rune path", source, skip)
			}
		}
	}
}

func TestExternalLexerMarkEndFreezesSpan(t *testing.T) {
	l := NewLexer([]byte("abc"), 0, 0, 0)
	l.Advance(false) // consume 'a'
	l.MarkEnd()      // end at 1
	l.Advance(false) // look ahead through 'b'
	l.SetResultSymbol(1)

	res, ok := l.Result()
	if !ok {
		t.Fatal("Result() returned !ok")
	}
	if got, want := res.StartByte, uint32(0); got != want {
		t.Fatalf("StartByte=%d want=%d", got, want)
	}
	if got, want := res.EndByte, uint32(1); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
}

func TestExternalLexerMarkBeforeSkipZeroWidth(t *testing.T) {
	l := NewLexer([]byte(" abc"), 0, 0, 0)
	l.MarkEnd()     // mark at 0
	l.Advance(true) // skip leading space
	l.SetResultSymbol(1)

	res, ok := l.Result()
	if !ok {
		t.Fatal("Result() returned !ok")
	}
	if got, want := res.StartByte, uint32(0); got != want {
		t.Fatalf("StartByte=%d want=%d", got, want)
	}
	if got, want := res.EndByte, uint32(0); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
}

func TestExternalLexerSkipOnlyWithoutMarkEndUsesCurrentCursor(t *testing.T) {
	l := NewLexer([]byte("\n    }"), 0, 0, 0)
	l.Advance(true)
	l.Advance(true)
	l.Advance(true)
	l.Advance(true)
	l.Advance(true)
	l.SetResultSymbol(1)

	res, ok := l.Result()
	if !ok {
		t.Fatal("Result() returned !ok")
	}
	if got, want := res.StartByte, uint32(5); got != want {
		t.Fatalf("StartByte=%d want=%d", got, want)
	}
	if got, want := res.EndByte, uint32(5); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
	if got, want := res.StartPoint, (Point{Row: 1, Column: 4}); got != want {
		t.Fatalf("StartPoint=%+v want=%+v", got, want)
	}
	if got, want := res.EndPoint, (Point{Row: 1, Column: 4}); got != want {
		t.Fatalf("EndPoint=%+v want=%+v", got, want)
	}
}

// TestExternalLexerColumnCountsCodePointsButTokenPointStaysBytes pins the
// split contract: Column() counts code points since the start of the line,
// exactly like C's ts_lexer__get_column, while token StartPoint/EndPoint
// columns remain byte offsets.
func TestExternalLexerColumnCountsCodePointsButTokenPointStaysBytes(t *testing.T) {
	l := NewLexer([]byte("x✗z"), 0, 0, 0)

	l.Advance(false) // x
	if got, want := l.Column(), uint32(1); got != want {
		t.Fatalf("column after x = %d want %d", got, want)
	}

	l.Advance(false) // ✗ (3 bytes, 1 code point)
	if got, want := l.Column(), uint32(2); got != want {
		t.Fatalf("column after utf8 rune = %d want %d", got, want)
	}

	l.MarkEnd()
	l.SetResultSymbol(1)
	res, ok := l.Result()
	if !ok {
		t.Fatal("Result() returned !ok")
	}
	if got, want := res.EndByte, uint32(4); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
	// Token points stay byte-based: 'x' (1 byte) + '✗' (3 bytes) = 4.
	if got, want := res.EndPoint.Column, uint32(4); got != want {
		t.Fatalf("EndPoint.Column=%d want=%d", got, want)
	}
	if !res.DependsOnColumn {
		t.Fatal("DependsOnColumn = false, want true")
	}
}

// TestExternalLexerColumnMultibyteRuneBeforeCursor confirms a multibyte rune
// earlier on the same line counts as one code point, not its byte width.
func TestExternalLexerColumnMultibyteRuneBeforeCursor(t *testing.T) {
	l := NewLexer([]byte("é1234z"), 0, 0, 0)
	l.Advance(false) // é (2 bytes)
	l.Advance(false) // 1
	l.Advance(false) // 2
	l.Advance(false) // 3
	l.Advance(false) // 4
	if got, want := l.Column(), uint32(5); got != want {
		t.Fatalf("Column() = %d, want %d (5 code points before z)", got, want)
	}
}

// TestExternalLexerColumnSkipsLeadingBOM confirms a byte order mark at byte
// 0 does not count toward Column(), matching C's is_bom check.
func TestExternalLexerColumnSkipsLeadingBOM(t *testing.T) {
	src := append([]byte{0xEF, 0xBB, 0xBF}, []byte("ab")...)
	l := NewLexer(src, 0, 0, 0)
	l.Advance(false) // BOM, does not count
	if got, want := l.Column(), uint32(0); got != want {
		t.Fatalf("Column() after BOM = %d, want %d", got, want)
	}
	l.Advance(false) // a
	if got, want := l.Column(), uint32(1); got != want {
		t.Fatalf("Column() after BOM+a = %d, want %d", got, want)
	}
	l.Advance(false) // b
	if got, want := l.Column(), uint32(2); got != want {
		t.Fatalf("Column() after BOM+ab = %d, want %d", got, want)
	}
}

// TestExternalLexerColumnResetsOnNewline confirms Column() drops back to 0
// on the character immediately after a newline.
func TestExternalLexerColumnResetsOnNewline(t *testing.T) {
	l := NewLexer([]byte("é1\nz"), 0, 0, 0)
	l.Advance(false) // é
	l.Advance(false) // 1
	if got, want := l.Column(), uint32(2); got != want {
		t.Fatalf("Column() before newline = %d, want %d", got, want)
	}
	l.Advance(false) // \n
	if got, want := l.Column(), uint32(0); got != want {
		t.Fatalf("Column() right after newline = %d, want %d", got, want)
	}
	l.Advance(false) // z
	if got, want := l.Column(), uint32(1); got != want {
		t.Fatalf("Column() after z on new line = %d, want %d", got, want)
	}
}

// TestExternalLexerColumnAdvanceUntilNewlineOverMultibyte confirms the bulk
// AdvanceUntilNewline helper keeps Column() consistent with per-rune Advance
// when the skipped run contains multibyte code points.
func TestExternalLexerColumnAdvanceUntilNewlineOverMultibyte(t *testing.T) {
	l := NewLexer([]byte("héllo wörld\nnext"), 0, 0, 0)
	if got := l.Column(); got != 0 {
		t.Fatalf("Column() at start = %d, want 0", got)
	}
	n := l.AdvanceUntilNewline(false)
	wantBytes := len("héllo wörld")
	if n != wantBytes {
		t.Fatalf("AdvanceUntilNewline consumed %d bytes, want %d", n, wantBytes)
	}
	wantCols := uint32(utf8.RuneCountInString("héllo wörld"))
	if got := l.Column(); got != wantCols {
		t.Fatalf("Column() after AdvanceUntilNewline = %d, want %d code points", got, wantCols)
	}
}

// TestExternalLexerColumnLazyRecomputeAfterResetWithMultibytePrefix pins the
// lazy-recompute path: a reset lands mid-line (col > 0, byte-based) with
// multibyte runes before pos, and Column() must count code points of that
// prefix, not raw bytes.
func TestExternalLexerColumnLazyRecomputeAfterResetWithMultibytePrefix(t *testing.T) {
	src := []byte("日本語abc")
	prefix := "日本語ab" // 3 multibyte runes (3 bytes each) + 2 ASCII bytes
	pos := len(prefix)
	l := &Lexer{}
	l.Reset(src, pos, 0, uint32(pos)) // col is the byte offset of pos on line 0
	if got, want := l.Column(), uint32(utf8.RuneCountInString(prefix)); got != want {
		t.Fatalf("Column() after reset mid-line = %d, want %d code points", got, want)
	}
}

// TestExternalLexerColumnRepeatedCallsStayCorrect exercises a cobol-style
// loop that polls Column() many times per line without advancing, then
// advances a rune, and checks the cached value tracks correctly throughout.
func TestExternalLexerColumnRepeatedCallsStayCorrect(t *testing.T) {
	l := NewLexer([]byte("      é123456789012345678901234567890123456789012345678901234567890123456"), 0, 0, 0)
	for i := 0; i < 6; i++ {
		l.Advance(false)
		for j := 0; j < 5; j++ {
			if got, want := l.Column(), uint32(i+1); got != want {
				t.Fatalf("iteration %d.%d: Column() = %d, want %d", i, j, got, want)
			}
		}
	}
	l.Advance(false) // é (multibyte, one code point)
	for j := 0; j < 5; j++ {
		if got, want := l.Column(), uint32(7); got != want {
			t.Fatalf("after é iteration %d: Column() = %d, want %d", j, got, want)
		}
	}
}

func TestExternalLexerResetClearsScannerState(t *testing.T) {
	l := &Lexer{}
	l.Reset([]byte("abc"), 0, 0, 0)
	l.Advance(false)
	l.MarkEnd()
	l.SetResultSymbol(7)

	l.Reset([]byte("z"), 0, 0, 0)
	if l.hasResult {
		t.Fatal("expected reset lexer to clear prior result")
	}
	if l.endMarked {
		t.Fatal("expected reset lexer to clear end mark")
	}
	res, ok := l.Result()
	if ok {
		t.Fatalf("Result() on reset lexer unexpectedly succeeded: %+v", res)
	}
	l.Advance(false)
	l.SetResultSymbol(1)
	res, ok = l.Result()
	if !ok {
		t.Fatal("Result() on reset lexer returned !ok")
	}
	if got, want := res.EndByte, uint32(1); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
}

func TestExternalLexerPreviousAtStartOfSource(t *testing.T) {
	l := NewLexer([]byte("abc"), 0, 0, 0)
	if got := l.Previous(); got != 0 {
		t.Fatalf("Previous() at pos 0 = %q, want 0", got)
	}
}

func TestExternalLexerPreviousAtEndOfSource(t *testing.T) {
	src := []byte("abc")
	l := NewLexer(src, len(src), 0, uint32(len(src)))
	if got, want := l.Previous(), rune('c'); got != want {
		t.Fatalf("Previous() at pos len(source) = %q, want %q", got, want)
	}
}

func TestExternalLexerPreviousMultiByteRune(t *testing.T) {
	src := []byte("x✗z")
	// ✗ (U+2717) is 3 bytes; place pos right after it, before 'z'.
	pos := 1 + len("✗")
	l := NewLexer(src, pos, 0, uint32(pos))
	if got, want := l.Previous(), rune('✗'); got != want {
		t.Fatalf("Previous() after multi-byte rune = %q, want %q", got, want)
	}
}

func TestExternalLexerPreviousInvalidUTF8(t *testing.T) {
	// 0xFF is never valid as a UTF-8 continuation or lead byte.
	src := []byte{'a', 0xFF}
	l := NewLexer(src, len(src), 0, uint32(len(src)))
	if got, want := l.Previous(), rune(utf8.RuneError); got != want {
		t.Fatalf("Previous() after invalid UTF-8 byte = %q, want utf8.RuneError (%q)", got, want)
	}
	if got := l.Previous(); got == 0 {
		t.Fatalf("Previous() after invalid UTF-8 byte returned 0, doc promises utf8.RuneError not 0")
	}
}

func TestExternalLexerHasPreviousBytes(t *testing.T) {
	lexer := NewLexer([]byte("abc///doc"), 6, 0, 6)

	cases := []struct {
		name string
		text string
		want bool
	}{
		{name: "empty", text: "", want: true},
		{name: "exact preceding bytes", text: "///", want: true},
		{name: "longer suffix", text: "bc///", want: true},
		{name: "wrong bytes", text: "//!", want: false},
		{name: "past start", text: "zabc///", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lexer.HasPreviousBytes(tc.text); got != tc.want {
				t.Fatalf("HasPreviousBytes(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
	var nilLexer *Lexer
	if !nilLexer.HasPreviousBytes("") {
		t.Fatal("nil (*Lexer).HasPreviousBytes(\"\") = false, want true")
	}
	if nilLexer.HasPreviousBytes("a") {
		t.Fatal("nil (*Lexer).HasPreviousBytes(\"a\") = true, want false")
	}
}

func TestExternalLexerColumnReplaysCompleteRune(t *testing.T) {
	for _, source := range []string{"x\u00e9y", "x\u2028y", "x\U0001f40dy", "x\ufffdy"} {
		width := len(source) - 2
		for offset := 2; offset < 1+width; offset++ {
			lexer := NewLexer([]byte(source), offset, 0, uint32(offset))
			if got := lexer.Column(); got != 2 {
				t.Fatalf("source %q byte %d: column=%d, want 2", source, offset, got)
			}
			if lexer.pos != 1+width || lexer.point.Column != uint32(1+width) || lexer.Lookahead() != 'y' ||
				lexer.startPos != offset || lexer.startPoint.Column != uint32(offset) {
				t.Fatalf("source %q byte %d: changed token start or incorrect cursor: %+v", source, offset, lexer)
			}
		}
	}
	lexer := NewLexer([]byte{'x', 0xff, 0x80, 'y'}, 2, 0, 2)
	if got := lexer.Column(); got != 2 || lexer.pos != 2 {
		t.Fatalf("invalid byte must not be treated as part of a valid rune: column=%d pos=%d", got, lexer.pos)
	}
}

func TestLexerSnapshotAndProbesAreSideEffectFree(t *testing.T) {
	l := NewLexer([]byte("\x00\xffa"), 0, 0, 0)
	if l.Lookahead() != 0 || l.AtEOF() {
		t.Fatal("NUL byte must read as lookahead 0 and not EOF")
	}
	if !l.AtRangeStart() {
		t.Fatal("byte 0 of non-empty source must be at range start")
	}
	snap := l.Snapshot()
	if snap.Pos != 0 || snap.DidGetColumn || snap.HasResult || snap.LookaheadEndByte != 1 || snap.HasRangeCursor {
		t.Fatalf("unexpected initial snapshot: %+v", snap)
	}
	l.Advance(false)
	if l.AtRangeStart() {
		t.Fatal("byte 1 must not be at range start")
	}
	if l.Lookahead() != utf8.RuneError || l.CLookahead() != -1 {
		t.Fatalf("invalid UTF-8: Lookahead=%U CLookahead=%d, want U+FFFD and -1", l.Lookahead(), l.CLookahead())
	}
	snap = l.Snapshot()
	if snap.Pos != 1 || snap.DidGetColumn || snap.LookaheadEndByte != 6 {
		t.Fatalf("unexpected invalid-UTF8 snapshot: %+v", snap)
	}
	l.ClearSource()
	if snap := l.Snapshot(); snap.Source != nil || snap.HasRangeCursor || snap.Pos != 0 {
		t.Fatalf("ClearSource left residual state: %+v", snap)
	}
}

// testRange is a minimal included-range span for testing RangeCursor behavior
// without importing internal/ccore.
type testRange struct {
	startByte, endByte uint32
	startPt, endPt     Point
}

type fakeRangeCursor struct {
	src    []byte
	ranges []testRange
	pos    uint32
	pt     Point
	index  int
}

func newFakeRangeCursor(src []byte, ranges []testRange) *fakeRangeCursor {
	c := &fakeRangeCursor{src: src, ranges: ranges}
	c.seekTo(ranges[0].startByte, ranges[0].startPt)
	return c
}

func (c *fakeRangeCursor) seekTo(pos uint32, pt Point) {
	idx := 0
	for idx < len(c.ranges) && c.ranges[idx].endByte <= pos {
		idx++
	}
	c.index = idx
	if idx == len(c.ranges) {
		last := c.ranges[idx-1]
		c.pos, c.pt = last.endByte, last.endPt
		return
	}
	if r := c.ranges[idx]; pos <= r.startByte {
		c.pos, c.pt = r.startByte, r.startPt
		return
	}
	c.pos, c.pt = pos, pt
}

func (c *fakeRangeCursor) eof() bool {
	return c.index >= len(c.ranges) || int(c.pos) >= len(c.src)
}

func (c *fakeRangeCursor) AtSelectedEnd(bytePos uint32) bool {
	return bytePos >= c.ranges[len(c.ranges)-1].endByte
}

func (c *fakeRangeCursor) AtRangeStart(pos uint32, pt Point) bool {
	tmp := *c
	tmp.seekTo(pos, pt)
	return !tmp.eof() && tmp.pos == tmp.ranges[tmp.index].startByte
}

func (c *fakeRangeCursor) MarkEndFrom(pos uint32, pt Point) (uint32, Point) {
	tmp := *c
	tmp.seekTo(pos, pt)
	if !tmp.eof() && tmp.index > 0 && tmp.pos == tmp.ranges[tmp.index].startByte {
		prev := tmp.ranges[tmp.index-1]
		return prev.endByte, prev.endPt
	}
	return tmp.pos, tmp.pt
}

func (c *fakeRangeCursor) step() (rune, uint32) {
	if c.eof() {
		return 0, 0
	}
	r, width := utf8.DecodeRune(c.src[c.pos:])
	if r == utf8.RuneError && width == 1 {
		r = -1
	}
	c.pos += uint32(width)
	if r == '\n' {
		c.pt.Row++
		c.pt.Column = 0
	} else {
		c.pt.Column += uint32(width)
	}
	if c.pos >= c.ranges[c.index].endByte {
		c.index++
		if c.index < len(c.ranges) {
			c.pos = c.ranges[c.index].startByte
			c.pt = c.ranges[c.index].startPt
		}
	}
	return r, uint32(width)
}

func (c *fakeRangeCursor) AdvanceFrom(pos uint32, pt Point) (rune, uint32, uint32, Point) {
	c.seekTo(pos, pt)
	r, width := c.step()
	if width == 0 {
		return 0, 0, pos, pt
	}
	return r, width, c.pos, c.pt
}

func (c *fakeRangeCursor) Seek(pos uint32, pt Point) (uint32, Point, bool) {
	c.seekTo(pos, pt)
	return c.pos, c.pt, c.eof()
}

func (c *fakeRangeCursor) Advance() (rune, uint32, uint32, Point, bool) {
	r, width := c.step()
	return r, width, c.pos, c.pt, c.eof()
}

func TestLexerRangeCursorNavigationAndValueCopyRestore(t *testing.T) {
	// Source: BOM + "ab" [range 0: 0..5] + "SKIP" [gap 5..9] + "cd" [range 1: 9..11]
	src := append([]byte{0xEF, 0xBB, 0xBF}, []byte("abSKIPcd")...)
	ranges := []testRange{
		{startByte: 0, endByte: 5, startPt: Point{0, 0}, endPt: Point{0, 5}},
		{startByte: 9, endByte: 11, startPt: Point{0, 9}, endPt: Point{0, 11}},
	}
	cur := newFakeRangeCursor(src, ranges)
	l := &Lexer{}
	l.ResetIncluded(src, 0, 0, 0, cur)

	// ResetIncluded skipped the leading BOM at byte 0.
	if l.Lookahead() != 'a' || l.Column() != 0 {
		t.Fatalf("after ResetIncluded BOM skip: lookahead=%q col=%d, want 'a' and 0", l.Lookahead(), l.Column())
	}
	if !l.Snapshot().HasRangeCursor {
		t.Fatal("Snapshot().HasRangeCursor = false, want true")
	}

	// Save value copy before advancing across the range gap.
	saved := *l
	l.Advance(false) // 'a'
	l.Advance(false) // 'b' -> jumps across gap to byte 9 ('c')
	if l.Lookahead() != 'c' || !l.AtRangeStart() {
		t.Fatalf("at second range start: lookahead=%q atRangeStart=%v, want 'c' and true", l.Lookahead(), l.AtRangeStart())
	}
	// MarkEnd at start of range 1 must record end of range 0 (byte 5).
	l.MarkEnd()
	l.SetResultSymbol(42)
	res, ok := l.Result()
	if !ok || res.StartByte != 3 || res.EndByte != 5 {
		t.Fatalf("Result across range gap = %+v (ok=%v), want 3..5", res, ok)
	}

	// Restore value copy and advance again: cursor must independently relocate to 'a'.
	*l = saved
	if l.Lookahead() != 'a' {
		t.Fatalf("after value-copy restore: lookahead=%q, want 'a'", l.Lookahead())
	}
	l.Advance(false)
	if l.Lookahead() != 'b' {
		t.Fatalf("after restored advance: lookahead=%q, want 'b'", l.Lookahead())
	}
}

func TestLexerEmptyAndNoFinalNewlineTerminate(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		inputs := [][]byte{
			nil,
			{},
			[]byte("a"),
			[]byte("no trailing newline"),
			[]byte("   "),
			[]byte("\x00\xff"),
			append([]byte{0xEF, 0xBB, 0xBF}, []byte("é")...),
		}
		for _, src := range inputs {
			for _, skip := range []bool{false, true} {
				l := NewLexer(src, 0, 0, 0)
				_ = l.Snapshot()
				_ = l.Column()
				_ = l.AdvanceSpaces(skip)
				_, _, _ = l.AdvanceLineContent(skip)
				_ = l.AdvanceUntilNewline(skip)
				for !l.EOF() {
					l.Advance(skip)
				}
				l.Advance(skip) // extra advance at EOF must be a no-op
				l.MarkEnd()
				l.SetResultSymbol(1)
				_, _ = l.Result()
				l.ClearSource()
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("lexer operations did not terminate within 5 seconds")
	}
}

// zeroWidthRangeCursor is a RangeCursor that reports non-EOF (so the lexer
// loops under test are entered) but returns width 0 from AdvanceFrom once its
// progress budget is exhausted. progress is the number of successful
// one-byte advances before zero-width returns; 0 means always zero-width.
// It is only used with ASCII sources, so one byte is one rune.
type zeroWidthRangeCursor struct {
	src      []byte
	progress int
	calls    int
}

func (c *zeroWidthRangeCursor) AtSelectedEnd(uint32) bool { return false }
func (c *zeroWidthRangeCursor) AtRangeStart(uint32, Point) bool {
	return false
}
func (c *zeroWidthRangeCursor) MarkEndFrom(pos uint32, pt Point) (uint32, Point) {
	return pos, pt
}
func (c *zeroWidthRangeCursor) AdvanceFrom(pos uint32, pt Point) (rune, uint32, uint32, Point) {
	if c.calls < c.progress && int(pos) < len(c.src) {
		c.calls++
		return rune(c.src[pos]), 1, pos + 1, Point{Row: pt.Row, Column: pt.Column + 1}
	}
	return 0, 0, pos, pt
}
func (c *zeroWidthRangeCursor) Seek(pos uint32, pt Point) (uint32, Point, bool) {
	return pos, pt, false
}
func (c *zeroWidthRangeCursor) Advance() (rune, uint32, uint32, Point, bool) {
	return 0, 0, 0, Point{}, false
}

func runZeroWidthOp(t *testing.T, name string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not terminate within 5 seconds on a zero-width RangeCursor", name)
	}
}

func TestLexerAdvanceSpacesZeroWidthRangeCursorTerminates(t *testing.T) {
	for _, tc := range []struct {
		name     string
		progress int
		wantN    int
		wantPos  int
	}{
		{name: "always zero width", progress: 0, wantN: 0, wantPos: 0},
		{name: "zero width after one space", progress: 1, wantN: 1, wantPos: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte("   x")
			cursor := &zeroWidthRangeCursor{src: src, progress: tc.progress}
			l := &Lexer{}
			l.ResetIncluded(src, 0, 0, 0, cursor)
			if l.AtEOF() {
				t.Fatal("zero-width cursor must report non-EOF at a space for this test")
			}
			var got int
			runZeroWidthOp(t, "AdvanceSpaces", func() { got = l.AdvanceSpaces(true) })
			if got != tc.wantN {
				t.Fatalf("AdvanceSpaces = %d, want %d", got, tc.wantN)
			}
			if l.pos != tc.wantPos {
				t.Fatalf("pos after AdvanceSpaces = %d, want %d", l.pos, tc.wantPos)
			}
		})
	}
}

func TestLexerAdvanceUntilNewlineZeroWidthRangeCursorTerminates(t *testing.T) {
	for _, tc := range []struct {
		name     string
		progress int
		wantN    int
		wantPos  int
	}{
		{name: "always zero width", progress: 0, wantN: 0, wantPos: 0},
		{name: "zero width after one byte", progress: 1, wantN: 1, wantPos: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte("abc\nx")
			cursor := &zeroWidthRangeCursor{src: src, progress: tc.progress}
			l := &Lexer{}
			l.ResetIncluded(src, 0, 0, 0, cursor)
			if l.AtEOF() {
				t.Fatal("zero-width cursor must report non-EOF before newline for this test")
			}
			var got int
			runZeroWidthOp(t, "AdvanceUntilNewline", func() { got = l.AdvanceUntilNewline(true) })
			if got != tc.wantN {
				t.Fatalf("AdvanceUntilNewline = %d, want %d", got, tc.wantN)
			}
			if l.pos != tc.wantPos {
				t.Fatalf("pos after AdvanceUntilNewline = %d, want %d", l.pos, tc.wantPos)
			}
		})
	}
}

func TestLexerAdvanceLineContentZeroWidthRangeCursorTerminates(t *testing.T) {
	for _, tc := range []struct {
		name      string
		progress  int
		wantN     int
		wantCount int
		wantLast  rune
		wantPos   int
	}{
		{name: "always zero width", progress: 0, wantN: 0, wantCount: 0, wantLast: 0, wantPos: 0},
		{name: "zero width after one rune", progress: 1, wantN: 1, wantCount: 1, wantLast: 'a', wantPos: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte("abc\r\n")
			cursor := &zeroWidthRangeCursor{src: src, progress: tc.progress}
			l := &Lexer{}
			l.ResetIncluded(src, 0, 0, 0, cursor)
			if l.AtEOF() {
				t.Fatal("zero-width cursor must report non-EOF at line content for this test")
			}
			var n, count int
			var last rune
			runZeroWidthOp(t, "AdvanceLineContent", func() { n, count, last = l.AdvanceLineContent(true) })
			if n != tc.wantN || count != tc.wantCount || last != tc.wantLast {
				t.Fatalf("AdvanceLineContent = (%d, %d, %q), want (%d, %d, %q)",
					n, count, last, tc.wantN, tc.wantCount, tc.wantLast)
			}
			if l.pos != tc.wantPos {
				t.Fatalf("pos after AdvanceLineContent = %d, want %d", l.pos, tc.wantPos)
			}
		})
	}
}

// The lexer keeps the character at its position, as C does. After every operation, what it
// says about that character must be what the source and the included ranges say.
func TestLexerKeepsTheCharacterAtItsPosition(t *testing.T) {
	pieces := []string{"a", "b", " ", "  ", "\n", "\r\n", "\t", "é", "€", "😀", "\x00", "\xff", "\xe2\x82", "\xef\xbb\xbf"}
	rng := rand.New(rand.NewPCG(1, 2))
	seen := map[string]int{}
	for round := range 4000 {
		var src []byte
		var starts []uint32 // where characters begin
		for range rng.IntN(12) {
			starts = append(starts, uint32(len(src)))
			src = append(src, pieces[rng.IntN(len(pieces))]...)
		}
		pointAt := func(pos uint32) (p Point) {
			for _, b := range src[:pos] {
				if p.Column++; b == '\n' {
					p.Row, p.Column = p.Row+1, 0
				}
			}
			return p
		}
		start := uint32(0)
		if len(starts) > 0 {
			start = starts[rng.IntN(len(starts))]
		}
		var ranges []testRange
		if len(starts) > 3 && round%2 == 1 {
			a, b := starts[1], starts[2]
			c := starts[len(starts)-1]
			ranges = []testRange{{0, a, Point{}, pointAt(a)}, {b, c, pointAt(b), pointAt(c)}}
			start = []uint32{0, b, c}[rng.IntN(3)] // c: at the end of the last range
		}
		l := &Lexer{}
		resetAt := func(pos uint32, p Point) {
			if ranges == nil {
				l.Reset(src, int(pos), p.Row, p.Column)
				return
			}
			l.ResetIncluded(src, int(pos), p.Row, p.Column, newFakeRangeCursor(src, ranges))
		}
		reset := func(pos uint32) { resetAt(pos, pointAt(pos)) }
		reset(start)
		var done []string
		for step := range 14 {
			if step > 0 {
				skip := rng.IntN(2) == 0
				op := []string{"Advance", "Advance", "AdvanceSpaces", "AdvanceUntilNewline", "AdvanceLineContent", "MarkEnd", "Column", "Reset", "Reset inside a character", "ClearSource"}[rng.IntN(10)]
				switch op {
				case "Advance":
					l.Advance(skip)
				case "AdvanceSpaces":
					l.AdvanceSpaces(skip)
				case "AdvanceUntilNewline":
					l.AdvanceUntilNewline(skip)
				case "AdvanceLineContent":
					l.AdvanceLineContent(skip)
				case "MarkEnd":
					l.MarkEnd()
				case "Column":
					l.Column()
				case "Reset":
					reset(start)
				case "Reset inside a character": // Column then moves to the character's end
					if len(src) > 0 {
						pos := uint32(rng.IntN(len(src)))
						resetAt(pos, Point{Column: pos})
						l.Column()
					}
				case "ClearSource":
					l.ClearSource()
					if got := l.Lookahead(); got != 0 || !l.EOF() || !l.AtEOF() || l.CLookahead() != 0 {
						t.Fatalf("a cleared lexer has the character %U, at the end: %t", got, l.EOF())
					}
					reset(start)
				}
				done = append(done, op)
				seen[op]++
			}
			pos := l.Snapshot().Pos
			end := pos >= len(src) || ranges != nil && uint32(pos) >= ranges[len(ranges)-1].endByte
			var want, wantC rune
			frontier := uint32(pos) + 1
			if !end {
				r, size := utf8.DecodeRune(src[pos:])
				want, wantC = r, r
				if r == utf8.RuneError && size == 1 {
					wantC, frontier = -1, frontier+4
				}
				seen["character"]++
			}
			if l.Lookahead() != want || l.CLookahead() != wantC || l.EOF() != end || l.AtEOF() != end || l.LookaheadEndByte() != frontier {
				t.Fatalf("source %q, ranges %v, start %d, after %q at byte %d: character %U (C: %d), at the end %t, read to %d; want %U (C: %d), %t, %d",
					src, ranges, start, done, pos, l.Lookahead(), l.CLookahead(), l.EOF(), l.LookaheadEndByte(), want, wantC, end, frontier)
			}
		}
	}
	for _, op := range []string{"Advance", "AdvanceSpaces", "AdvanceUntilNewline", "AdvanceLineContent", "Column", "Reset", "Reset inside a character", "ClearSource", "character"} {
		if seen[op] < 1000 {
			t.Errorf("%s ran %d times: too few to say anything", op, seen[op])
		}
	}
}

// TestAdvanceUntilIsAdvanceForEachCharacter compares the whole state of two lexers: one consumes a run
// with AdvanceUntil, the other one character after the other.
func TestAdvanceUntilIsAdvanceForEachCharacter(t *testing.T) {
	pieces := []string{"a", "b", " ", "\n", "\n\n", "\r\n", "é", "€", "😀", "ļ", "\x00", "<", "-", "\xff", "\xe2\x82", "\xef\xbb\xbf"}
	notASCII := make([]byte, 0, 128)
	for b := utf8.RuneSelf; b < 256; b++ {
		notASCII = append(notASCII, byte(b))
	}
	stops := []*ByteSet{NewByteSet(""), NewByteSet("<\x00"), NewByteSet("-"), NewByteSet("\n"), NewByteSet("<\x00" + string(notASCII))}
	rng := rand.New(rand.NewPCG(3, 4))
	runs, columns, marks := 0, 0, 0
	for range 20000 {
		var src []byte
		for range rng.IntN(12) {
			src = append(src, pieces[rng.IntN(len(pieces))]...)
		}
		l := NewLexer(src, 0, 0, 0)
		for range rng.IntN(4) { // begin inside the text, with and without a known column
			switch rng.IntN(4) {
			case 0:
				l.Column()
			case 1:
				l.MarkEnd()
			default:
				l.Advance(rng.IntN(2) == 0)
			}
		}
		stop := stops[rng.IntN(len(stops))]
		want := *l
		for want.hasLook && !stop[src[want.pos]] {
			want.Advance(false)
		}
		before := *l
		if got := l.AdvanceUntil(stop); got != (want.pos != before.pos) || !reflect.DeepEqual(*l, want) {
			t.Fatalf("source %q from byte %d: AdvanceUntil reports %t and leaves\n%+v, want\n%+v", src, before.pos, got, *l, want)
		}
		if want.pos > before.pos {
			runs++
			if before.columnDataValid {
				columns++
			}
			if before.endMarked {
				marks++
			}
		}

		if len(src) > 0 {
			ranged := &Lexer{}
			ranged.ResetIncluded(src, 0, 0, 0, newFakeRangeCursor(src, []testRange{{0, uint32(len(src)), Point{}, Point{Column: uint32(len(src))}}}))
			if pos := ranged.pos; ranged.AdvanceUntil(stop) || ranged.pos != pos {
				t.Fatalf("source %q: AdvanceUntil consumed something in included ranges", src)
			}
		}
	}
	if runs < 5000 || columns < 500 || marks < 500 {
		t.Errorf("%d runs, %d with a known column, %d after a mark: too few to say anything", runs, columns, marks)
	}
}

// BenchmarkLexerPerCharacter times what scanners do for every character of blanks, comments and
// strings. "skip" and "mark" also copy the position. If the copy waits for the stores of Advance, they
// take about twice as long as "advance".
func BenchmarkLexerPerCharacter(b *testing.B) {
	src := bytes.Repeat([]byte("x"), 4096)
	for _, c := range []struct {
		name string
		step func(l *Lexer)
	}{
		{"advance", func(l *Lexer) { l.Advance(false) }},
		{"skip", func(l *Lexer) { l.Advance(true) }},
		{"mark", func(l *Lexer) { l.Advance(false); l.MarkEnd() }},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(src)))
			for i := 0; i < b.N; i++ {
				l := NewLexer(src, 0, 0, 0)
				for !l.EOF() {
					c.step(l)
				}
			}
		})
	}
}
