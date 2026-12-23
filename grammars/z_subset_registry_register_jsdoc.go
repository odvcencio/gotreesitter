//go:build grammar_subset && grammar_subset_jsdoc

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "jsdoc",
		Language:       JsdocLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Jsdoc,
	})
}
