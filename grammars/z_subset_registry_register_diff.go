//go:build grammar_subset && grammar_subset_diff

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "diff",
		Extensions:     []string{".diff", ".patch"},
		Language:       DiffLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Diff,
	})
}
