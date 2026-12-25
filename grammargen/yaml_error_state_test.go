package grammargen

import (
	"testing"

	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

func TestYAMLErrorStateRecoversExternalTokens(t *testing.T) {
	lang, err := GenerateLanguage(YAMLGrammar())
	if err != nil {
		t.Fatalf("generate yaml language: %v", err)
	}
	if len(langtables.Fields(lang).ParseTable) == 0 {
		t.Fatal("yaml language has empty ParseTable")
	}
	row0 := langtables.Fields(lang).ParseTable[0]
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
		t.Fatal("yaml missing comment terminal")
	}
	commentIdx := row0[commentSym]
	if commentIdx == 0 || len(langtables.Fields(lang).ParseActions[commentIdx].Actions) != 1 ||
		langtables.Fields(lang).ParseActions[commentIdx].Actions[0].Type != engine.ParseActionShift || !langtables.Fields(lang).ParseActions[commentIdx].Actions[0].Extra {
		t.Fatalf("state 0 comment (sym=%d) action = %+v, want single SHIFT_EXTRA", commentSym, langtables.Fields(lang).ParseActions[commentIdx])
	}
	eofIdx := row0[0]
	if eofIdx == 0 || len(langtables.Fields(lang).ParseActions[eofIdx].Actions) != 1 ||
		langtables.Fields(lang).ParseActions[eofIdx].Actions[0].Type != engine.ParseActionRecover {
		t.Fatalf("state 0 EOF action = %+v, want single RECOVER", langtables.Fields(lang).ParseActions[eofIdx])
	}
	recoverCount := 0
	for _, sym := range lang.ExternalSymbols {
		s := int(sym)
		if s == commentSym {
			continue
		}
		idx := row0[s]
		if idx == 0 || len(langtables.Fields(lang).ParseActions[idx].Actions) != 1 ||
			langtables.Fields(lang).ParseActions[idx].Actions[0].Type != engine.ParseActionRecover {
			t.Fatalf("state 0 external %q (sym=%d) action = %+v, want single RECOVER",
				lang.SymbolNames[s], s, langtables.Fields(lang).ParseActions[idx])
		}
		recoverCount++
	}
	if recoverCount != len(lang.ExternalSymbols)-1 {
		t.Fatalf("state 0 recover external count = %d, want %d", recoverCount, len(lang.ExternalSymbols)-1)
	}
}
