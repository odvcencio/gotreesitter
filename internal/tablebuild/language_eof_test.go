package tablebuild

import "testing"

// TestBuildLanguageExactEOFMatchesOnEOF verifies that both BuildLanguage and
// BuildLanguageExactEOF populate LexState.EOF from Layout's exact OnEOF step
// (including ADVANCE_MAP(0, target) transitions without an explicit
// "if (eof)" guard). Go main lex state 1 has ADVANCE_MAP(0, 62, ...) in
// parser.c without "if (eof)", so C's end-of-input target is 62.
func TestBuildLanguageExactEOFMatchesOnEOF(t *testing.T) {
	grammarJSON := readTestdataGrammar(t, "go")
	plain, err := BuildLanguage(grammarJSON, "go", ABIVersionMax)
	if err != nil {
		t.Fatal(err)
	}
	exact, err := BuildLanguageExactEOF(grammarJSON, "go", ABIVersionMax)
	if err != nil {
		t.Fatal(err)
	}
	if len(plain.LexStates) != len(exact.LexStates) {
		t.Fatalf("lex state count mismatch: plain=%d exact=%d", len(plain.LexStates), len(exact.LexStates))
	}
	if plain.LexStates[1].EOF != 62 {
		t.Fatalf("plain LexStates[1].EOF = %d, want 62", plain.LexStates[1].EOF)
	}
	if exact.LexStates[1].EOF != 62 {
		t.Fatalf("exact LexStates[1].EOF = %d, want 62", exact.LexStates[1].EOF)
	}
}
