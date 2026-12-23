//go:build grammar_subset && grammar_subset_cairo

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "cairo",
		Extensions:     []string{".cairo"},
		Language:       CairoLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Cairo,
	})
}
