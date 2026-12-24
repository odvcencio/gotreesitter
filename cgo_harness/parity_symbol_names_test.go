//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

// symbolNameLanguages are compared in every mode, next to the smoke languages:
// they have several tokens with a question mark, and the smoke step builds their
// C grammars for other tests.
var symbolNameLanguages = map[string]bool{"dart": true, "hack": true, "kotlin": true}

// TestParitySymbolNames compares the name of each symbol with the name in C
// (ts_language_symbol_name, C/language.c:263), whether it is visible, and
// whether a visible symbol is named (C/language.c:297 does not say it for a
// hidden one). It also compares the number of symbols, so it finds a symbol
// that only one side has.
func TestParitySymbolNames(t *testing.T) {
	type symbol struct {
		name           string
		visible, named bool
	}
	languages, symbols, questionMarks := 0, 0, 0
	for _, entry := range grammars.AllLanguages() {
		if !parityRunExhaustive() && !smokeParityLanguages[entry.Name] && !symbolNameLanguages[entry.Name] {
			continue
		}
		cLang, err := ParityCLanguage(entry.Name)
		if err != nil {
			t.Errorf("%s: load the C grammar: %v", entry.Name, err)
			continue
		}
		lang := entry.Language()
		goSymbol := func(i int) symbol {
			name := lang.SymbolNames[i]
			if nul := strings.IndexByte(name, 0); nul >= 0 {
				name = name[:nul] // a C string ends there
			}
			m := lang.SymbolMetadata[i]
			return symbol{name, m.Visible, m.Visible && m.Named}
		}
		cSymbol := func(i int) symbol {
			id := uint16(i)
			return symbol{cLang.NodeKindForId(id), cLang.NodeKindIsVisible(id), cLang.NodeKindIsNamed(id)}
		}
		count := int(cLang.NodeKindCount())
		// The hidden symbols of grammargen are its own, see below.
		if got := len(lang.SymbolNames); got != len(lang.SymbolMetadata) || got < count || got > count && !langtables.Fields(lang).GeneratedByGrammargen {
			t.Errorf("%s: %d symbol names and %d metadata entries, C has %d symbols", entry.Name, got, len(lang.SymbolMetadata), count)
			continue
		}
		languages++
		symbols += count
		for i := 0; i < count; i++ {
			if strings.Contains(cSymbol(i).name, "?") {
				questionMarks++
			}
		}
		if langtables.Fields(lang).GeneratedByGrammargen {
			// grammargen numbers the symbols in its own order and makes its own
			// hidden ones, so compare the visible symbols without their numbers.
			inC, inGo := map[symbol]bool{}, map[symbol]bool{}
			for i := 0; i < count; i++ {
				inC[cSymbol(i)] = true
			}
			for i := range lang.SymbolNames {
				got := goSymbol(i)
				inGo[got] = true
				if got.visible && !inC[got] {
					t.Errorf("%s: symbol %d is %+v, which C does not have", entry.Name, i, got)
				}
			}
			for want := range inC {
				if want.visible && !inGo[want] {
					t.Errorf("%s: C has %+v, which is missing here", entry.Name, want)
				}
			}
			continue
		}
		if ownership, ok := grammars.GrammarOwnershipFor(entry.Name); ok && ownership.MaintenanceClass == grammars.GrammarMaintenanceOwn {
			// Grammars owned in the Go DSL are built from grammargen's grammar.json
			// while the C oracle builds upstream grammar.js plus overlay patches. Both have the same symbol count and multiset of
			// (name, visible, named) entries, though alias symbols may be numbered
			// in a different order.
			inC, inGo := map[symbol]int{}, map[symbol]int{}
			for i := 0; i < count; i++ {
				inC[cSymbol(i)]++
				inGo[goSymbol(i)]++
			}
			for sym, cCnt := range inC {
				if goCnt := inGo[sym]; goCnt != cCnt {
					t.Errorf("%s: symbol %+v appears %d times in Go, %d in C", entry.Name, sym, goCnt, cCnt)
				}
			}
			for sym, goCnt := range inGo {
				if _, ok := inC[sym]; !ok {
					t.Errorf("%s: symbol %+v appears %d times in Go, 0 in C", entry.Name, sym, goCnt)
				}
			}
			continue
		}
		for i := 0; i < count; i++ {
			if got, want := goSymbol(i), cSymbol(i); got != want {
				t.Errorf("%s: symbol %d is %+v, C has %+v", entry.Name, i, got, want)
			}
		}
	}
	if languages == 0 || questionMarks == 0 {
		t.Fatalf("compared %d languages with %d question marks in their names", languages, questionMarks)
	}
	t.Logf("compared %d symbols of %d languages, %d with a question mark", symbols, languages, questionMarks)
}
