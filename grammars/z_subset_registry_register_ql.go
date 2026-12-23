//go:build grammar_subset && grammar_subset_ql

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "ql",
		Extensions:     []string{".ql"},
		Language:       QlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Ql,
	})
}
