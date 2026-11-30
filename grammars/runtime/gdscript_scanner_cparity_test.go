//go:build !grammar_subset || grammar_subset_gdscript

package grammarruntime

import "testing"

// Reproduction of the pinned C scanner, scanner.c:405 and :410: the
// backslash continuation tests lexer->eof, so a NUL byte after a backslash is
// not the end of the input and the scan fails at once (the older port skipped it).
func TestGdscriptScannerCParityReproducers(t *testing.T) {
	sc := GdscriptExternalScanner{}
	for _, tc := range []scannerGroup1Case{
		{"nul-after-backslash-is-not-eof", "\\\x00x", 0, "1111111111111", "", false, 0, 0, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) { checkScannerGroup1(t, sc, tc) })
	}
}
