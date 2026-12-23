//go:build grammar_subset && grammar_subset_racket

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "racket",
		Extensions:     []string{".rkt"},
		Language:       RacketLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Racket,
	})
}
