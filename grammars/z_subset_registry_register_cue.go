//go:build grammar_subset && grammar_subset_cue

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "cue",
		Extensions:     []string{".cue"},
		Language:       CueLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Cue,
	})
}
