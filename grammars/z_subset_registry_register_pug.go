//go:build grammar_subset && grammar_subset_pug

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "pug",
		Extensions:     []string{".pug", ".jade"},
		Language:       PugLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Pug,
	})
}
