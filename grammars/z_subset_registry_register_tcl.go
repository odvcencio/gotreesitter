//go:build grammar_subset && grammar_subset_tcl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "tcl",
		Extensions:     []string{".tcl"},
		Language:       TclLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Tcl,
	})
}
