//go:build grammar_subset && grammar_subset_doxygen

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "doxygen",
		Language:       DoxygenLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Doxygen,
	})
}
