//go:build grammar_subset && grammar_subset_fish

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "fish",
		Extensions:     []string{".fish"},
		Language:       FishLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Fish,
	})
}
