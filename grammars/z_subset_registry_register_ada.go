//go:build grammar_subset && grammar_subset_ada

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "ada",
		Extensions:     []string{".adb", ".ads"},
		Language:       AdaLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Ada,
	})
}
