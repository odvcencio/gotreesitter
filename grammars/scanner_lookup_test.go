package grammars

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func TestLookupExternalScanner(t *testing.T) {
	// Registered scanners should be found.
	for _, name := range []string{"python", "css", "javascript", "html", "yaml"} {
		if s := LookupExternalScanner(name); s == nil {
			t.Errorf("LookupExternalScanner(%q) = nil, want non-nil", name)
		}
	}

	// Non-existent scanner should return nil.
	if s := LookupExternalScanner("nonexistent_language_xyz"); s != nil {
		t.Errorf("LookupExternalScanner(%q) = %v, want nil", "nonexistent_language_xyz", s)
	}
}

// TestGrammarsHoldTheirExternalLexStates checks that the grammar files carry the rows of
// C's ts_external_scanner_states. A grammar without them still parses, with rows that the
// parser works out from the action table, so nothing else would tell that they are gone.
func TestGrammarsHoldTheirExternalLexStates(t *testing.T) {
	checked := 0
	for _, entry := range AllLanguages() {
		lang := entry.Language()
		if len(lang.ExternalSymbols) == 0 {
			continue
		}
		checked++
		if len(lang.ExternalLexStates) < 2 {
			t.Errorf("%s: %d external lex states; want the empty one and at least one more", entry.Name, len(lang.ExternalLexStates))
			continue
		}
		for i, row := range lang.ExternalLexStates {
			if len(row) != len(lang.ExternalSymbols) {
				t.Errorf("%s: external lex state %d has %d columns, want %d", entry.Name, i, len(row), len(lang.ExternalSymbols))
			}
		}
		for state, mode := range lang.LexModes {
			if int(mode.ExternalLexState) >= len(lang.ExternalLexStates) {
				t.Errorf("%s: parse state %d wants external lex state %d of %d", entry.Name, state, mode.ExternalLexState, len(lang.ExternalLexStates))
				break
			}
		}
	}
	if checked == 0 {
		t.Fatal("no grammar has external tokens")
	}
}

func TestAdaptScannerForLanguageNilTarget(t *testing.T) {
	if AdaptScannerForLanguage("css", nil) {
		t.Fatal("expected false for nil target language")
	}
}

func TestAdaptScannerForLanguagePreservesExistingExternalLexStates(t *testing.T) {
	ref := YamlLanguage()
	target := &gotreesitter.Language{
		ExternalSymbols: append([]gotreesitter.Symbol(nil), ref.ExternalSymbols...),
		ExternalLexStates: [][]bool{
			{false, false},
			{true, false},
		},
	}

	if !AdaptScannerForLanguage("yaml", target) {
		t.Fatal("AdaptScannerForLanguage(yaml) returned false")
	}
	if target.ExternalScanner == nil {
		t.Fatal("expected external scanner to be attached")
	}
	if len(target.ExternalLexStates) != 2 {
		t.Fatalf("len(ExternalLexStates) = %d, want 2", len(target.ExternalLexStates))
	}
	if !target.ExternalLexStates[1][0] || target.ExternalLexStates[1][1] {
		t.Fatalf("ExternalLexStates was overwritten: %+v", target.ExternalLexStates)
	}
}

func TestAdaptScannerForGeneratedLanguagePreservesGeneratedExternalLexStates(t *testing.T) {
	ref := YamlLanguage()
	symbolCount := maxSymbolForTest(ref.ExternalSymbols) + 1
	externalRow := make([]bool, len(ref.ExternalSymbols))
	externalRow[0] = true
	target := &gotreesitter.Language{
		GeneratedByGrammargen: true,
		InitialState:          1,
		StateCount:                               2,
		SymbolCount:                              uint32(symbolCount),
		TokenCount:                               uint32(symbolCount),
		SymbolNames:                              make([]string, symbolCount),
		SymbolMetadata:                           make([]gotreesitter.SymbolMetadata, symbolCount),
		ParseTable: [][]uint16{
			make([]uint16, symbolCount),
			make([]uint16, symbolCount),
		},
		ParseActions: []gotreesitter.ParseActionEntry{
			{},
			{Actions: []gotreesitter.ParseAction{{Type: gotreesitter.ParseActionRecover, State: 0}}},
		},
		LexModes:        []gotreesitter.LexMode{{LexState: 0}, {LexState: 0}},
		LexStates:       []gotreesitter.LexState{{Default: -1, EOF: -1}},
		ExternalSymbols: append([]gotreesitter.Symbol(nil), ref.ExternalSymbols...),
		ExternalLexStates: [][]bool{
			make([]bool, len(ref.ExternalSymbols)),
			externalRow,
		},
	}
	if !AdaptScannerForLanguage("yaml", target) {
		t.Fatal("AdaptScannerForLanguage(yaml) returned false")
	}
	if len(target.ExternalLexStates) != 2 {
		t.Fatalf("len(ExternalLexStates) = %d, want existing generated len 2", len(target.ExternalLexStates))
	}
	if !target.ExternalLexStates[1][0] || target.ExternalLexStates[1][1] {
		t.Fatalf("ExternalLexStates was overwritten: %+v", target.ExternalLexStates)
	}
}

func maxSymbolForTest(symbols []gotreesitter.Symbol) int {
	max := 0
	for _, sym := range symbols {
		if int(sym) > max {
			max = int(sym)
		}
	}
	return max
}
