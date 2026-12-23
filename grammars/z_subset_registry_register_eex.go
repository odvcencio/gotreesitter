//go:build grammar_subset && grammar_subset_eex

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "eex",
		Extensions:     []string{".eex"},
		Language:       EexLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Eex,
	})
}
