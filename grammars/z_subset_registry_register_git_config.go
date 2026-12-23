//go:build grammar_subset && grammar_subset_git_config

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "git_config",
		Extensions:     []string{".gitconfig"},
		Language:       GitConfigLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Git_config,
	})
}
