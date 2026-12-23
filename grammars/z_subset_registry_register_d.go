//go:build grammar_subset && grammar_subset_d

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "d",
		Extensions:     []string{".d", ".di"},
		Language:       DLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.D,
	})
}
