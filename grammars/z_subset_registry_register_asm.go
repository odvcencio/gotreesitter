//go:build grammar_subset && grammar_subset_asm

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "asm",
		Extensions:     []string{".s", ".asm"},
		Language:       AsmLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Asm,
	})
}
