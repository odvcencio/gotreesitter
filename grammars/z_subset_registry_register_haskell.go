//go:build grammar_subset && grammar_subset_haskell

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "haskell",
		Extensions:     []string{".hs", ".lhs"},
		Language:       HaskellLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Haskell,
	})
}
