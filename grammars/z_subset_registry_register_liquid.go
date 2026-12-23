//go:build grammar_subset && grammar_subset_liquid

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "liquid",
		Extensions:     []string{".liquid"},
		Language:       LiquidLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Liquid,
	})
}
