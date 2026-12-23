//go:build grammar_subset && grammar_subset_bash

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "bash",
		Extensions:     []string{".sh"},
		Language:       BashLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Bash,
	})
}
