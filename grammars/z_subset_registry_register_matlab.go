//go:build grammar_subset && grammar_subset_matlab

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "matlab",
		Extensions:     []string{".m", ".mat"},
		Language:       MatlabLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Matlab,
	})
}
