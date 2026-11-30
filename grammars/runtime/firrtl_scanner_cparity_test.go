//go:build !grammar_subset

package grammarruntime

import "testing"

// Reproducers of the pinned C scanner (C/src/scanner.c:88, 93, 137):
// embedded NUL is distinct from EOF, and Serialize caps at 1024 bytes.
func TestFirrtlScannerCParityReproducers(t *testing.T) {
	sc := FirrtlExternalScanner{}
	for _, tc := range []scannerGroup1Case{
		// C/src/scanner.c:93: NUL byte is not EOF, so found_end_of_line stays false.
		{"nul-not-eof", "\x00a", 0, "111", "", false, 0, 0, 0, 1},
		// C/src/scanner.c:88: backslash before NUL (not EOF or '\n') returns false.
		{"backslash-nul", "\\\x00", 0, "111", "", false, 0, 0, 0, 2},
		// C/src/scanner.c:88, 93: backslash at EOF continues to EOF and emits NEWLINE.
		{"backslash-eof", "\\", 0, "100", "", true, 126, 0, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) { checkScannerGroup1(t, sc, tc) })
	}

	// C/src/scanner.c:137: serialize caps at TREE_SITTER_SERIALIZATION_BUFFER_SIZE (1024).
	state := sc.Create().(*firrtlState)
	for i := 0; i < 1100; i++ {
		state.indents = append(state.indents, uint16(i%200+1))
	}
	buf := make([]byte, 4096)
	if n := sc.Serialize(state, buf); n != 1024 {
		t.Fatalf("Serialize wrote %d bytes, want 1024", n)
	}
}
