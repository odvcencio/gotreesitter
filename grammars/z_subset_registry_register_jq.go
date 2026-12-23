//go:build grammar_subset && grammar_subset_jq && !gotreesitter_no_copyleft

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "jq",
		Extensions:     []string{".jq"},
		Language:       JqLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Jq,
	})
}
