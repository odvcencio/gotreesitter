//go:build grammar_subset && grammar_subset_earthfile

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "earthfile",
		Language:       EarthfileLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Earthfile,
	})
}
