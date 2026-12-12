package querylangtest_test

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/querylangtest"
)

// TestForLanguage_SupertypeSymbolsMarkedSupertype pins the supertype
// rule ForLanguage shares with production's ccoreQueryLanguageFor
// (internal/engine/ccore_bind.go): every symbol in a language's
// SupertypeSymbols list must be marked Supertype in the built
// *query.Language, even when the symbol's own metadata does not say so.
// Bundled grammars currently also mark these symbols in their metadata, so
// the discriminating pin for the OR rule is the synthetic case below.
func TestForLanguage_SupertypeSymbolsMarkedSupertype(t *testing.T) {
	checked := 0
	for _, entry := range grammars.AllLanguages() {
		lang := entry.Language()
		if len(lang.SupertypeSymbols) == 0 {
			continue
		}
		checked++
		qLang := querylangtest.ForLanguage(lang, nil)
		for _, sym := range lang.SupertypeSymbols {
			if int(sym) >= len(qLang.SymbolMetadata) {
				t.Errorf("%s: supertype symbol %d outside SymbolMetadata (len %d)", entry.Name, sym, len(qLang.SymbolMetadata))
				continue
			}
			if !qLang.SymbolMetadata[sym].Supertype {
				name := ""
				if int(sym) < len(qLang.SymbolNames) {
					name = qLang.SymbolNames[sym]
				}
				t.Errorf("%s: symbol %d (%q) is in SupertypeSymbols but not marked Supertype in ForLanguage output", entry.Name, sym, name)
			}
		}
	}
	if checked == 0 {
		if fullGrammarRegistry {
			t.Fatal("no bundled grammar with a non-empty SupertypeSymbols list was checked")
		}
		t.Log("no bundled grammar with a non-empty SupertypeSymbols list was checked in this grammar-subset build; nothing checked")
		return
	}
	t.Logf("checked %d bundled grammars with non-empty SupertypeSymbols", checked)
}

// TestForLanguage_SupertypeSymbolWithoutMetadataFlag pins the production OR
// rule directly: a symbol listed in SupertypeSymbols must be marked
// Supertype even when its metadata flag is false. The superseded test-copy
// builder (metadata only) fails this test.
func TestForLanguage_SupertypeSymbolWithoutMetadataFlag(t *testing.T) {
	lang := &gotreesitter.Language{
		SymbolCount: 2,
		SymbolNames: []string{"root", "_expression"},
		SymbolMetadata: []gotreesitter.SymbolMetadata{
			{Visible: true, Named: true},
			{Visible: true, Named: true, Supertype: false},
		},
		SupertypeSymbols: []gotreesitter.Symbol{1},
	}
	qLang := querylangtest.ForLanguage(lang, nil)
	if !qLang.SymbolMetadata[1].Supertype {
		t.Fatalf("symbol 1 is in SupertypeSymbols but ForLanguage left Supertype=false (metadata-only rule); want production's OR rule")
	}
}
