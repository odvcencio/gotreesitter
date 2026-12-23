//go:build grammar_subset && grammar_subset_linkerscript

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "linkerscript",
		Extensions:     []string{".ld", ".lds"},
		Language:       LinkerscriptLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Linkerscript,
	})
}
