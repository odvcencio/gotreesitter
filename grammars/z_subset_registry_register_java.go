//go:build grammar_subset && grammar_subset_java

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "java",
		Extensions:     []string{".java"},
		Language:       JavaLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Java,
	})
}
