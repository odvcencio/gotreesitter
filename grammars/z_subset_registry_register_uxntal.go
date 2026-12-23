//go:build grammar_subset && grammar_subset_uxntal

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "uxntal",
		Extensions:     []string{".tal"},
		Language:       UxntalLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Uxntal,
	})
}
