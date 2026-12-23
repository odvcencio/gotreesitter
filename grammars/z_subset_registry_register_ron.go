//go:build grammar_subset && grammar_subset_ron

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "ron",
		Extensions:     []string{".ron"},
		Language:       RonLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Ron,
	})
}
