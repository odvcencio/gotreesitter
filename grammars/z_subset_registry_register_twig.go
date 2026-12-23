//go:build grammar_subset && grammar_subset_twig

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "twig",
		Extensions:     []string{".twig"},
		Language:       TwigLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Twig,
	})
}
