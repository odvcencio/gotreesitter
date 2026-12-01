//go:build !grammar_subset || grammar_subset_cobol

package grammarruntime

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func TestCobolScannerCParityReproducers(t *testing.T) {
	sc := CobolExternalScanner{}

	t.Run("short-prefix-terminates-at-eof", func(t *testing.T) {
		for _, src := range []string{"A", "AB", "12345", "A\x00B"} {
			lexer := newPortParityLexer([]byte(src), 0, 0, 0)
			var valid [cobolTokenCount]bool
			valid[cobolTokLinePrefixComment] = true
			if !sc.Scan(nil, lexer, valid[:]) {
				t.Fatalf("source %q: expected LINE_PREFIX_COMMENT match", src)
			}
			tok, ok := portParityLexerToken(lexer)
			if !ok || tok.Symbol != cobolDefaultSymTable[cobolTokLinePrefixComment] {
				t.Fatalf("source %q: got tok=%+v ok=%v", src, tok, ok)
			}
			if !lexer.EOF() {
				t.Fatalf("source %q: expected lexer at EOF, lookahead=%q", src, lexer.Lookahead())
			}
		}
	})

	t.Run("empty-input-returns-false", func(t *testing.T) {
		lexer := newPortParityLexer(nil, 0, 0, 0)
		var valid [cobolTokenCount]bool
		for i := range valid {
			valid[i] = true
		}
		if sc.Scan(nil, lexer, valid[:]) {
			t.Fatal("expected empty input to return false")
		}
	})

	t.Run("nbsp-not-c-locale-whitespace", func(t *testing.T) {
		lexer := newPortParityLexer([]byte("\xc2\xa0"), 0, 0, 0)
		var valid [cobolTokenCount]bool
		valid[cobolTokWhiteSpaces] = true
		if sc.Scan(nil, lexer, valid[:]) {
			t.Fatal("expected U+00A0 not to match C-locale WHITE_SPACES")
		}
	})

	t.Run("comment-entry-ascii-case-match-only", func(t *testing.T) {
		// Kelvin sign U+212A and long-s U+017F must not match ASCII keywords.
		lexer := newPortParityLexer([]byte("       \u017fecurity."), 7, 0, 7)
		var valid [cobolTokenCount]bool
		valid[cobolTokCommentEntry] = true
		if !sc.Scan(nil, lexer, valid[:]) {
			t.Fatal("expected non-ASCII long-s line not to match ASCII keyword 'security'")
		}
		tok, ok := portParityLexerToken(lexer)
		if !ok || tok.Symbol != cobolDefaultSymTable[cobolTokCommentEntry] {
			t.Fatalf("got tok=%+v ok=%v, want COMMENT_ENTRY", tok, ok)
		}
		// Real ASCII keyword matches and rejects COMMENT_ENTRY.
		lexerKW := newPortParityLexer([]byte("       SECURITY."), 7, 0, 7)
		if sc.Scan(nil, lexerKW, valid[:]) {
			t.Fatal("expected ASCII SECURITY keyword to decline COMMENT_ENTRY")
		}
	})

	t.Run("no-trailing-newline-line-comment", func(t *testing.T) {
		lexer := newPortParityLexer([]byte("      *no newline"), 6, 0, 6)
		var valid [cobolTokenCount]bool
		valid[cobolTokLineComment] = true
		if !sc.Scan(nil, lexer, valid[:]) {
			t.Fatal("expected LINE_COMMENT match without trailing newline")
		}
		tok, ok := portParityLexerToken(lexer)
		if !ok || tok.Symbol != cobolDefaultSymTable[cobolTokLineComment] || tok.EndByte != 17 {
			t.Fatalf("got tok=%+v ok=%v", tok, ok)
		}
	})

	t.Run("default-sym-table-matches-v0271-blob", func(t *testing.T) {
		want := [cobolTokenCount]gotreesitter.Symbol{517, 518, 519, 520, 521, 522}
		if cobolDefaultSymTable != want {
			t.Fatalf("cobolDefaultSymTable = %v, want %v", cobolDefaultSymTable, want)
		}
	})
}
