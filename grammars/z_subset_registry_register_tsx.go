//go:build grammar_subset && grammar_subset_tsx

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "tsx",
		Extensions:     []string{".tsx"},
		Language:       TsxLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Tsx,
	})
}
