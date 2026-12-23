//go:build grammar_subset && grammar_subset_rescript

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "rescript",
		Extensions:     []string{".res", ".resi"},
		Language:       RescriptLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Rescript,
	})
}
