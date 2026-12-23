//go:build grammar_subset && grammar_subset_julia

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "julia",
		Extensions:     []string{".jl"},
		Language:       JuliaLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Julia,
	})
}
