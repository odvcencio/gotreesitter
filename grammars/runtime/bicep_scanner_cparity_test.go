//go:build !grammar_subset || grammar_subset_bicep

package grammarruntime

import "testing"

// Reproductions of the pinned C scanner, scanner.c:44 (iswspace in the C
// locale is ASCII only), :57 (lexer->eof, not lookahead == 0) and :30
// (deserialize restores a saved state of exactly one byte).
func TestBicepScannerCParityReproducers(t *testing.T) {
	sc := BicepExternalScanner{}
	multiline := bicepDefaultSymTable[bicepTokMultilineStringContent]
	for _, tc := range []scannerGroup1Case{
		{"no-break-space-is-not-space", "\xc2\xa0*:", 0, "10", "", false, 0, 0, 0, 1},
		{"nul-is-string-content", "\x00'''", 0, "01", "", true, multiline, 0, 1, 5},
	} {
		t.Run(tc.name, func(t *testing.T) { checkScannerGroup1(t, sc, tc) })
	}
	state := sc.Create().(*bicepState)
	sc.Deserialize(state, []byte{2, 3})
	if state.quoteBeforeEndCount != 0 {
		t.Errorf("a two-byte saved state restored %d, C ignores it", state.quoteBeforeEndCount)
	}
	sc.Deserialize(state, []byte{2})
	if state.quoteBeforeEndCount != 2 {
		t.Errorf("a one-byte saved state restored %d, want 2", state.quoteBeforeEndCount)
	}
}
