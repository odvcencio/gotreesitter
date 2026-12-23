//go:build grammar_subset && grammar_subset_beancount

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "beancount",
		Extensions:     []string{".beancount"},
		Language:       BeancountLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Beancount,
	})
}
