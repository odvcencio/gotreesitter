//go:build grammar_subset && grammar_subset_djot

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "djot",
		Extensions:     []string{".djot"},
		Language:       DjotLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Djot,
	})
}
