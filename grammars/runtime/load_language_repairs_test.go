//go:build !grammar_subset

package grammarruntime

import (
	"slices"
	"testing"
)

// LoadLanguage must apply the same post-decode repairs as the embedded
// cache (decodeLanguageBlobData), not just gotreesitter.LoadLanguage plus
// scanner attachment. Each test below compares LoadLanguage against the
// cached embedded language for a repair that only the embedded path used
// to apply, so each fails without that fix.

func loadBlobForRepairTest(t *testing.T, name string) []byte {
	t.Helper()
	blob := BlobByName(name)
	if len(blob) == 0 {
		t.Fatalf("BlobByName(%q) returned no data", name)
	}
	return blob
}

func TestLoadLanguageAppliesJavaScriptSymbolRepair(t *testing.T) {
	t.Cleanup(func() { PurgeEmbeddedLanguageCache() })

	cached := JavascriptLanguage()
	if !slices.Contains(cached.SymbolNames, "?.") {
		t.Fatal("cached javascript has no repaired \"?.\" symbol; fixture does not exercise the repair")
	}

	lang, err := LoadLanguage("javascript", loadBlobForRepairTest(t, "javascript"))
	if err != nil {
		t.Fatalf("LoadLanguage(javascript): %v", err)
	}
	if !slices.Equal(lang.SymbolNames, cached.SymbolNames) {
		t.Fatalf("SymbolNames differ from cached javascript: got len=%d, want len=%d",
			len(lang.SymbolNames), len(cached.SymbolNames))
	}
	if !slices.Contains(lang.SymbolNames, "?.") {
		t.Fatal("LoadLanguage(javascript) did not append the repaired \"?.\" symbol")
	}
}

func TestLoadLanguageAppliesNoLookaheadLexModeRepair(t *testing.T) {
	t.Cleanup(func() { PurgeEmbeddedLanguageCache() })

	cached := ScalaLanguage()
	hasNoLookahead := false
	for _, lm := range cached.LexModes {
		if lm.LexStateIndex() == ^uint32(0) {
			hasNoLookahead = true
			break
		}
	}
	if !hasNoLookahead {
		t.Fatal("cached scala has no no-lookahead lex mode; fixture does not exercise the repair")
	}

	lang, err := LoadLanguage("scala", loadBlobForRepairTest(t, "scala"))
	if err != nil {
		t.Fatalf("LoadLanguage(scala): %v", err)
	}
	if !slices.Equal(lang.LexModes, cached.LexModes) {
		if len(lang.LexModes) != len(cached.LexModes) {
			t.Fatalf("LexModes differ from cached scala: got len=%d, want len=%d",
				len(lang.LexModes), len(cached.LexModes))
		}
		for i := range cached.LexModes {
			if lang.LexModes[i] != cached.LexModes[i] {
				t.Fatalf("LexModes[%d] = %+v (LexStateIndex=%d), want %+v (LexStateIndex=%d, cached scala)",
					i, lang.LexModes[i], lang.LexModes[i].LexStateIndex(),
					cached.LexModes[i], cached.LexModes[i].LexStateIndex())
			}
		}
		t.Fatalf("LexModes differ from cached scala: got len=%d, want len=%d",
			len(lang.LexModes), len(cached.LexModes))
	}
}
