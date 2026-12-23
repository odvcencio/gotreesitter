//go:build grammar_subset && grammar_subset_turtle

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "turtle",
		Extensions:     []string{".ttl"},
		Language:       TurtleLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Turtle,
	})
}
