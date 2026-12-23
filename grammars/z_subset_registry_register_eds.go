//go:build grammar_subset && grammar_subset_eds

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "eds",
		Extensions:     []string{".eds"},
		Language:       EdsLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Eds,
	})
}
