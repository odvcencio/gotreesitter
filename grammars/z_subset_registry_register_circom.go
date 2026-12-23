//go:build grammar_subset && grammar_subset_circom

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "circom",
		Extensions:     []string{".circom"},
		Language:       CircomLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Circom,
	})
}
