//go:build grammar_subset && grammar_subset_enforce

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "enforce",
		Extensions:     []string{".enf"},
		Language:       EnforceLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Enforce,
	})
}
