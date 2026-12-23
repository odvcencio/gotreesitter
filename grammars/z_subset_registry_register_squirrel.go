//go:build grammar_subset && grammar_subset_squirrel

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "squirrel",
		Extensions:     []string{".nut"},
		Language:       SquirrelLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Squirrel,
	})
}
