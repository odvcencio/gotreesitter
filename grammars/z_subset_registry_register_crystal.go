//go:build grammar_subset && grammar_subset_crystal

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "crystal",
		Extensions:     []string{".cr"},
		Language:       CrystalLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Crystal,
	})
}
