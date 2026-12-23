//go:build grammar_subset && grammar_subset_astro

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "astro",
		Extensions:     []string{".astro"},
		Language:       AstroLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Astro,
	})
}
