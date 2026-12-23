//go:build grammar_subset && grammar_subset_scheme

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "scheme",
		Extensions:     []string{".scm", ".ss"},
		Language:       SchemeLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Scheme,
	})
}
