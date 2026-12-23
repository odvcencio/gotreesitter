//go:build grammar_subset && grammar_subset_groovy

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "groovy",
		Extensions:     []string{".groovy", ".gvy"},
		Language:       GroovyLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Groovy,
	})
}
