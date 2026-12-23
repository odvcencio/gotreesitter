//go:build grammar_subset && grammar_subset_git_rebase

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "git_rebase",
		Language:       GitRebaseLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Git_rebase,
	})
}
