package tablebuild

import "testing"

// TestBuildLanguageMatchesOnEOF verifies that BuildLanguage takes
// LexState.EOF from the layout's exact end-of-input step, including
// ADVANCE_MAP(0, target) transitions without an explicit "if (eof)" guard. Go
// main lex state 1 has ADVANCE_MAP(0, 62, ...) in parser.c without "if (eof)",
// so C's end-of-input target is 62.
func TestBuildLanguageMatchesOnEOF(t *testing.T) {
	lang, err := BuildLanguage(readTestdataGrammar(t, "go"), "go", ABIVersionMax)
	if err != nil {
		t.Fatal(err)
	}
	if lang.LexStates[1].EOF != 62 {
		t.Fatalf("LexStates[1].EOF = %d, want 62", lang.LexStates[1].EOF)
	}
}
