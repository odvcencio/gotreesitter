//go:build grammar_subset && grammar_subset_swift

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "swift",
		Extensions:     []string{".swift"},
		Language:       SwiftLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Swift,
	})
}
