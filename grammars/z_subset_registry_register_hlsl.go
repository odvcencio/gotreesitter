//go:build grammar_subset && grammar_subset_hlsl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "hlsl",
		Extensions:     []string{".hlsl", ".fx"},
		Language:       HlslLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Hlsl,
	})
}
