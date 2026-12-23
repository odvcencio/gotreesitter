//go:build grammar_subset && grammar_subset_promql

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "promql",
		Extensions:     []string{".promql"},
		Language:       PromqlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Promql,
	})
}
