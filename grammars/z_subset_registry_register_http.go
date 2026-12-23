//go:build grammar_subset && grammar_subset_http

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "http",
		Extensions:     []string{".http"},
		Language:       HttpLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Http,
	})
}
