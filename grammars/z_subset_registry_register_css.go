//go:build grammar_subset && grammar_subset_css

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "css",
		Extensions:     []string{".css"},
		Language:       CssLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Css,
	})
}
