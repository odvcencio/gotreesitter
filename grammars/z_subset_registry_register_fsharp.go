//go:build grammar_subset && grammar_subset_fsharp

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "fsharp",
		Extensions:     []string{".fs", ".fsi", ".fsx"},
		Language:       FsharpLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Fsharp,
	})
}
