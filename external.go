package gotreesitter

import "github.com/odvcencio/gotreesitter/internal/scanner"

// ExternalLexer is the scanner-facing lexer API used by external scanners.
// It mirrors the essential tree-sitter scanner API: lookahead, advance,
// mark_end, and result_symbol.
type ExternalLexer struct {
	raw scanner.Lexer
}

func init() {
	scanner.RegisterHost(
		func(source []byte, pos int, row, col uint32) any {
			l := &ExternalLexer{}
			l.raw.Reset(source, pos, row, col)
			return l
		},
		func(v any) *scanner.Lexer {
			el, ok := v.(*ExternalLexer)
			if !ok || el == nil {
				return nil
			}
			return &el.raw
		},
	)
}

// Lookahead returns the current rune or 0 at EOF.
func (l *ExternalLexer) Lookahead() rune { return l.raw.Lookahead() }

// EOF reports whether the cursor is at the end of the input, as C's
// lexer->eof(lexer) does. Lookahead returns 0 both at the end of the input and
// for a NUL byte inside it; EOF tells them apart. It records no read.
func (l *ExternalLexer) EOF() bool { return l.raw.EOF() }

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
func (l *ExternalLexer) Previous() rune {
	if l == nil {
		return 0
	}
	return l.raw.Previous()
}

// Advance consumes one rune. When skip is true, consumed bytes are excluded
// from the token span (scanner whitespace skipping behavior).
func (l *ExternalLexer) Advance(skip bool) { l.raw.Advance(skip) }

// AdvanceSpaces consumes consecutive ASCII spaces and returns the number of
// bytes consumed. It is equivalent to repeated Advance(skip) while Lookahead is
// a space, but avoids per-byte rune decoding in external scanners that skip
// indentation runs.
func (l *ExternalLexer) AdvanceSpaces(skip bool) int {
	if l == nil {
		return 0
	}
	return l.raw.AdvanceSpaces(skip)
}

// AdvanceUntilNewline consumes bytes up to, but not including, '\n' or EOF and
// returns the number of bytes consumed. For non-newline bytes, Advance updates
// Column by the UTF-8 width, which is equal to the byte count for the whole
// consumed span.
func (l *ExternalLexer) AdvanceUntilNewline(skip bool) int {
	if l == nil {
		return 0
	}
	return l.raw.AdvanceUntilNewline(skip)
}

// AdvanceLineContent consumes valid UTF-8 before CR, LF, NUL, an invalid
// UTF-8 byte, or EOF. It returns consumed bytes, rune count, and the last rune.
// Invalid bytes remain for the caller's existing scalar path.
func (l *ExternalLexer) AdvanceLineContent(skip bool) (int, int, rune) {
	if l == nil {
		return 0, 0, 0
	}
	return l.raw.AdvanceLineContent(skip)
}

// MarkEnd marks the current scanner position as the token end.
func (l *ExternalLexer) MarkEnd() { l.raw.MarkEnd() }

// SetResultSymbol sets the token symbol to emit when Scan returns true.
func (l *ExternalLexer) SetResultSymbol(sym Symbol) { l.raw.SetResultSymbol(scanner.Symbol(sym)) }

// Column returns the number of code points since the start of the current
// line at the scanner cursor (0-based), matching C tree-sitter's
// ts_lexer__get_column. This is a code-point count, not a byte offset:
// each multi-byte UTF-8 rune before the cursor on this line counts once. A
// leading byte order mark at the very start of the source does not count.
// Token StartPoint/EndPoint columns remain byte offsets; use those for byte
// positions and Column only for code-point-based scanner logic (for example,
// fixed-column layouts).
func (l *ExternalLexer) Column() uint32 { return l.raw.Column() }

// GetColumn returns the current column (0-based) at the scanner cursor.
//
// Deprecated: use Column.
func (l *ExternalLexer) GetColumn() uint32 { return l.raw.GetColumn() }

// HasPreviousBytes reports whether the bytes immediately before the scanner
// cursor match text. External scanners use this to guard context-sensitive
// content tokens when merged parser states expose them too broadly.
func (l *ExternalLexer) HasPreviousBytes(text string) bool {
	if text == "" {
		return true
	}
	if l == nil {
		return false
	}
	return l.raw.HasPreviousBytes(text)
}

// ExternalScannerState holds serialized state for an external scanner
// between incremental parse runs.
type ExternalScannerState struct {
	Data []byte
}

// RunExternalScanner invokes the language's external scanner if present.
// Returns true if the scanner produced a token, false otherwise.
func RunExternalScanner(lang *Language, payload any, lexer *ExternalLexer, validSymbols []bool) bool {
	if lang.ExternalScanner == nil {
		return false
	}
	return lang.ExternalScanner.Scan(payload, lexer, validSymbols)
}
