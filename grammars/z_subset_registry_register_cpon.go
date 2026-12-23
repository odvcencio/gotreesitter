//go:build grammar_subset && grammar_subset_cpon

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "cpon",
		Extensions:     []string{".cpon"},
		Language:       CponLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Cpon,
	})
}
