//go:build grammar_subset && grammar_subset_gitignore

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "gitignore",
		Extensions:     []string{".gitignore"},
		Language:       GitignoreLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Gitignore,
	})
}
