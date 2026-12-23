//go:build !grammar_subset

package grammarruntime

import (
	"slices"
	"testing"
)

// LoadLanguage must apply the same post-decode repair as the embedded cache
// (decodeLanguageBlobData), not just gotreesitter.LoadLanguage plus scanner
// attachment. The test below compares it with the cached embedded language, so
// it fails when only the embedded path applies the repair.

func loadBlobForRepairTest(t *testing.T, name string) []byte {
	t.Helper()
	blob := BlobByName(name)
	if len(blob) == 0 {
		t.Fatalf("BlobByName(%q) returned no data", name)
	}
	return blob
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
