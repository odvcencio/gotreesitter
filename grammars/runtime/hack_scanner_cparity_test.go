//go:build !grammar_subset

package grammarruntime

import "testing"

// Reproducers of the pinned C scanner (C/src/scanner.c:164, 174-188, 199, 334-353).
func TestHackScannerCParityReproducers(t *testing.T) {
	sc := HackExternalScanner{}
	for _, tc := range []scannerGroup1Case{
		// C/src/scanner.c:334: C-locale iswspace does not skip U+00A0 (NBSP).
		{"nbsp-not-space", "\xc2\xa0EOF\n", 0, "100000", "", false, 0, 0, 0, 1},
		// C/src/scanner.c:345: scan_start uses iswalpha (ASCII only), not 128..255.
		{"non-ascii-delimiter", "\xc3\xa9\n", 0, "100000", "", false, 0, 0, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) { checkScannerGroup1(t, sc, tc) })
	}

	// C/src/scanner.c:164: delimiter.len + 2 >= 1024 returns 0; 1021 bytes fits in 1024.
	state := sc.Create().(*hackState)
	buf := make([]byte, 4096)
	state.delimiter = make([]byte, 1021)
	for i := range state.delimiter {
		state.delimiter[i] = 'A'
	}
	if n := sc.Serialize(state, buf); n != 1024 {
		t.Fatalf("Serialize(1021) = %d, want 1024", n)
	}
	state.delimiter = append(state.delimiter, 'A')
	if n := sc.Serialize(state, buf); n != 0 {
		t.Fatalf("Serialize(1022) = %d, want 0", n)
	}

	// Short damaged buffers (< 3 bytes) must not panic in Deserialize.
	sc.Deserialize(state, []byte{1})
	sc.Deserialize(state, []byte{1, 2})
	if len(state.delimiter) != 0 {
		t.Fatalf("Deserialize(short) left delimiter len %d, want 0", len(state.delimiter))
	}
}
