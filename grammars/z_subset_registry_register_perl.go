//go:build grammar_subset && grammar_subset_perl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "perl",
		Extensions:     []string{".pl", ".pm"},
		Language:       PerlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Perl,
	})
}
