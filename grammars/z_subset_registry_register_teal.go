//go:build grammar_subset && grammar_subset_teal

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "teal",
		Extensions:     []string{".tl"},
		Language:       TealLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Teal,
	})
}
