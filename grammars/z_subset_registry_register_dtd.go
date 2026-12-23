//go:build grammar_subset && grammar_subset_dtd

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "dtd",
		Extensions:     []string{".dtd"},
		Language:       DtdLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Dtd,
	})
}
