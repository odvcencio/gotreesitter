package grammargen

import "testing"

// TestGoGrammarAutomaticSemicolonExternalSymbol checks what the Go scanner
// needs from GoGrammar: exactly one external token, "_automatic_semicolon".
func TestGoGrammarAutomaticSemicolonExternalSymbol(t *testing.T) {
	g := GoGrammar()
	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage failed: %v", err)
	}
	if len(lang.ExternalSymbols) != 1 {
		t.Fatalf("ExternalSymbols = %v, want exactly 1", lang.ExternalSymbols)
	}
	sym := lang.ExternalSymbols[0]
	if int(sym) >= len(lang.SymbolNames) {
		t.Fatalf("external symbol %d out of range of SymbolNames (len=%d)", sym, len(lang.SymbolNames))
	}
	if got := lang.SymbolNames[sym]; got != "_automatic_semicolon" {
		t.Fatalf("external symbol name = %q, want %q", got, "_automatic_semicolon")
	}
	if lang.ExternalScanner != nil {
		t.Fatal("grammargen.GenerateLanguage should not itself attach a runtime scanner; that happens in the grammars package")
	}
	if len(lang.ExternalLexStates) == 0 {
		t.Fatal("the generated language has an external token but no ExternalLexStates")
	}
}
