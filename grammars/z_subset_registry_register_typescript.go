//go:build grammar_subset && grammar_subset_typescript

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "typescript",
		Extensions:     []string{".ts"},
		Language:       TypescriptLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Typescript,
	})
}
