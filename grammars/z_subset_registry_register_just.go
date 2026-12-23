//go:build grammar_subset && grammar_subset_just

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "just",
		Extensions:     []string{".just"},
		Language:       JustLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Just,
	})
}
