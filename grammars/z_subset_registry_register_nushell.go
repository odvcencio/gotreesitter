//go:build grammar_subset && grammar_subset_nushell

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "nushell",
		Extensions:     []string{".nu"},
		Language:       NushellLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Nushell,
	})
}
