//go:build grammar_subset && grammar_subset_forth

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "forth",
		Extensions:     []string{".fs", ".fth", ".4th"},
		Language:       ForthLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Forth,
	})
}
