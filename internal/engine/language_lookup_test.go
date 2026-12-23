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

func TestSymbolByNameWildcardReturnsZero(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		TokenCount:  2,
		SymbolNames: []string{"end", "identifier"},
	})

	sym, ok := lang.SymbolByName("_")
	if !ok {
		t.Fatal("expected wildcard symbol")
	}
	if sym != 0 {
		t.Fatalf("wildcard symbol = %d, want 0", sym)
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

// A query names nodes, so a hidden rule with the same name must not hide the node.
func TestQuerySymbolByNameSkipsHiddenRule(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		TokenCount:  2,
		SymbolNames: []string{"end", "word", "_expression", "end", "_expression", "end", "_hidden"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "end", Named: true},
			{SymbolName: "word", Visible: true, Named: true},
			{SymbolName: "_expression", Named: true},
			{SymbolName: "end", Visible: true, Named: true},
			{SymbolName: "_expression", Visible: true, Named: true},
			{SymbolName: "end", Visible: true, Named: true},
			{SymbolName: "_hidden", Named: true},
		},
	})
	for name, want := range map[string]Symbol{"end": 3, "_expression": 4, "word": 1} {
		if got, ok := lang.QuerySymbolByName(name); !ok || got != want {
			t.Errorf("QuerySymbolByName(%q) = (%d, %v), want (%d, true)", name, got, ok, want)
		}
	}
	if got, ok := lang.QuerySymbolByName("_hidden"); ok {
		t.Errorf("QuerySymbolByName found the hidden rule %d", got)
	}
	// Two nodes of one name share a public symbol. A hidden rule keeps its own.
	for sym, want := range map[Symbol]Symbol{0: 0, 2: 2, 3: 3, 4: 4, 5: 3} {
		if got := lang.PublicSymbolForNamedness(sym, true); got != want {
			t.Errorf("PublicSymbolForNamedness(%d, true) = %d, want %d", sym, got, want)
		}
	}
}

func TestQuerySymbolByNameBuiltinError(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		TokenCount:  4,
		SymbolNames: []string{"end", "identifier", "+", "ERROR"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "end", Visible: true},
			{SymbolName: "identifier", Visible: true, Named: true},
			{SymbolName: "+", Visible: true},
			{SymbolName: "ERROR", Visible: true, Named: true},
		},
	})
	// The built-in takes precedence even over a genuine symbol named ERROR.
	if sym, ok := lang.QuerySymbolByName("ERROR"); !ok || sym != errorSymbol {
		t.Fatalf("QuerySymbolByName(ERROR) = (%d, %v), want (%d, true)", sym, ok, errorSymbol)
	}
	if sym, ok := lang.QuerySymbolByName("identifier"); !ok || sym != 1 {
		t.Fatalf("QuerySymbolByName(identifier) = (%d, %v), want (1, true)", sym, ok)
	}
	if _, ok := lang.QuerySymbolByName("+"); ok {
		t.Fatal("QuerySymbolByName(+) resolved an anonymous token as a named node type")
	}
	for _, name := range []string{"ERR", "ERRORS", "error", "missing"} {
		if _, ok := lang.QuerySymbolByName(name); ok {
			t.Fatalf("QuerySymbolByName(%q) resolved, want not found", name)
		}
	}
	var nilLang *Language
	if sym, ok := nilLang.QuerySymbolByName("ERROR"); ok || sym != 0 {
		t.Fatalf("nil language QuerySymbolByName(ERROR) = (%d, %v), want (0, false)", sym, ok)
	}
	// Generic SymbolByName semantics are unchanged: it finds the genuine
	// ERROR-named symbol by ordinary map lookup.
	if sym, ok := lang.SymbolByName("ERROR"); !ok || sym != 3 {
		t.Fatalf("SymbolByName(ERROR) = (%d, %v), want genuine symbol (3, true)", sym, ok)
	}
}
