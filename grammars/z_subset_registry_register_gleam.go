//go:build grammar_subset && grammar_subset_gleam

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "gleam",
		Extensions:     []string{".gleam"},
		Language:       GleamLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Gleam,
	})
}
