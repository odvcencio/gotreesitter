package engine

import "testing"

func TestSymbolByNameReturnsFirstDuplicate(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		TokenCount:  5,
		SymbolNames: []string{"end", "identifier", "identifier", "stmt", "identifier"},
	})

	sym, ok := lang.SymbolByName("identifier")
	if !ok {
		t.Fatal("expected identifier symbol")
	}
	if sym != 1 {
		t.Fatalf("expected first identifier symbol 1, got %d", sym)
	}
}

func TestTokenSymbolsByNameFiltersTerminals(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		TokenCount:  3,
		SymbolNames: []string{"end", "identifier", "identifier", "identifier", "stmt"},
	})

	syms := lang.TokenSymbolsByName("identifier")
	if len(syms) != 2 {
		t.Fatalf("expected 2 token symbols, got %d", len(syms))
	}
	if syms[0] != 1 || syms[1] != 2 {
		t.Fatalf("unexpected token symbols: %v", syms)
	}
}

func TestTokenSymbolsByNameDoesNotTreatUnderscoreAsWildcard(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		TokenCount:  3,
		SymbolNames: []string{"end", "_", "identifier", "_"},
	})

	syms := lang.TokenSymbolsByName("_")
	if len(syms) != 1 {
		t.Fatalf("expected 1 token symbol, got %d: %v", len(syms), syms)
	}
	if syms[0] != 1 {
		t.Fatalf("underscore token symbol = %d, want 1", syms[0])
	}
}

// lookupLanguage has names that several symbols share: a hidden rule and two nodes ("end"), a
// token and a node ("type"), two tokens ("<") and two hidden rules. It has a token "_", which
// is a wildcard in a query and an ordinary name here.
var lookupLanguage = NewLanguage(&LanguageFields{
	TokenCount:  5,
	SymbolNames: []string{"end", "word", "type", "<", "<", "_expression", "end", "_expression", "end", "type", "_hidden", "_hidden", "_"},
	SymbolMetadata: []SymbolMetadata{
		{SymbolName: "end", Named: true},
		{SymbolName: "word", Visible: true, Named: true},
		{SymbolName: "type", Visible: true},
		{SymbolName: "<", Visible: true},
		{SymbolName: "<", Visible: true},
		{SymbolName: "_expression", Named: true},
		{SymbolName: "end", Visible: true, Named: true},
		{SymbolName: "_expression", Named: true, Supertype: true},
		{SymbolName: "end", Visible: true, Named: true},
		{SymbolName: "type", Visible: true, Named: true},
		{SymbolName: "_hidden", Named: true},
		{SymbolName: "_hidden", Named: true},
		{SymbolName: "_", Visible: true},
	},
})

// TestSymbolForName wants the answers of ts_language_symbol_for_name (C/language.c:278).
func TestSymbolForName(t *testing.T) {
	type key struct {
		name  string
		named bool
	}
	for in, want := range map[key]Symbol{
		{"end", true}: 6, {"word", true}: 1, {"_expression", true}: 7, {"ERROR", true}: errorSymbol,
		{"type", true}: 9, {"type", false}: 2, {"<", false}: 3, {"_", false}: 12,
	} {
		if got, ok := lookupLanguage.SymbolForName(in.name, in.named); !ok || got != want {
			t.Errorf("SymbolForName(%q, %v) = %d, %v, want %d", in.name, in.named, got, ok, want)
		}
	}
	for _, in := range []key{
		{"end", false}, {"word", false}, {"<", true}, {"_hidden", true}, {"_hidden", false},
		{"ERROR", false}, {"ERR", true}, {"missing", true}, {"_", true}, {"", true},
	} {
		if got, ok := lookupLanguage.SymbolForName(in.name, in.named); ok || got != 0 {
			t.Errorf("SymbolForName(%q, %v) = %d, %v, want none", in.name, in.named, got, ok)
		}
	}
	var none *Language
	if got, ok := none.SymbolForName("ERROR", true); ok || got != 0 {
		t.Errorf("SymbolForName of no language = %d, %v", got, ok)
	}
}

// TestSymbolByName wants the symbol of the nodes with a name: of the named ones, else of the
// tokens. Only a name that no node has gives a hidden symbol.
func TestSymbolByName(t *testing.T) {
	for name, want := range map[string]Symbol{
		"end": 6, "word": 1, "_expression": 7, "type": 9, "<": 3, "_hidden": 10, "_": 12, "ERROR": errorSymbol,
	} {
		if got, ok := lookupLanguage.SymbolByName(name); !ok || got != want {
			t.Errorf("SymbolByName(%q) = %d, %v, want %d", name, got, ok, want)
		}
	}
	for _, name := range []string{"missing", ""} {
		if got, ok := lookupLanguage.SymbolByName(name); ok || got != 0 {
			t.Errorf("SymbolByName(%q) = %d, %v, want none", name, got, ok)
		}
	}
}

// Two nodes of one name share a public symbol. A hidden rule keeps its own.
func TestPublicSymbol(t *testing.T) {
	want := []Symbol{0, 1, 2, 3, 3, 5, 6, 7, 6, 9, 10, 11, 12}
	for sym, want := range want {
		if got := lookupLanguage.PublicSymbol(Symbol(sym)); got != want {
			t.Errorf("PublicSymbol(%d) = %d, want %d", sym, got, want)
		}
	}
	if got := lookupLanguage.PublicSymbol(errorSymbol); got != errorSymbol {
		t.Errorf("PublicSymbol of an error = %d", got)
	}
}
