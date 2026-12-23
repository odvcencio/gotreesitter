//go:build grammar_subset && grammar_subset_dhall

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "dhall",
		Extensions:     []string{".dhall"},
		Language:       DhallLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Dhall,
	})
}
