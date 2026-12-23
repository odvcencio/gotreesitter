//go:build grammar_subset && grammar_subset_vue

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "vue",
		Extensions:     []string{".vue"},
		Language:       VueLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Vue,
	})
}
