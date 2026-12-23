//go:build grammar_subset && grammar_subset_elixir

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "elixir",
		Extensions:     []string{".ex", ".exs"},
		Language:       ElixirLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Elixir,
	})
}
