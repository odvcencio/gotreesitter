//go:build grammar_subset && grammar_subset_tablegen

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "tablegen",
		Extensions:     []string{".td"},
		Language:       TablegenLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Tablegen,
	})
}
