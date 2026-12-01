//go:build !grammar_subset || grammar_subset_wolfram

package grammarruntime

import (
	"testing"
	"time"
)

// Reproducers for the pinned C++ scanner (tree-sitter-wolfram src/scanner.cc:21-98):
// - :75 ignores valid_symbols (matches comments regardless of valid_symbols)
// - :77 uses C-locale iswspace (ASCII whitespace only)
// - :25,:72 loops until !lexer->eof(lexer) and returns false on unterminated comment
// - :25 treats embedded NUL bytes inside comments as content
// - :51-63 on '(' followed by '*' increments depth without consuming '*', so (*(*)*) closes at the first ')'
func TestWolframScannerCParityReproducers(t *testing.T) {
	sc := WolframExternalScanner{}
	sym := wolframDefaultSymTable[wolframTokComment]
	cases := []scannerGroup1Case{
		{"empty-input", "", 0, "1", "", false, 0, 0, 0, 1},
		{"comment-no-trailing-nl", " \t(* hi *)", 0, "1", "", true, sym, 2, 10, 11},
		{"ignores-valid-symbols", "(* hi *)", 0, "0", "", true, sym, 0, 8, 9},
		{"nbsp-not-c-iswspace", "\xc2\xa0(* hi *)", 0, "1", "", false, 0, 0, 0, 1},
		{"unterminated-returns-false", "(* open", 0, "1", "", false, 0, 0, 0, 8},
		{"embedded-nul-is-content", "(*a\x00b*)", 0, "1", "", true, sym, 0, 7, 8},
		{"nested-open-reuses-star", "(*(*)*)tail", 0, "1", "", true, sym, 0, 7, 8},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{})
			go func() {
				checkScannerGroup1(t, sc, tc)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("scan timed out")
			}
		})
	}
}
