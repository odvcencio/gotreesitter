//go:build grammar_subset && grammar_subset_c

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "c",
		Extensions:     []string{".c", ".h"},
		Language:       CLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.C,
	})
}
