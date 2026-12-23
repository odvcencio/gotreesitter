//go:build grammar_subset && grammar_subset_c_sharp

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "c_sharp",
		Extensions:     []string{".cs"},
		Language:       CSharpLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.C_sharp,
	})
}
