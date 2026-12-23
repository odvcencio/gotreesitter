//go:build grammar_subset && grammar_subset_go

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "go",
		Extensions:     []string{".go"},
		Language:       GoLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Go,
	})
}
