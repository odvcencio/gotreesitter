//go:build grammar_subset && grammar_subset_cylc

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "cylc",
		Extensions:     []string{".cylc"},
		Language:       CylcLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Cylc,
	})
}
