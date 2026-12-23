//go:build grammar_subset && grammar_subset_gitcommit

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "gitcommit",
		Language:       GitcommitLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Gitcommit,
	})
}
