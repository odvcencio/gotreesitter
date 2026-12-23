//go:build grammar_subset && grammar_subset_awk

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "awk",
		Extensions:     []string{".awk"},
		Language:       AwkLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Awk,
	})
}
