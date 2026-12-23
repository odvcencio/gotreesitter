//go:build grammar_subset && grammar_subset_janet

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "janet",
		Extensions:     []string{".janet"},
		Language:       JanetLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Janet,
	})
}
