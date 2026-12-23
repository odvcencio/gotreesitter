//go:build grammar_subset && grammar_subset_chatito

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "chatito",
		Extensions:     []string{".chatito"},
		Language:       ChatitoLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Chatito,
	})
}
