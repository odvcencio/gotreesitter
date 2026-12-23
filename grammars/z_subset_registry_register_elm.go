//go:build grammar_subset && grammar_subset_elm

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "elm",
		Extensions:     []string{".elm"},
		Language:       ElmLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Elm,
	})
}
