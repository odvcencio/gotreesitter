//go:build grammar_subset && grammar_subset_rst

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "rst",
		Extensions:     []string{".rst"},
		Language:       RstLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Rst,
	})
}
