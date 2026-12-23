//go:build grammar_subset && grammar_subset_make

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "make",
		Extensions:     []string{".mk", ".mak"},
		Language:       MakeLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Make,
	})
}
