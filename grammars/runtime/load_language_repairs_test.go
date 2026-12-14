//go:build !grammar_subset

package grammarruntime

import (
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter"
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

func TestLoadLanguageAppliesReservedWordRepair(t *testing.T) {
	RegisterPythonSupport()
	t.Cleanup(func() { PurgeEmbeddedLanguageCache() })

	cached := PythonLanguage()
	if len(cached.ReservedWords) == 0 || cached.MaxReservedWordSetSize == 0 {
		t.Fatalf("cached python has no reserved words (len=%d, max=%d); fixture does not exercise the repair",
			len(cached.ReservedWords), cached.MaxReservedWordSetSize)
	}

	lang, err := LoadLanguage("python", loadBlobForRepairTest(t, "python"))
	if err != nil {
		t.Fatalf("LoadLanguage(python): %v", err)
	}
	if lang.MaxReservedWordSetSize != cached.MaxReservedWordSetSize {
		t.Fatalf("MaxReservedWordSetSize = %d, want %d (cached python)",
			lang.MaxReservedWordSetSize, cached.MaxReservedWordSetSize)
	}
	if !slices.Equal(lang.ReservedWords, cached.ReservedWords) {
		t.Fatalf("ReservedWords differ from cached python: got len=%d, want len=%d",
			len(lang.ReservedWords), len(cached.ReservedWords))
	}

	// The shipped python blob now carries its own reserved words, so the
	// comparison above would also pass against a plain decode. A blob that
	// predates reserved-word extraction (no ReservedWords in the blob, as
	// the sidecar in python_reserved_words_gen.go exists for) must gain
	// the registered table through LoadLanguage: decodeLanguageBlobData
	// attaches it, a plain gotreesitter.LoadLanguage would leave it empty.
	stripped := &gotreesitter.Language{
		Name:           "python",
		SymbolCount:    cached.SymbolCount,
		TokenCount:     cached.TokenCount,
		SymbolNames:    append([]string(nil), cached.SymbolNames...),
		SymbolMetadata: append([]gotreesitter.SymbolMetadata(nil), cached.SymbolMetadata...),
		LexModes:       append([]gotreesitter.LexMode(nil), cached.LexModes...),
		// ReservedWords and MaxReservedWordSetSize intentionally left empty.
	}
	strippedLang, err := LoadLanguage("python", encodeLanguageBlobForTest(t, stripped))
	if err != nil {
		t.Fatalf("LoadLanguage(python stripped blob): %v", err)
	}
	if strippedLang.MaxReservedWordSetSize != cached.MaxReservedWordSetSize {
		t.Fatalf("stripped blob: MaxReservedWordSetSize = %d, want %d (cached python)",
			strippedLang.MaxReservedWordSetSize, cached.MaxReservedWordSetSize)
	}
	if !slices.Equal(strippedLang.ReservedWords, cached.ReservedWords) {
		t.Fatalf("stripped blob: ReservedWords differ from cached python: got len=%d, want len=%d",
			len(strippedLang.ReservedWords), len(cached.ReservedWords))
	}
}

func TestLoadLanguageAppliesDhallSymbolRepair(t *testing.T) {
	t.Cleanup(func() { PurgeEmbeddedLanguageCache() })

	cached := DhallLanguage()
	if len(cached.SymbolNames) == 0 {
		t.Fatal("cached dhall has no symbol names; fixture does not exercise the repair")
	}

	lang, err := LoadLanguage("dhall", loadBlobForRepairTest(t, "dhall"))
	if err != nil {
		t.Fatalf("LoadLanguage(dhall): %v", err)
	}
	if !slices.Equal(lang.SymbolNames, cached.SymbolNames) {
		for i := range cached.SymbolNames {
			if i >= len(lang.SymbolNames) || lang.SymbolNames[i] != cached.SymbolNames[i] {
				got := "<missing>"
				if i < len(lang.SymbolNames) {
					got = lang.SymbolNames[i]
				}
				t.Fatalf("SymbolNames[%d] = %q, want %q (cached dhall)", i, got, cached.SymbolNames[i])
			}
		}
		t.Fatalf("SymbolNames differ from cached dhall: got len=%d, want len=%d",
			len(lang.SymbolNames), len(cached.SymbolNames))
	}

	// As with python above, the shipped dhall blob may already carry the
	// decoded name. A blob still carrying the escaped `\u2192` spelling of
	// the anonymous arrow must be decoded by LoadLanguage's Dhall repair.
	escaped := &gotreesitter.Language{
		Name:        "dhall",
		SymbolCount: 3,
		TokenCount:  3,
		SymbolNames: []string{"end", `\u2192`, "identifier"},
		SymbolMetadata: []gotreesitter.SymbolMetadata{
			{Name: "end", Visible: true, Named: true},
			{Name: `\u2192`, Visible: true, Named: false},
			{Name: "identifier", Visible: true, Named: true},
		},
	}
	escapedLang, err := LoadLanguage("dhall", encodeLanguageBlobForTest(t, escaped))
	if err != nil {
		t.Fatalf("LoadLanguage(dhall escaped blob): %v", err)
	}
	if len(escapedLang.SymbolNames) != 3 {
		t.Fatalf("escaped blob: SymbolNames = %q, want 3 entries", escapedLang.SymbolNames)
	}
	if got := escapedLang.SymbolNames[1]; got != "→" {
		t.Fatalf("escaped blob: SymbolNames[1] = %q, want decoded arrow %q", got, "→")
	}
	if len(escapedLang.SymbolMetadata) != 3 || escapedLang.SymbolMetadata[1].Name != "→" {
		t.Fatalf("escaped blob: SymbolMetadata = %+v, want metadata[1].Name decoded arrow", escapedLang.SymbolMetadata)
	}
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
