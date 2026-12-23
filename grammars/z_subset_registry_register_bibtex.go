//go:build grammar_subset && grammar_subset_bibtex

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "bibtex",
		Extensions:     []string{".bib"},
		Language:       BibtexLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Bibtex,
	})
}
