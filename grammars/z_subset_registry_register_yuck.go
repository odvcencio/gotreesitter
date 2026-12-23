//go:build grammar_subset && grammar_subset_yuck

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "yuck",
		Extensions:     []string{".yuck"},
		Language:       YuckLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Yuck,
	})
}
