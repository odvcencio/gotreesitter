//go:build grammar_subset && grammar_subset_nim && !gotreesitter_no_copyleft

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "nim",
		Extensions:     []string{".nim", ".nims"},
		Language:       NimLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Nim,
	})
}
