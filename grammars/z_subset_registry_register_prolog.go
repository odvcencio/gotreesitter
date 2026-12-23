//go:build grammar_subset && grammar_subset_prolog

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "prolog",
		Extensions:     []string{".pl", ".pro"},
		Language:       PrologLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Prolog,
	})
}
