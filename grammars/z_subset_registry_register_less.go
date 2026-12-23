//go:build grammar_subset && grammar_subset_less

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "less",
		Extensions:     []string{".less"},
		Language:       LessLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Less,
	})
}
