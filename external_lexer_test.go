package gotreesitter

import (
	"bytes"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified/certifiedtest"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

var ccoreEmittingSnapshots atomic.Int64

func tokenAfterResult(t *testing.T, l *ExternalLexer, sym Symbol) Token {
	t.Helper()
	l.SetResultSymbol(sym)
	tok, ok := l.token()
	if !ok {
		t.Fatal("token() returned !ok")
	}
	return tok
}

func TestExternalLexerDefaultEndWithoutMarkEnd(t *testing.T) {
	l := newExternalLexer([]byte("abc"), 0, 0, 0)
	l.Advance(false) // consume 'a'
	l.SetResultSymbol(1)

	tok, ok := l.token()
	if !ok {
		t.Fatal("token() returned !ok")
	}
	if got, want := tok.StartByte, uint32(0); got != want {
		t.Fatalf("StartByte=%d want=%d", got, want)
	}
	if got, want := tok.EndByte, uint32(1); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
}

func TestExternalLexerCarriesCurrentLookaheadFrontier(t *testing.T) {
	l := newExternalLexer([]byte{'a', 0xff}, 0, 0, 0)
	l.Advance(false)
	l.MarkEnd()
	l.SetResultSymbol(1)

	tok, ok := l.token()
	if !ok {
		t.Fatal("token() returned !ok")
	}
	if got, want := tokenLookaheadEndByte(tok), uint32(6); got != want {
		t.Fatalf("lookahead end = %d, want invalid UTF-8 frontier %d", got, want)
	}
}

func TestExternalLexerCarriesEOFLookaheadFrontier(t *testing.T) {
	l := newExternalLexer([]byte("a"), 0, 0, 0)
	l.Advance(false)
	l.SetResultSymbol(1)

	tok, ok := l.token()
	if !ok {
		t.Fatal("token() returned !ok")
	}
	if got, want := tokenLookaheadEndByte(tok), uint32(2); got != want {
		t.Fatalf("lookahead end = %d, want EOF frontier %d", got, want)
	}
}

func TestExternalLexerAdvanceSpacesSkip(t *testing.T) {
	l := newExternalLexer([]byte("   x"), 0, 2, 4)
	if got := l.AdvanceSpaces(true); got != 3 {
		t.Fatalf("AdvanceSpaces consumed %d, want 3", got)
	}
	if l.Lookahead() != 'x' {
		t.Fatalf("Lookahead after AdvanceSpaces = %q, want x", l.Lookahead())
	}
	tok := tokenAfterResult(t, l, 7)
	if tok.StartByte != 3 || tok.EndByte != 3 {
		t.Fatalf("token range = %d..%d, want 3..3", tok.StartByte, tok.EndByte)
	}
	if tok.StartPoint.Row != 2 || tok.StartPoint.Column != 7 {
		t.Fatalf("token start point = %d:%d, want 2:7", tok.StartPoint.Row, tok.StartPoint.Column)
	}
}

func TestExternalLexerAdvanceUntilNewlineSkip(t *testing.T) {
	l := newExternalLexer([]byte("abcπ\nx"), 0, 1, 2)
	if got := l.AdvanceUntilNewline(true); got != len("abcπ") {
		t.Fatalf("AdvanceUntilNewline consumed %d, want %d", got, len("abcπ"))
	}
	if l.Lookahead() != '\n' {
		t.Fatalf("Lookahead after AdvanceUntilNewline = %q, want newline", l.Lookahead())
	}
	tok := tokenAfterResult(t, l, 11)
	if tok.StartByte != uint32(len("abcπ")) || tok.EndByte != uint32(len("abcπ")) {
		t.Fatalf("token range = %d..%d, want %d..%d", tok.StartByte, tok.EndByte, len("abcπ"), len("abcπ"))
	}
	if tok.StartPoint.Row != 1 || tok.StartPoint.Column != uint32(2+len("abcπ")) {
		t.Fatalf("token start point = %d:%d, want 1:%d", tok.StartPoint.Row, tok.StartPoint.Column, 2+len("abcπ"))
	}
}

func TestExternalLexerAdvanceLineContentMatchesRunePath(t *testing.T) {
	for _, source := range []string{"abcé😀\r\nnext", "\xef\xbb\xbfαé\xfftail", "aé\x00b", "é😀", "\xff", ""} {
		for _, skip := range []bool{false, true} {
			span := newExternalLexer([]byte(source), 0, 0, 0)
			step := newExternalLexer([]byte(source), 0, 0, 0)
			for _, lexer := range []*ExternalLexer{span, step} {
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
	l := newExternalLexer([]byte("abc"), 0, 0, 0)
	l.Advance(false) // consume 'a'
	l.MarkEnd()      // end at 1
	l.Advance(false) // look ahead through 'b'
	l.SetResultSymbol(1)

	tok, ok := l.token()
	if !ok {
		t.Fatal("token() returned !ok")
	}
	if got, want := tok.StartByte, uint32(0); got != want {
		t.Fatalf("StartByte=%d want=%d", got, want)
	}
	if got, want := tok.EndByte, uint32(1); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
}

func TestExternalLexerMarkBeforeSkipZeroWidth(t *testing.T) {
	l := newExternalLexer([]byte(" abc"), 0, 0, 0)
	l.MarkEnd()     // mark at 0
	l.Advance(true) // skip leading space
	l.SetResultSymbol(1)

	tok, ok := l.token()
	if !ok {
		t.Fatal("token() returned !ok")
	}
	if got, want := tok.StartByte, uint32(0); got != want {
		t.Fatalf("StartByte=%d want=%d", got, want)
	}
	if got, want := tok.EndByte, uint32(0); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
}

func TestExternalLexerSkipOnlyWithoutMarkEndUsesCurrentCursor(t *testing.T) {
	l := newExternalLexer([]byte("\n    }"), 0, 0, 0)
	l.Advance(true)
	l.Advance(true)
	l.Advance(true)
	l.Advance(true)
	l.Advance(true)
	l.SetResultSymbol(1)

	tok, ok := l.token()
	if !ok {
		t.Fatal("token() returned !ok")
	}
	if got, want := tok.StartByte, uint32(5); got != want {
		t.Fatalf("StartByte=%d want=%d", got, want)
	}
	if got, want := tok.EndByte, uint32(5); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
	if got, want := tok.StartPoint, (Point{Row: 1, Column: 4}); got != want {
		t.Fatalf("StartPoint=%+v want=%+v", got, want)
	}
	if got, want := tok.EndPoint, (Point{Row: 1, Column: 4}); got != want {
		t.Fatalf("EndPoint=%+v want=%+v", got, want)
	}
}

// TestExternalLexerColumnCountsCodePointsButTokenPointStaysBytes pins the
// split contract: Column() counts code points since the start of the line,
// exactly like C's ts_lexer__get_column, while token StartPoint/EndPoint
// columns remain byte offsets (see commit c3701e452).
func TestExternalLexerColumnCountsCodePointsButTokenPointStaysBytes(t *testing.T) {
	l := newExternalLexer([]byte("x✗z"), 0, 0, 0)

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
	tok, ok := l.token()
	if !ok {
		t.Fatal("token() returned !ok")
	}
	if got, want := tok.EndByte, uint32(4); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
	// Token points stay byte-based: 'x' (1 byte) + '✗' (3 bytes) = 4.
	if got, want := tok.EndPoint.Column, uint32(4); got != want {
		t.Fatalf("EndPoint.Column=%d want=%d", got, want)
	}
}

// TestExternalLexerColumnMultibyteRuneBeforeCursor confirms a multibyte rune
// earlier on the same line counts as one code point, not its byte width.
func TestExternalLexerColumnMultibyteRuneBeforeCursor(t *testing.T) {
	l := newExternalLexer([]byte("é1234z"), 0, 0, 0)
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
	l := newExternalLexer(src, 0, 0, 0)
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
	l := newExternalLexer([]byte("é1\nz"), 0, 0, 0)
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
	l := newExternalLexer([]byte("héllo wörld\nnext"), 0, 0, 0)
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
	l := &ExternalLexer{}
	l.reset(src, pos, 0, uint32(pos)) // col is the byte offset of pos on line 0
	if got, want := l.Column(), uint32(utf8.RuneCountInString(prefix)); got != want {
		t.Fatalf("Column() after reset mid-line = %d, want %d code points", got, want)
	}
}

// TestExternalLexerColumnRepeatedCallsStayCorrect exercises a cobol-style
// loop that polls Column() many times per line without advancing, then
// advances a rune, and checks the cached value tracks correctly throughout.
func TestExternalLexerColumnRepeatedCallsStayCorrect(t *testing.T) {
	l := newExternalLexer([]byte("      é123456789012345678901234567890123456789012345678901234567890123456"), 0, 0, 0)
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
	l := &ExternalLexer{}
	l.reset([]byte("abc"), 0, 0, 0)
	l.Advance(false)
	l.MarkEnd()
	l.SetResultSymbol(7)

	l.reset([]byte("z"), 0, 0, 0)
	if l.hasResult {
		t.Fatal("expected reset lexer to clear prior result")
	}
	if l.endMarked {
		t.Fatal("expected reset lexer to clear end mark")
	}
	tok, ok := l.token()
	if ok {
		t.Fatalf("token() on reset lexer unexpectedly succeeded: %+v", tok)
	}
	l.Advance(false)
	l.SetResultSymbol(1)
	tok, ok = l.token()
	if !ok {
		t.Fatal("token() on reset lexer returned !ok")
	}
	if got, want := tok.EndByte, uint32(1); got != want {
		t.Fatalf("EndByte=%d want=%d", got, want)
	}
}

func TestExternalLexerPreviousAtStartOfSource(t *testing.T) {
	l := newExternalLexer([]byte("abc"), 0, 0, 0)
	if got := l.Previous(); got != 0 {
		t.Fatalf("Previous() at pos 0 = %q, want 0", got)
	}
}

func TestExternalLexerPreviousAtEndOfSource(t *testing.T) {
	src := []byte("abc")
	l := newExternalLexer(src, len(src), 0, uint32(len(src)))
	if got, want := l.Previous(), rune('c'); got != want {
		t.Fatalf("Previous() at pos len(source) = %q, want %q", got, want)
	}
}

func TestExternalLexerPreviousMultiByteRune(t *testing.T) {
	src := []byte("x✗z")
	// ✗ (U+2717) is 3 bytes; place pos right after it, before 'z'.
	pos := 1 + len("✗")
	l := newExternalLexer(src, pos, 0, uint32(pos))
	if got, want := l.Previous(), rune('✗'); got != want {
		t.Fatalf("Previous() after multi-byte rune = %q, want %q", got, want)
	}
}

func TestExternalLexerPreviousInvalidUTF8(t *testing.T) {
	// 0xFF is never valid as a UTF-8 continuation or lead byte.
	src := []byte{'a', 0xFF}
	l := newExternalLexer(src, len(src), 0, uint32(len(src)))
	if got, want := l.Previous(), rune(utf8.RuneError); got != want {
		t.Fatalf("Previous() after invalid UTF-8 byte = %q, want utf8.RuneError (%q)", got, want)
	}
	if got := l.Previous(); got == 0 {
		t.Fatalf("Previous() after invalid UTF-8 byte returned 0, doc promises utf8.RuneError not 0")
	}
}

func TestExternalLexerHasPreviousBytes(t *testing.T) {
	lexer := newExternalLexer([]byte("abc///doc"), 6, 0, 6)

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
}

// --- scanner mode: probes, delivery, wrappers, pass-through ---

// TestScanmodeProbes pins the three questions the public lexer cannot answer:
// a NUL byte is not the end of the input; an invalid UTF-8 byte is -1 for C where
// Lookahead returns U+FFFD (a literal U+FFFD stays 0xFFFD); the cursor is at an
// included range's start only at byte 0 of a non-empty parse over the whole input
// (C's lexer has no range start for an empty source: lexer.c:97, :356).
func TestScanmodeProbes(t *testing.T) {
	l := newExternalLexer([]byte("\x00\xffa"), 0, 0, 0)
	if l.Lookahead() != 0 || scanmode.AtEOF(l) {
		t.Fatal("a NUL byte must read as lookahead 0 and not as the end")
	}
	if !scanmode.AtRangeStart(l) {
		t.Fatal("byte 0 is the start of the range")
	}
	l.Advance(false)
	if scanmode.AtRangeStart(l) {
		t.Fatal("byte 1 is not the start of the range")
	}
	if l.Lookahead() != utf8.RuneError || scanmode.CLookahead(l) != -1 {
		t.Fatalf("invalid byte: Lookahead %U, CLookahead %d, want U+FFFD and -1", l.Lookahead(), scanmode.CLookahead(l))
	}
	l.Advance(false)
	l.Advance(false)
	if l.Lookahead() != 0 || !scanmode.AtEOF(l) {
		t.Fatal("past the last byte the lexer must be at the end")
	}
	if got := scanmode.CLookahead(newExternalLexer([]byte("\xef\xbf\xbd"), 0, 0, 0)); got != 0xFFFD {
		t.Fatalf("literal U+FFFD: CLookahead %d, want 65533", got)
	}
	empty := newExternalLexer(nil, 0, 0, 0)
	if scanmode.AtRangeStart(empty) || !scanmode.AtEOF(empty) {
		t.Fatal("an empty source is at its end and has no range start")
	}
}

func init() {
	scanmode.RegisterScanner(modeProbeScanner{}, (*modeProbe)(nil), func(v any) (any, []byte, bool) { return v, nil, true })
	scanmode.RegisterScanner(emittingScanner{}, nil, func(v any) (any, []byte, bool) {
		ccoreEmittingSnapshots.Add(1)
		s := v.(emittingScanner)
		return s, []byte{byte(s.sym), byte(s.sym >> 8)}, true
	}, func(a, b any) bool {
		return a.(emittingScanner) == b.(emittingScanner)
	})
	scanmode.RegisterScanner(lyingScanner{}, (*modeProbe)(nil), func(v any) (any, []byte, bool) { return v, nil, true })
	scanmode.RegisterScanner(recordingScanner{}, nil, func(v any) (any, []byte, bool) { return v, nil, true })
	scanmode.RegisterScanner(destroyPanicScanner{}, (*modeProbe)(nil), func(v any) (any, []byte, bool) { return v, nil, true })
	scanmode.RegisterScanner((*pointerScanner)(nil), nil, func(v any) (any, []byte, bool) { return v, nil, true })
}

// modeProbe is a scanner payload used by registration tests.
type modeProbe struct{}

// modeProbeScanner is a registered scanner whose payload is a *modeProbe.
type modeProbeScanner struct{ payload *modeProbe }

func (s modeProbeScanner) Create() any {
	if s.payload == nil {
		return (*modeProbe)(nil)
	}
	return s.payload
}
func (modeProbeScanner) Destroy(any)                           {}
func (modeProbeScanner) Scan(any, *ExternalLexer, []bool) bool { return false }
func (modeProbeScanner) Serialize(any, []byte) int             { return 0 }
func (modeProbeScanner) Deserialize(any, []byte)               {}

// scanThroughCore binds sc as the core does and runs one scan with the valid mask.
func scanThroughCore(t *testing.T, sc ExternalScanner, valid []bool) (*ccoreExtScanner, ccore.ExtScan, bool) {
	t.Helper()
	a, err := newCcoreExtScanner(sc)
	if err != nil {
		t.Fatalf("binding failed: %v", err)
	}
	var out ccore.ExtScan
	ok := a.scan([]byte("x"), 0, 0, 0, nil, valid, make([]byte, 16), &out)
	return a, out, ok
}

// identityOrderAdapter wraps inner in an order adapter with an identity mapping
// over one external whose result symbol is 5.
func identityOrderAdapter(inner ExternalScanner) *externalScannerOrderAdapter {
	return &externalScannerOrderAdapter{
		inner:                inner,
		targetToSource:       []int{0},
		sourceCount:          1,
		sourceSymbolToIndex:  map[Symbol]int{5: 0},
		sourceResultToTarget: map[Symbol]Symbol{5: 5},
	}
}

// forwardingWrapper embeds a scanner: it forwards the five scanner methods and
// hides everything else the wrapped value has.
type forwardingWrapper struct{ ExternalScanner }

// lyingScanner is registered with payload type *modeProbe but its Create returns
// a payload of another type holding the payload that should have been returned.
type lyingScanner struct{}

type opaquePayload struct {
	inner any
}

func (lyingScanner) Create() any                           { return &opaquePayload{inner: &modeProbe{}} }
func (lyingScanner) Destroy(any)                           {}
func (lyingScanner) Scan(any, *ExternalLexer, []bool) bool { return false }
func (lyingScanner) Serialize(any, []byte) int             { return 0 }
func (lyingScanner) Deserialize(any, []byte)               {}

// unregisteredScanner is not on the list.
type unregisteredScanner struct{ modeProbeScanner }

// TestBindingFailsForScannersAndPayloadsThatAreNotKnown: a nil scanner and a
// registered scanner whose payload is not the registered type fail binding with
// a named reason. Unregistered custom scanners bind and run directly.
func TestBindingFailsForScannersAndPayloadsThatAreNotKnown(t *testing.T) {
	probe := func() ExternalScanner { return modeProbeScanner{payload: &modeProbe{}} }
	cases := map[string]struct {
		sc   ExternalScanner
		want string
	}{
		"nil adapter inner":           {&externalScannerOrderAdapter{}, errScannerNil},
		"payload of another type":     {lyingScanner{}, errPayloadNotRegistered},
		"order(payload another type)": {identityOrderAdapter(lyingScanner{}), errPayloadNotRegistered},
	}
	for name, c := range cases {
		if _, err := newCcoreExtScanner(c.sc); err == nil || err.Error() != c.want {
			t.Errorf("%s: bind error %v, want %q", name, err, c.want)
		}
	}
	for name, sc := range map[string]ExternalScanner{
		"unregistered scanner":     unregisteredScanner{},
		"embedding wrapper":        forwardingWrapper{probe()},
		"order(embedding wrapper)": identityOrderAdapter(forwardingWrapper{probe()}),
		"embedding wrapper(order)": forwardingWrapper{identityOrderAdapter(probe())},
	} {
		a, err := newCcoreExtScanner(sc)
		if err != nil || a == nil {
			t.Errorf("%s: want custom scanner to bind, got parser=%v err=%v", name, a != nil, err)
			continue
		}
		var out ccore.ExtScan
		a.scan([]byte("x"), 0, 0, 0, nil, []bool{true}, make([]byte, 16), &out)
		a.close()
	}
	if _, err := ccoreConfig(&Language{ExternalScanner: unregisteredScanner{}}); err != nil {
		t.Errorf("ccoreConfig must accept a non-nil custom scanner: %v", err)
	}
	if _, err := ccoreConfig(&Language{ExternalScanner: &externalScannerOrderAdapter{}}); err == nil {
		t.Error("ccoreConfig must fail for an adapter with a nil inner scanner")
	}
}

// TestRunPathPanicsWithTheNamedReasonWhenTheChainIsNotKnown: even if a scanner got
// past the bind check, the core adapter does not run it: the first scan panics with
// the named reason.
func TestRunPathPanicsWithTheNamedReasonWhenTheChainIsNotKnown(t *testing.T) {
	a := &ccoreExtScanner{sc: lyingScanner{}, reg: scanmode.Registered{Payload: reflect.TypeOf((*modeProbe)(nil))}, layers: 0}
	defer func() {
		if r := recover(); r != errPayloadNotRegistered {
			t.Fatalf("recovered %v, want the named reason", r)
		}
	}()
	a.scan([]byte("x"), 0, 0, 0, nil, []bool{true}, make([]byte, 16), new(ccore.ExtScan))
	t.Fatal("scan returned")
}

// emittingScanner has no payload: it returns result symbol sym whatever the
// valid-symbol mask says, as a C scanner may.
type emittingScanner struct{ sym Symbol }

func (emittingScanner) Create() any               { return nil }
func (emittingScanner) Destroy(any)               {}
func (emittingScanner) Serialize(any, []byte) int { return 0 }
func (emittingScanner) Deserialize(any, []byte)   {}
func (s emittingScanner) Scan(_ any, l *ExternalLexer, _ []bool) bool {
	l.SetResultSymbol(s.sym)
	l.MarkEnd()
	return true
}

// mappedAdapter has two source externals (symbols 5 and 6) and one target
// external (symbol 9): source 5 maps to target 9; source 6 has no target and keeps
// only the identity entry that the adapter adds for unmatched externals.
func mappedAdapter(inner ExternalScanner) *externalScannerOrderAdapter {
	return &externalScannerOrderAdapter{
		inner:                inner,
		targetToSource:       []int{0},
		sourceCount:          2,
		sourceSymbolToIndex:  map[Symbol]int{5: 0, 6: 1},
		sourceResultToTarget: map[Symbol]Symbol{5: 9, 6: 6},
	}
}

// identityOverMapped wraps a mappedAdapter in a second layer that maps the first
// layer's target external (symbol 9) to itself.
func identityOverMapped(inner ExternalScanner) *externalScannerOrderAdapter {
	return &externalScannerOrderAdapter{
		inner:                inner,
		targetToSource:       []int{0},
		sourceCount:          1,
		sourceSymbolToIndex:  map[Symbol]int{9: 0},
		sourceResultToTarget: map[Symbol]Symbol{9: 9},
	}
}

// TestOrderAdapterPassThroughDependsOnlyOnTheCoreBeingTheCaller: a scanner returns
// a symbol while the validity mask is false or true. Direct Scan keeps a result
// only when its bit was true. The core keeps a mapped result whatever the bit and
// drops a source symbol with no target external; through one and two layers.
func TestOrderAdapterPassThroughDependsOnlyOnTheCoreBeingTheCaller(t *testing.T) {
	for _, layers := range []int{1, 2} {
		build := func(sym Symbol) ExternalScanner {
			var sc ExternalScanner = mappedAdapter(emittingScanner{sym: sym})
			if layers == 2 {
				sc = identityOverMapped(sc)
			}
			return sc
		}
		for _, bit := range []bool{false, true} {
			for _, sym := range []Symbol{5, 6} {
				sc := build(sym)
				got := sc.Scan(sc.Create(), newExternalLexer([]byte("x"), 0, 0, 0), []bool{bit})
				if want := sym == 5 && bit; got != want {
					t.Errorf("%d layers, symbol %d, bit %v: direct Scan accepted=%v, want %v", layers, sym, bit, got, want)
				}
			}
			a, out, ok := scanThroughCore(t, build(5), []bool{bit})
			if !ok || out.Token.Symbol != 9 {
				t.Errorf("%d layers, bit %v: the core lost a mapped result (ok=%v symbol %d, want 9)", layers, bit, ok, out.Token.Symbol)
			}
			a.close()
			a, _, ok = scanThroughCore(t, build(6), []bool{bit})
			if ok {
				t.Errorf("%d layers, bit %v: the core accepted a source symbol with no target mapping", layers, bit)
			}
			a.close()
		}
	}
}

// TestOrderAdapterDefaultPathKeepsTheValidityRule: for a payload the core never
// marked, the adapter accepts a result exactly when the symbol is mapped and its
// validity bit was true, for every combination.
func TestOrderAdapterDefaultPathKeepsTheValidityRule(t *testing.T) {
	for _, sym := range []Symbol{5, 6, 7} {
		for _, bit := range []bool{false, true} {
			sc := mappedAdapter(emittingScanner{sym: sym})
			_, exists := sc.sourceResultToTarget[sym]
			idx, known := sc.sourceSymbolToIndex[sym]
			want := exists && known && idx == 0 && bit
			got := sc.Scan(sc.Create(), newExternalLexer([]byte("x"), 0, 0, 0), []bool{bit})
			if got != want {
				t.Errorf("symbol %d, validity bit %v: accepted=%v, want %v", sym, bit, got, want)
			}
		}
	}
}

// recordingScanner counts lifecycle calls and keeps the bytes it was given.
type recordingScanner struct {
	nilPayload bool
	log        *[]string
	saved      *[]byte
}

func (s recordingScanner) Create() any {
	*s.log = append(*s.log, "create")
	return nil
}
func (s recordingScanner) Destroy(any) { *s.log = append(*s.log, "destroy") }
func (s recordingScanner) Serialize(_ any, buf []byte) int {
	*s.log = append(*s.log, "serialize")
	return copy(buf, []byte{1, 2, 3})
}
func (s recordingScanner) Deserialize(_ any, buf []byte) {
	*s.log = append(*s.log, "deserialize")
	*s.saved = append([]byte(nil), buf...)
}
func (recordingScanner) Scan(any, *ExternalLexer, []bool) bool { return false }

// TestWrappedLifecycleCallsReachTheInnerScannerOnce: Serialize, Deserialize and
// Destroy through three layers each reach the innermost scanner exactly once with
// the right bytes.
func TestWrappedLifecycleCallsReachTheInnerScannerOnce(t *testing.T) {
	var log []string
	var saved []byte
	sc := ExternalScanner(identityOrderAdapter(identityOrderAdapter(identityOrderAdapter(recordingScanner{log: &log, saved: &saved}))))
	p := sc.Create()
	sc.Deserialize(p, []byte{7, 8})
	buf := make([]byte, 8)
	n := sc.Serialize(p, buf)
	sc.Destroy(p)
	if !bytes.Equal(buf[:n], []byte{1, 2, 3}) || !bytes.Equal(saved, []byte{7, 8}) {
		t.Errorf("saved %v, restored %v", buf[:n], saved)
	}
	if want := []string{"create", "deserialize", "serialize", "destroy"}; !reflect.DeepEqual(log, want) {
		t.Errorf("inner calls %v, want %v", log, want)
	}
}

// TestRegisterScannerRejectsDuplicatesAndLateRegistrations: a registration never
// changes: registering a type twice panics and leaves the first registration, and
// so does registering after binding has started.
func TestRegisterScannerRejectsDuplicatesAndLateRegistrations(t *testing.T) {
	panics := func(f func()) (r any) {
		defer func() { r = recover() }()
		f()
		return nil
	}
	before, ok := scanmode.Lookup(modeProbeScanner{})
	if !ok {
		t.Fatal("the test scanner is not registered")
	}
	if r := panics(func() {
		scanmode.RegisterScanner(modeProbeScanner{}, nil, func(v any) (any, []byte, bool) { return v, nil, true })
	}); r == nil || !strings.Contains(r.(string), "twice") {
		t.Errorf("a duplicate registration: recovered %v, want the duplicate panic", r)
	}
	// Registered holds a function, so it is compared field by field; the
	// snapshot function is compared by its code pointer.
	if after, _ := scanmode.Lookup(modeProbeScanner{}); after.Payload != before.Payload ||
		reflect.ValueOf(after.Snapshot).Pointer() != reflect.ValueOf(before.Snapshot).Pointer() {
		t.Errorf("a rejected duplicate changed the registration: payload %v, was payload %v", after.Payload, before.Payload)
	}
	// Binding starts: from here no registration is accepted.
	if _, err := newCcoreExtScanner(modeProbeScanner{payload: &modeProbe{}}); err != nil {
		t.Fatal(err)
	}
	type lateScanner struct{ modeProbeScanner }
	if r := panics(func() {
		scanmode.RegisterScanner(lateScanner{}, nil, func(v any) (any, []byte, bool) { return v, nil, true })
	}); r == nil || !strings.Contains(r.(string), "after binding started") {
		t.Errorf("a late registration: recovered %v, want the late panic", r)
	}
	if _, ok := scanmode.Lookup(lateScanner{}); ok {
		t.Error("a registration after binding started took effect")
	}
}

// pointerScanner has pointer methods that do not dereference the receiver; Create
// counts its calls.
type pointerScanner struct{}

var pointerScannerCreates int

func (*pointerScanner) Create() any                           { pointerScannerCreates++; return nil }
func (*pointerScanner) Destroy(any)                           {}
func (*pointerScanner) Scan(any, *ExternalLexer, []bool) bool { return false }
func (*pointerScanner) Serialize(any, []byte) int             { return 0 }
func (*pointerScanner) Deserialize(any, []byte)               {}

// TestBindingRefusesANilScannerValueBeforeCreate: a nil interface, a typed nil
// scanner and an adapter without an inner scanner are refused with the named
// reason, directly and under adapters, without calling Create.
func TestBindingRefusesANilScannerValueBeforeCreate(t *testing.T) {
	var typedNil *pointerScanner
	var nilScanner ExternalScanner
	cases := map[string]ExternalScanner{
		"nil interface":              nilScanner,
		"typed nil":                  typedNil,
		"adapter(typed nil)":         identityOrderAdapter(typedNil),
		"adapter(adapter(typed))":    identityOrderAdapter(identityOrderAdapter(typedNil)),
		"adapter(nil interface)":     &externalScannerOrderAdapter{},
		"typed nil adapter":          (*externalScannerOrderAdapter)(nil),
		"adapter(typed nil adapter)": identityOrderAdapter((*externalScannerOrderAdapter)(nil)),
	}
	for name, sc := range cases {
		if _, err := newCcoreExtScanner(sc); err == nil || err.Error() != errScannerNil {
			t.Errorf("%s: bind error %v, want %q", name, err, errScannerNil)
		}
	}
	if pointerScannerCreates != 0 {
		t.Errorf("Create was called %d times on a nil scanner value", pointerScannerCreates)
	}
	// A non-nil value of the same registered type binds.
	if _, err := newCcoreExtScanner(&pointerScanner{}); err != nil {
		t.Errorf("a non-nil value of the registered type must bind: %v", err)
	}
}

// destroyPanicScanner panics in Scan, and in Destroy once armed.
type destroyPanicScanner struct {
	destroyed *int
	armed     *bool
}

func (destroyPanicScanner) Create() any { return &modeProbe{} }
func (s destroyPanicScanner) Destroy(any) {
	*s.destroyed++
	if *s.armed {
		panic("destroy failure")
	}
}
func (destroyPanicScanner) Scan(any, *ExternalLexer, []bool) bool { panic("scanner failure") }
func (destroyPanicScanner) Serialize(any, []byte) int             { return 0 }
func (destroyPanicScanner) Deserialize(any, []byte)               {}

// TestScanPanicThenDestroyPanicDestroysTheRuntimePayloadOnce: a scan panics, the
// panic handler releases the payload, Destroy publishes it and panics; the parser's
// own deferred release must not destroy the payload a second time.
func TestScanPanicThenDestroyPanicDestroysTheRuntimePayloadOnce(t *testing.T) {
	for _, layers := range []int{0, 2} {
		destroyed, armed := new(int), new(bool)
		var sc ExternalScanner = destroyPanicScanner{destroyed: destroyed, armed: armed}
		for i := 0; i < layers; i++ {
			sc = identityOrderAdapter(sc)
		}
		a, err := newCcoreExtScanner(sc)
		if err != nil {
			t.Fatal(err)
		}
		*destroyed, *armed = 0, true // the bind probe has been destroyed; count the runtime payload
		var got any
		func() {
			defer func() { got = recover() }()
			a.scan([]byte("x"), 0, 0, 0, nil, []bool{true}, make([]byte, 16), new(ccore.ExtScan))
		}()
		if got != "destroy failure" {
			t.Fatalf("%d layers: recovered %v, want the destruction failure", layers, got)
		}
		func() { // the parser's deferred release
			defer func() { _ = recover() }()
			a.close()
		}()
		if *destroyed != 1 {
			t.Errorf("%d layers: Destroy was attempted %d times for one payload, want 1", layers, *destroyed)
		}
	}
}

// A reader belongs to the table binding from which it was created; caller
// mutation of the language must not rewrite an already-bound field map.
func TestCcoreNodeReaderFieldMapSnapshot(t *testing.T) {
	lang := loadBlobForDecode(t, "json")
	src := []byte(`{"a":1}`)
	coreRead := func(l *Language) (*ccore.Tree, ccore.NodeReader) {
		t.Helper()
		cfg, err := ccoreConfig(l)
		if err != nil {
			t.Fatal(err)
		}
		p, err := ccore.NewParser(cfg)
		if err != nil {
			t.Fatal(err)
		}
		tree, stop := p.Parse(src)
		if tree == nil || stop != "" {
			t.Fatalf("core parse %q", stop)
		}
		return tree, ccore.NewNodeReader(tree.Reader(), cfg.Nodes)
	}
	coreFields := func(tree *ccore.Tree, r ccore.NodeReader) []uint16 {
		var out []uint16
		var visit func(ccore.Node)
		visit = func(n ccore.Node) {
			for i := uint32(0); i < r.ChildCount(n); i++ {
				c, ok := r.Child(n, i)
				if !ok {
					t.Fatal("core child")
				}
				if c.Field != 0 {
					out = append(out, c.Field)
				}
				visit(c)
			}
		}
		visit(r.RootNode(tree.Root()))
		return out
	}
	legacyFields := func(l *Language) []string {
		p := NewParser(l)
		tree, err := p.Parse(src)
		if tree == nil || err != nil {
			t.Fatalf("legacy %v", err)
		}
		defer tree.Release()
		var out []string
		var visit func(*Node)
		visit = func(n *Node) {
			for i := 0; i < n.ChildCount(); i++ {
				if f := n.FieldNameForChild(i, l); f != "" {
					out = append(out, f)
				}
				visit(n.Child(i))
			}
		}
		visit(tree.RootNode())
		return out
	}
	tree, reader := coreRead(lang)
	defer tree.Release()
	if got := coreFields(tree, reader); !reflect.DeepEqual(got, []uint16{1, 2}) {
		t.Fatalf("initial core fields: %v", got)
	}
	if got := legacyFields(lang); !reflect.DeepEqual(got, []string{"key", "value"}) {
		t.Fatalf("initial legacy fields: %v", got)
	}
	if len(lang.FieldMapSlices) < 2 || lang.FieldMapSlices[1][1] == 0 {
		t.Fatal("unexpected JSON field table")
	}
	lang.FieldMapSlices[1] = [2]uint16{}
	if got := coreFields(tree, reader); !reflect.DeepEqual(got, []uint16{1, 2}) {
		t.Fatalf("existing reader changed: %v", got)
	}
	if got := legacyFields(lang); !reflect.DeepEqual(got, []string{"key", "value"}) {
		t.Fatalf("warmed legacy changed: %v", got)
	}
	changed := loadBlobForDecode(t, "json")
	changed.FieldMapSlices[1] = [2]uint16{}
	newTree, newReader := coreRead(changed)
	defer newTree.Release()
	if got := coreFields(newTree, newReader); len(got) != 0 {
		t.Fatalf("new core binding ignored change: %v", got)
	}
	if got := legacyFields(changed); len(got) != 0 {
		t.Fatalf("new legacy binding ignored change: %v", got)
	}
}

// A reader must not race with later mutation of the language field table.
func TestCcoreFieldReaderConcurrentLanguageMutation(t *testing.T) {
	lang := loadBlobForDecode(t, "json")
	cfg, err := ccoreConfig(lang)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ccore.NewParser(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tree, stop := p.Parse([]byte(`{"a":1}`))
	if tree == nil || stop != "" {
		t.Fatalf("parse: %q", stop)
	}
	defer tree.Release()
	reader := ccore.NewNodeReader(tree.Reader(), cfg.Nodes)
	var parent ccore.Node
	var childIndex uint32
	found := false
	var visit func(ccore.Node)
	visit = func(n ccore.Node) {
		for i := uint32(0); i < reader.ChildCount(n) && !found; i++ {
			child, ok := reader.Child(n, i)
			if !ok {
				t.Fatal("missing child")
			}
			if child.Field != 0 {
				parent, childIndex, found = n, i, true
				return
			}
			visit(child)
		}
	}
	visit(reader.RootNode(tree.Root()))
	if !found || len(lang.FieldMapSlices) < 2 {
		t.Fatal("missing JSON field")
	}
	original := lang.FieldMapSlices[1]
	initial, ok := reader.Child(parent, childIndex)
	if !ok || initial.Field == 0 {
		t.Fatal("missing initial field")
	}
	start, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		<-start
		for i := 0; i < 20000; i++ {
			lang.FieldMapSlices[1] = [2]uint16{}
			lang.FieldMapSlices[1] = original
		}
	}()
	close(start)
	changes := 0
	for i := 0; i < 20000; i++ {
		child, ok := reader.Child(parent, childIndex)
		if !ok || child.Field != initial.Field {
			changes++
		}
	}
	<-done
	if changes != 0 {
		t.Fatalf("field changed during language mutation in %d reads", changes)
	}
}

func TestCcoreScannerAdapterSnapshot(t *testing.T) {
	original := &externalScannerOrderAdapter{
		inner: emittingScanner{sym: 1}, targetToSource: []int{0}, sourceCount: 1,
		sourceSymbolToIndex: map[Symbol]int{1: 0}, sourceResultToTarget: map[Symbol]Symbol{1: 2},
	}
	private, typ, key, reason := ccoreScannerSnapshot(original)
	if reason != "" {
		t.Fatal(reason)
	}
	saved := append([]byte(nil), key...)
	dup := private.(*externalScannerOrderAdapter)
	original.targetToSource[0] = -1
	original.sourceSymbolToIndex[1] = 5
	original.sourceResultToTarget[1] = 7
	if dup.targetToSource[0] != 0 || dup.sourceSymbolToIndex[1] != 0 || dup.sourceResultToTarget[1] != 2 || !bytes.Equal(key, saved) {
		t.Fatal("adapter snapshot shares memory")
	}
	_, nextType, nextKey, reason := ccoreScannerSnapshot(original)
	if reason != "" || typ != nextType || bytes.Equal(key, nextKey) {
		t.Fatal("adapter change was not identified")
	}
}

func TestCcoreScannerEmptyAdapterBinding(t *testing.T) {
	lang := loadBlobForDecode(t, "json")
	adapter := &externalScannerOrderAdapter{inner: emittingScanner{sym: 1}, targetToSource: []int{}}
	lang.ExternalScanner = adapter
	defer certifiedtest.Install(ccoreModeFresh|ccoreModeRecover|ccoreModeScan, nil, nil)()
	p := NewParser(lang)
	admission, reason, ok := p.ccoreAdmitQuiet()
	if !ok {
		t.Fatalf("admission declined: %s", ccoreDeclineNames[reason])
	}
	first := admission.st
	snapshots := ccoreEmittingSnapshots.Load()
	for i := 0; i < 3; i++ {
		next, _, ok := p.ccoreAdmitQuiet()
		if !ok || next.st != first {
			t.Fatal("unchanged scanner rebuilt its binding")
		}
	}
	if got := ccoreEmittingSnapshots.Load(); got != snapshots {
		t.Fatalf("unchanged scanner created %d more snapshots", got-snapshots)
	}
	if got := first.scanner.(*externalScannerOrderAdapter).targetToSource; got == nil {
		t.Fatal("snapshot lost the non-nil empty adapter slice")
	}
	adapter.targetToSource = append(adapter.targetToSource, 0)
	changed, _, ok := p.ccoreAdmitQuiet()
	if !ok || changed.st == first {
		t.Fatal("changed scanner reused its binding")
	}
	adapter.inner = emittingScanner{sym: 2}
	changedAgain, _, ok := p.ccoreAdmitQuiet()
	if !ok || changedAgain.st == changed.st {
		t.Fatal("changed scanner receiver reused its binding")
	}
}

func TestExternalLexerColumnReplaysCompleteRune(t *testing.T) {
	for _, source := range []string{"x\u00e9y", "x\u2028y", "x\U0001f40dy", "x\ufffdy"} {
		width := len(source) - 2
		for offset := 2; offset < 1+width; offset++ {
			lexer := newExternalLexer([]byte(source), offset, 0, uint32(offset))
			if got := lexer.Column(); got != 2 {
				t.Fatalf("source %q byte %d: column=%d, want 2", source, offset, got)
			}
			if lexer.pos != 1+width || lexer.point.Column != uint32(1+width) || lexer.Lookahead() != 'y' ||
				lexer.startPos != offset || lexer.startPoint.Column != uint32(offset) {
				t.Fatalf("source %q byte %d: changed token start or incorrect cursor: %+v", source, offset, lexer)
			}
		}
	}
	lexer := newExternalLexer([]byte{'x', 0xff, 0x80, 'y'}, 2, 0, 2)
	if got := lexer.Column(); got != 2 || lexer.pos != 2 {
		t.Fatalf("invalid byte must not be treated as part of a valid rune: column=%d pos=%d", got, lexer.pos)
	}
}

type nonComparableSliceScanner struct {
	sym  Symbol
	tags []string
}

func (nonComparableSliceScanner) Create() any               { return nil }
func (nonComparableSliceScanner) Destroy(any)               {}
func (nonComparableSliceScanner) Serialize(any, []byte) int { return 0 }
func (nonComparableSliceScanner) Deserialize(any, []byte)   {}
func (s nonComparableSliceScanner) Scan(_ any, l *ExternalLexer, valid []bool) bool {
	if len(valid) > 0 && valid[0] && l.Lookahead() == 'x' {
		l.Advance(false)
		l.MarkEnd()
		l.SetResultSymbol(s.sym)
		return true
	}
	return false
}

// embeddedInterfaceScanner mimics wrappers like struct{ ExternalScanner } whose
// static reflect.Type.Comparable() is true even when the embedded interface
// holds an uncomparable concrete scanner.
type embeddedInterfaceScanner struct {
	ExternalScanner
}

type arrayInterfaceScanner struct {
	ExternalScanner
	extra [1]any
}

func TestCcoreCustomScannerEqualAndTablesMuPanicSafety(t *testing.T) {
	innerA := nonComparableSliceScanner{sym: 1, tags: []string{"a"}}
	innerB := nonComparableSliceScanner{sym: 1, tags: []string{"a"}}
	innerC := nonComparableSliceScanner{sym: 1, tags: []string{"b"}}

	wrapA := embeddedInterfaceScanner{ExternalScanner: innerA}
	wrapB := embeddedInterfaceScanner{ExternalScanner: innerB}
	wrapC := embeddedInterfaceScanner{ExternalScanner: innerC}
	if !reflect.TypeOf(wrapA).Comparable() {
		t.Fatal("test precondition: embeddedInterfaceScanner must have Comparable() == true")
	}
	if !ccoreCustomScannerEqual(wrapA, wrapB, reflect.TypeOf(wrapA)) {
		t.Fatal("equal embedded uncomparable scanners reported unequal")
	}
	if ccoreCustomScannerEqual(wrapA, wrapC, reflect.TypeOf(wrapA)) {
		t.Fatal("different embedded uncomparable scanners reported equal")
	}

	arrA := arrayInterfaceScanner{ExternalScanner: innerA, extra: [1]any{map[string]int{"k": 1}}}
	arrB := arrayInterfaceScanner{ExternalScanner: innerB, extra: [1]any{map[string]int{"k": 1}}}
	if !ccoreCustomScannerEqual(arrA, arrB, reflect.TypeOf(arrA)) {
		t.Fatal("equal array-of-interface scanners reported unequal")
	}

	ptrA := &nonComparableSliceScanner{sym: 1, tags: []string{"a"}}
	if !ccoreCustomScannerEqual(ptrA, ptrA, reflect.TypeOf(ptrA)) {
		t.Fatal("identical pointer scanners reported unequal")
	}

	lang := &Language{
		Name:               "embedded_noncomparable_scanner_test",
		SymbolCount:        3,
		TokenCount:         2,
		StateCount:         4,
		InitialState:       1,
		ExternalTokenCount: 1,
		ExternalSymbols:    []Symbol{1},
		ExternalLexStates:  [][]bool{{false}, {true}},
		ExternalScanner:    wrapA,
		SymbolNames:        []string{"end", "x", "root"},
		SymbolMetadata: []SymbolMetadata{
			{Name: "end"},
			{Name: "x", Visible: true, Named: true},
			{Name: "root", Visible: true, Named: true},
		},
		ParseActions: []ParseActionEntry{
			{},
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 2, ChildCount: 1}}},
			{Actions: []ParseAction{{Type: ParseActionAccept}}},
		},
		ParseTable: [][]uint16{
			{0, 0, 0},
			{0, 1, 3},
			{2, 0, 0},
			{3, 0, 0},
		},
		LexModes: []LexMode{
			{},
			{ExternalLexState: 1},
			{ExternalLexState: 1},
			{ExternalLexState: 1},
		},
		LexStates: []LexState{{Default: -1, EOF: -1}},
	}
	p := NewParser(lang)
	first, _, ok := p.ccoreAdmitQuiet()
	if !ok || first.st == nil {
		t.Fatal("first ccoreAdmitQuiet failed for embedded uncomparable scanner")
	}
	second, _, ok := p.ccoreAdmitQuiet()
	if !ok || second.st != first.st {
		t.Fatal("second ccoreAdmitQuiet did not reuse cached binding for embedded uncomparable scanner")
	}

	// Verify a panic while holding ccoreTablesMu releases the mutex via defer
	// and never deadlocks subsequent bindings.
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_ = ccoreLanguageTablesFor(nil)
	}()
	if !panicked {
		t.Fatal("expected ccoreLanguageTablesFor(nil) to panic")
	}
	third, _, ok := p.ccoreAdmitQuiet()
	if !ok || third.st != first.st {
		t.Fatal("ccoreAdmitQuiet failed after recovered panic inside ccoreTablesMu")
	}
}

type noopMatchScanner struct {
	sym Symbol
}

func (noopMatchScanner) Create() any               { return nil }
func (noopMatchScanner) Destroy(any)               {}
func (noopMatchScanner) Serialize(any, []byte) int { return 0 }
func (noopMatchScanner) Deserialize(any, []byte)   {}
func (s noopMatchScanner) Scan(_ any, l *ExternalLexer, valid []bool) bool {
	if len(valid) > 0 && valid[0] && l.Lookahead() == 'x' {
		l.Advance(false)
		l.MarkEnd()
		l.SetResultSymbol(s.sym)
		return true
	}
	return false
}

// TestCcoreExtScannerClearsLexerSourceOnCloseAndPanic verifies that
// ccoreExtScanner clears its embedded ExternalLexer (dropping any reference to
// the document backing array and included-range cursor) after every scan,
// close, and panic path.
func TestCcoreExtScannerClearsLexerSourceOnCloseAndPanic(t *testing.T) {
	a, err := newCcoreExtScanner(noopMatchScanner{sym: 1})
	if err != nil {
		t.Fatal(err)
	}
	doc := []byte("x")
	var out ccore.ExtScan
	if !a.scan(doc, 0, 0, 0, nil, []bool{true}, make([]byte, 16), &out) {
		t.Fatal("expected noopMatchScanner to match 'x'")
	}
	if a.el.source != nil || a.el.rangeCursor != nil || !reflect.ValueOf(a.rangeCursor).IsZero() {
		t.Fatalf("after scan: el.source=%v el.rangeCursor=%v rangeCursorZero=%v, want all zero",
			a.el.source != nil, a.el.rangeCursor != nil, reflect.ValueOf(a.rangeCursor).IsZero())
	}

	// Simulate an unreleased source directly in a.el and verify close() clears it
	// even when !a.live.
	a.close()
	a.el.reset(doc, 0, 0, 0)
	a.close()
	if a.el.source != nil || a.el.rangeCursor != nil || !reflect.ValueOf(a.rangeCursor).IsZero() {
		t.Fatalf("after close(!live): el.source=%v el.rangeCursor=%v, want cleared",
			a.el.source != nil, a.el.rangeCursor != nil)
	}

	// Verify panic in Scan + panic in Destroy still clears a.el before unwinding.
	destroyed, armed := new(int), new(bool)
	panicHook, err := newCcoreExtScanner(destroyPanicScanner{destroyed: destroyed, armed: armed})
	if err != nil {
		t.Fatal(err)
	}
	*destroyed, *armed = 0, true
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		panicHook.scan(doc, 0, 0, 0, nil, []bool{true}, make([]byte, 16), &out)
	}()
	if recovered != "destroy failure" {
		t.Fatalf("recovered %v, want %q", recovered, "destroy failure")
	}
	if panicHook.el.source != nil || panicHook.el.rangeCursor != nil || !reflect.ValueOf(panicHook.rangeCursor).IsZero() {
		t.Fatalf("after panic: el.source=%v el.rangeCursor=%v, want cleared",
			panicHook.el.source != nil, panicHook.el.rangeCursor != nil)
	}
}
