//go:build grammar_subset && grammar_subset_rego

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "rego",
		Extensions:     []string{".rego"},
		Language:       RegoLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Rego,
	})
}
