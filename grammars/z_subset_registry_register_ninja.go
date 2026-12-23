//go:build grammar_subset && grammar_subset_ninja

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "ninja",
		Extensions:     []string{".ninja"},
		Language:       NinjaLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Ninja,
	})
}
