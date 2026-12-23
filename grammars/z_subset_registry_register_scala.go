//go:build grammar_subset && grammar_subset_scala

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "scala",
		Extensions:     []string{".scala"},
		Language:       ScalaLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Scala,
	})
}
