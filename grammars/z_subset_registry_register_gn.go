//go:build grammar_subset && grammar_subset_gn

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "gn",
		Extensions:     []string{".gn", ".gni"},
		Language:       GnLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Gn,
	})
}
