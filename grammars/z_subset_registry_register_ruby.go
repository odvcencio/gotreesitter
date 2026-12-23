//go:build grammar_subset && grammar_subset_ruby

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "ruby",
		Extensions:     []string{".rb"},
		Language:       RubyLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Ruby,
	})
}
