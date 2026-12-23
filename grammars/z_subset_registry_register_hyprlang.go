//go:build grammar_subset && grammar_subset_hyprlang

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "hyprlang",
		Extensions:     []string{".conf"},
		Language:       HyprlangLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Hyprlang,
	})
}
