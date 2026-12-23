//go:build grammar_subset && grammar_subset_nickel

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "nickel",
		Extensions:     []string{".ncl"},
		Language:       NickelLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Nickel,
	})
}
