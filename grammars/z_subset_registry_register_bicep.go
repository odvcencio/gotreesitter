//go:build grammar_subset && grammar_subset_bicep

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "bicep",
		Extensions:     []string{".bicep"},
		Language:       BicepLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Bicep,
	})
}
