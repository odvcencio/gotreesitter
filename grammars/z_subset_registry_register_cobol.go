//go:build grammar_subset && grammar_subset_cobol

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "cobol",
		Extensions:     []string{".cob", ".cbl", ".cpy"},
		Language:       CobolLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Cobol,
	})
}
