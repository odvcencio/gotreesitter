//go:build grammar_subset && grammar_subset_pkl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "pkl",
		Extensions:     []string{".pkl"},
		Language:       PklLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Pkl,
	})
}
