//go:build !grammar_subset

package grammarruntime

import "testing"

// Reproducers of the pinned C scanner (C/src/scanner.c:73-79, 86-116).
func TestFoamScannerCParityReproducers(t *testing.T) {
	sc := FoamExternalScanner{}
	for _, tc := range []scannerGroup1Case{
		// C/src/scanner.c:74-77: EOF emits END_OF_FILE even when valid_symbols[END_OF_FILE] is false.
		{"eof-unconditional", "", 0, "100", "", true, 37, 0, 0, 1},
		// C/src/scanner.c:73-78: embedded NUL is not EOF, returns false.
		{"nul-not-eof", "\x00", 0, "111", "", false, 0, 0, 0, 1},
		// C/src/scanner.c:107-115: boolean prefix emits BOOLEAN immediately regardless of following bytes or mask.
		{"boolean-prefix", "trueValue", 0, "100", "", true, 36, 0, 4, 5},
		// C/src/scanner.c:86-96: NUL inside open parens does not end identifier before EOF.
		{"nul-inside-parens", "a(\x00b)", 0, "100", "", true, 35, 0, 5, 6},
	} {
		t.Run(tc.name, func(t *testing.T) { checkScannerGroup1(t, sc, tc) })
	}
}
