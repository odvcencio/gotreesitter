//go:build grammar_subset && grammar_subset_elisp

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "elisp",
		Extensions:     []string{".el"},
		Language:       ElispLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Elisp,
	})
}
