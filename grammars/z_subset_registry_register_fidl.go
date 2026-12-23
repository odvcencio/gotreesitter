//go:build grammar_subset && grammar_subset_fidl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "fidl",
		Extensions:     []string{".fidl"},
		Language:       FidlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Fidl,
	})
}
