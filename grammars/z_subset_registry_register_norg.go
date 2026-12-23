//go:build grammar_subset && grammar_subset_norg

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "norg",
		Extensions:     []string{".norg"},
		Language:       NorgLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Norg,
	})
}
