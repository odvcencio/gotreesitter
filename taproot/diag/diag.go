// Package diag provides a generic structured diagnostic type and a
// source-quoting renderer. It is generalised from Selena's diagnostics.go:
// the caller supplies the Code (e.g. "SEL0001" or "ELIO0003") rather than
// having the package own a code namespace.
package diag

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Severity classifies the gravity of a diagnostic message.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityInfo    Severity = "info"
)

// Diagnostic is a structured compiler/parser message anchored to a source
// position. Line and Col are 1-based; zero values mean "no position".
type Diagnostic struct {
	Code     string   // caller-assigned code, e.g. "SEL0001" or "ELIO0003"
	Severity Severity // defaults to SeverityError when zero
	Line     int      // 1-based source line (0 = unknown)
	Col      int      // 1-based byte column (0 = unknown); Render clamps the caret to the line
	Message  string
	Hint     string // optional; rendered only when non-empty
}

// Render formats d as a human-readable string, quoting the offending source
// line with a caret under the column position.
//
// Example output:
//
//	ELIO0003 error: 1:9 unexpected ';'
//	  let x = ;
//	          ^
//	  hint: provide an expression
func Render(src []byte, d Diagnostic) string {
	sev := d.Severity
	if sev == "" {
		sev = SeverityError
	}

	var b strings.Builder

	// Header line: code + severity + position + message.
	if d.Line > 0 {
		fmt.Fprintf(&b, "%s %s: %d:%d %s\n", d.Code, sev, d.Line, d.Col, d.Message)
	} else {
		fmt.Fprintf(&b, "%s %s: %s\n", d.Code, sev, d.Message)
	}

	// Source-line quote with caret.
	if d.Line > 0 {
		lineText := extractLine(src, d.Line)
		if lineText != "" {
			fmt.Fprintf(&b, "  %s\n", lineText)
			fmt.Fprintf(&b, "  %s^\n", caretPadding(lineText, d.Col))
		}
	}

	// Hint line.
	if d.Hint != "" {
		fmt.Fprintf(&b, "  hint: %s\n", d.Hint)
	}

	return b.String()
}

// caretPadding returns the padding that places a caret under the byte
// column col (1-based) in lineText. col is clamped to [1, len(lineText)+1]
// (the header keeps the original position; only the caret is clamped), and
// a column inside a UTF-8 sequence is moved to the start of that sequence.
// Tabs are preserved, ordinary runes take one cell, combining marks zero,
// and common wide CJK/emoji ranges two cells (a documented approximation:
// terminal grapheme rendering can vary). Each malformed byte takes one cell.
// The work and padding are bounded by the length of lineText.
func caretPadding(lineText string, col int) string {
	if col < 1 {
		col = 1
	}
	if col > len(lineText)+1 {
		col = len(lineText) + 1
	}
	target := col - 1
	var pad strings.Builder
	for pos := 0; pos < target; {
		r, size := utf8.DecodeRuneInString(lineText[pos:])
		if size == 0 {
			break
		}
		if pos+size > target {
			break
		}
		if r == '\t' {
			pad.WriteByte('\t')
		} else {
			for i := 0; i < runeDisplayWidth(r); i++ {
				pad.WriteByte(' ')
			}
		}
		pos += size
	}
	return pad.String()
}

// runeDisplayWidth is the documented caret-width approximation for a single
// rune: zero for combining marks, two for common wide CJK/emoji ranges, and
// one otherwise (including malformed bytes, which decode as RuneError).
// Terminal grapheme widths can vary, so this is not a universal wcwidth.
func runeDisplayWidth(r rune) int {
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || r == 0x200D {
		return 0
	}
	if isWideRune(r) {
		return 2
	}
	return 1
}

// isWideRune reports whether r is in a common wide (two-cell) CJK or emoji
// range. This is an approximation for caret alignment, not a full
// wcwidth table.
func isWideRune(r rune) bool {
	for _, xr := range wideRuneRanges {
		if r >= xr[0] && r <= xr[1] {
			return true
		}
	}
	return false
}

// wideRuneRanges are the common wide CJK and emoji ranges used by
// isWideRune: Hangul Jamo/syllables, CJK radicals and ideographs, fullwidth
// forms, common emoji blocks, and supplementary ideographs.
var wideRuneRanges = [][2]rune{
	{0x1100, 0x115F},
	{0x2E80, 0x303E},
	{0x3041, 0x33FF},
	{0x3400, 0x4DBF},
	{0x4E00, 0x9FFF},
	{0xA000, 0xA4CF},
	{0xAC00, 0xD7A3},
	{0xF900, 0xFAFF},
	{0xFE30, 0xFE6F},
	{0xFF00, 0xFF60},
	{0xFFE0, 0xFFE6},
	{0x1F300, 0x1F64F},
	{0x1F680, 0x1F6FF},
	{0x1F900, 0x1F9FF},
	{0x1FA70, 0x1FAFF},
	{0x20000, 0x2FFFD},
	{0x30000, 0x3FFFD},
}

// extractLine returns the text of the n-th line in src (1-based).
// Returns "" if n is out of range.
func extractLine(src []byte, n int) string {
	if n < 1 {
		return ""
	}
	start := 0
	for line := 1; ; line++ {
		end := len(src)
		if idx := bytes.IndexByte(src[start:], '\n'); idx >= 0 {
			end = start + idx
		}
		if line == n {
			return string(bytes.TrimRight(src[start:end], "\r"))
		}
		if end == len(src) {
			return ""
		}
		start = end + 1
	}
}
