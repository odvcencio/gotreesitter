//go:build grammar_subset && grammar_subset_wat

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "wat",
		Extensions:     []string{".wat", ".wast"},
		Language:       WatLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Wat,
	})
}
