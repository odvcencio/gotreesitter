//go:build grammar_subset && grammar_subset_apex

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "apex",
		Extensions:     []string{".cls", ".trigger"},
		Language:       ApexLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Apex,
	})
}
