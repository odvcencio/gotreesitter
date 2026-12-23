//go:build grammar_subset && grammar_subset_scss

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "scss",
		Extensions:     []string{".scss"},
		Language:       ScssLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Scss,
	})
}
