//go:build grammar_subset && grammar_subset_wgsl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "wgsl",
		Extensions:     []string{".wgsl"},
		Language:       WgslLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Wgsl,
	})
}
