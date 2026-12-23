//go:build grammar_subset && grammar_subset_v

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "v",
		Extensions:     []string{".v", ".vsh"},
		Language:       VLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.V,
	})
}
