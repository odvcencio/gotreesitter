//go:build grammar_subset && grammar_subset_typst

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "typst",
		Extensions:     []string{".typ"},
		Language:       TypstLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Typst,
	})
}
