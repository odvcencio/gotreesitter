//go:build grammar_subset && grammar_subset_cooklang

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "cooklang",
		Extensions:     []string{".cook"},
		Language:       CooklangLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Cooklang,
	})
}
