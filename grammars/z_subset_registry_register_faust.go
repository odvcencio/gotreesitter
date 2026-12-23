//go:build grammar_subset && grammar_subset_faust

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "faust",
		Extensions:     []string{".dsp"},
		Language:       FaustLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Faust,
	})
}
