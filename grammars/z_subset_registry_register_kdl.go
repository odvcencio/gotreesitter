//go:build grammar_subset && grammar_subset_kdl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "kdl",
		Extensions:     []string{".kdl"},
		Language:       KdlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Kdl,
	})
}
