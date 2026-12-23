//go:build grammar_subset && grammar_subset_pascal

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "pascal",
		Extensions:     []string{".pas", ".pp", ".inc"},
		Language:       PascalLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Pascal,
	})
}
