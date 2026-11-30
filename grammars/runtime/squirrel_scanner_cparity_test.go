//go:build !grammar_subset || grammar_subset_squirrel

package grammarruntime

import (
	"testing"
	"time"
)

// Reproducers for the pinned C scanner (tree-sitter-squirrel src/scanner.c:19-53):
// - :20-22 skips leading C-locale iswspace before matching @"..."
// - non-ASCII Unicode space (e.g. U+00A0) is not C-locale iswspace
// - :34 returns false on NUL/EOF without closing quote
func TestSquirrelScannerCParityReproducers(t *testing.T) {
	sc := SquirrelExternalScanner{}
	sym := squirrelDefaultSymTable[squirrelTokVerbatimString]
	cases := []scannerGroup1Case{
		{"empty-input", "", 0, "1", "", false, 0, 0, 0, 1},
		{"leading-ascii-space-no-trailing-nl", " \t\v@\"a\"\"b\"", 0, "1", "", true, sym, 3, 10, 11},
		{"nbsp-not-c-iswspace", "\xc2\xa0@\"a\"", 0, "1", "", false, 0, 0, 0, 1},
		{"unterminated-eof", " @\"abc", 0, "1", "", false, 0, 0, 0, 7},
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
