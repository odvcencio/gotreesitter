//go:build grammar_subset && grammar_subset_fennel

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "fennel",
		Extensions:     []string{".fnl"},
		Language:       FennelLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Fennel,
	})
}
