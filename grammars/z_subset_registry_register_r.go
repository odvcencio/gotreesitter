//go:build grammar_subset && grammar_subset_r

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "r",
		Extensions:     []string{".r", ".R"},
		Language:       RLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.R,
	})
}
