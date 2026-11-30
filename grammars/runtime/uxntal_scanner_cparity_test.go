//go:build !grammar_subset || grammar_subset_uxntal

package grammarruntime

import (
	"testing"
	"time"
)

// Reproducers for the pinned C scanner (tree-sitter-uxntal src/scanner.c:17-59):
// - :19-21 uses C-locale iswspace (ASCII whitespace only), not Unicode IsSpace
// - empty input and comment without trailing newline
func TestUxntalScannerCParityReproducers(t *testing.T) {
	sc := UxntalExternalScanner{}
	sym := uxntalDefaultSymTable[uxntalTokComment]
	cases := []scannerGroup1Case{
		{"empty-input", "", 0, "1", "", false, 0, 0, 0, 1},
		{"comment-no-trailing-nl", " \t(a(b)c)", 0, "1", "", true, sym, 0, 9, 10},
		{"nbsp-not-c-iswspace", "\xc2\xa0(a)", 0, "1", "", false, 0, 0, 0, 1},
		{"unterminated-at-nul", "(a\x00)", 0, "1", "", false, 0, 0, 0, 3},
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
