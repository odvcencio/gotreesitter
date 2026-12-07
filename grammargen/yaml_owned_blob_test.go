package grammargen

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestYAMLOwnedGrammarGeneratesCompactBlob(t *testing.T) {
	grammar := YAMLGrammar()
	if !grammar.PreferPreciseExternalLexStates {
		t.Fatal("YAML grammar must preserve precise external lexer states")
	}
	if !grammar.CompactParseStates {
		t.Fatal("YAML grammar must minimize equivalent parser states")
	}

	lang, blob, err := GenerateLanguageAndBlob(grammar)
	if err != nil {
		t.Fatalf("generate owned YAML grammar: %v", err)
	}
	if !lang.GeneratedByGrammargen {
		t.Fatal("generated YAML language lacks grammargen provenance")
	}
	if lang.StateCount > 4000 {
		t.Fatalf("parser state count = %d, want at most 4000", lang.StateCount)
	}
	if got := len(lang.ExternalSymbols); got != 113 {
		t.Fatalf("external symbol count = %d, want 113", got)
	}
	if got := len(lang.ExternalLexStates); got < 100 {
		t.Fatalf("external lexer state count = %d, want at least 100", got)
	}

	baselineGrammar := YAMLGrammar()
	baselineGrammar.CompactParseStates = false
	baselineLang, baselineBlob, err := GenerateLanguageAndBlob(baselineGrammar)
	if err != nil {
		t.Fatalf("generate unminimized YAML grammar: %v", err)
	}
	if lang.StateCount >= baselineLang.StateCount {
		t.Fatalf("parser state count = %d, want fewer than baseline %d", lang.StateCount, baselineLang.StateCount)
	}
	if len(blob) >= len(baselineBlob) {
		t.Fatalf("blob size = %d, want smaller than baseline %d", len(blob), len(baselineBlob))
	}
	t.Logf("YAML compact states %d -> %d; blob bytes %d -> %d", baselineLang.StateCount, lang.StateCount, len(baselineBlob), len(blob))

	_, repeatedBlob, err := GenerateLanguageAndBlob(YAMLGrammar())
	if err != nil {
		t.Fatalf("regenerate owned YAML grammar: %v", err)
	}
	if !bytes.Equal(blob, repeatedBlob) {
		t.Fatal("owned YAML grammar generated a non-deterministic blob")
	}

	// Compare decoded tables, not raw bytes. encoding/gob assigns each
	// concrete struct type's wire type ID from a process-global counter the
	// first time that type crosses any Encoder in this test binary, so the
	// shipped yaml.bin (encoded by a past, unrelated process) can differ
	// byte-for-byte from a freshly regenerated blob even when every decoded
	// field is identical. See TestGrammargenOwnedBlobsAreReproducible's
	// doc comment in blob_reproducibility_test.go for the confirmed repro.
	//
	// The shipped blob is the yaml-core recipe (YAMLCoreGrammar), which
	// adds the pinned-C scanner-row and metadata settings to the same DSL.
	shippedBytes, err := os.ReadFile(filepath.Join("..", "grammars", "grammar_blobs", "yaml.bin"))
	if err != nil {
		t.Fatalf("read shipped YAML blob: %v", err)
	}
	coreBlob, err := Generate(YAMLCoreGrammar())
	if err != nil {
		t.Fatalf("generate yaml-core grammar: %v", err)
	}
	gotLang, err := decodeLanguageBlob(coreBlob)
	if err != nil {
		t.Fatalf("decode regenerated yaml-core blob: %v", err)
	}
	// shippedBytes predates the hardening/fuzz-blob-safety version header;
	// decodeLanguageBlob passes a headerless blob through its version-header
	// unwrap step unchanged, exactly as LoadLanguage does, so this still
	// decodes correctly and stays comparable to gotLang.
	wantLang, err := decodeLanguageBlob(shippedBytes)
	if err != nil {
		t.Fatalf("decode shipped YAML blob: %v", err)
	}
	if !reflect.DeepEqual(gotLang, wantLang) {
		t.Fatal("shipped YAML blob does not match the yaml-core generated blob (decoded Language differs)")
	}
}

func TestYAMLCorePopulatesErrorRecoveryState0(t *testing.T) {
	lang, err := GenerateLanguage(YAMLCoreGrammar())
	if err != nil {
		t.Fatalf("generate yaml-core language: %v", err)
	}
	if len(lang.ParseTable) == 0 {
		t.Fatal("yaml-core language has empty ParseTable")
	}
	row0 := lang.ParseTable[0]
	// Mirror tree-sitter build_tables.rs populate_error_state:
	// terminal extra `comment` keeps SHIFT_EXTRA, while builtin EOF (sym 0)
	// and every other external token receive RECOVER so incremental error
	// recovery can reuse tokens lexed in state 0.
	var commentSym int = -1
	for i := 0; i < int(lang.TokenCount); i++ {
		if lang.SymbolNames[i] == "comment" {
			commentSym = i
			break
		}
	}
	if commentSym < 0 {
		t.Fatal("yaml-core missing comment terminal")
	}
	commentIdx := row0[commentSym]
	if commentIdx == 0 || len(lang.ParseActions[commentIdx].Actions) != 1 ||
		lang.ParseActions[commentIdx].Actions[0].Type != gotreesitter.ParseActionShift || !lang.ParseActions[commentIdx].Actions[0].Extra {
		t.Fatalf("state 0 comment (sym=%d) action = %+v, want single SHIFT_EXTRA", commentSym, lang.ParseActions[commentIdx])
	}
	eofIdx := row0[0]
	if eofIdx == 0 || len(lang.ParseActions[eofIdx].Actions) != 1 ||
		lang.ParseActions[eofIdx].Actions[0].Type != gotreesitter.ParseActionRecover {
		t.Fatalf("state 0 EOF action = %+v, want single RECOVER", lang.ParseActions[eofIdx])
	}
	recoverCount := 0
	for _, sym := range lang.ExternalSymbols {
		s := int(sym)
		if s == commentSym {
			continue
		}
		idx := row0[s]
		if idx == 0 || len(lang.ParseActions[idx].Actions) != 1 ||
			lang.ParseActions[idx].Actions[0].Type != gotreesitter.ParseActionRecover {
			t.Fatalf("state 0 external %q (sym=%d) action = %+v, want single RECOVER",
				lang.SymbolNames[s], s, lang.ParseActions[idx])
		}
		recoverCount++
	}
	if recoverCount != len(lang.ExternalSymbols)-1 {
		t.Fatalf("state 0 recover external count = %d, want %d", recoverCount, len(lang.ExternalSymbols)-1)
	}
}
