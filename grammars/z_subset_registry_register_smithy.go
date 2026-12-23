//go:build grammar_subset && grammar_subset_smithy

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "smithy",
		Extensions:     []string{".smithy"},
		Language:       SmithyLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Smithy,
	})
}
