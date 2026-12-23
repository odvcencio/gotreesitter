//go:build grammar_subset && grammar_subset_json5

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "json5",
		Extensions:     []string{".json5"},
		Language:       Json5Language,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Json5,
	})
}
