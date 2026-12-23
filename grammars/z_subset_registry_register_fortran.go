//go:build grammar_subset && grammar_subset_fortran

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "fortran",
		Extensions:     []string{".f", ".f90", ".f95", ".f03", ".f08"},
		Language:       FortranLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Fortran,
	})
}
