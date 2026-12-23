//go:build grammar_subset && grammar_subset_purescript

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "purescript",
		Extensions:     []string{".purs"},
		Language:       PurescriptLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Purescript,
	})
}
