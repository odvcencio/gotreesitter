//go:build grammar_subset && grammar_subset_firrtl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "firrtl",
		Extensions:     []string{".fir"},
		Language:       FirrtlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Firrtl,
	})
}
