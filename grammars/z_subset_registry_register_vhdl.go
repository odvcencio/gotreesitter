//go:build grammar_subset && grammar_subset_vhdl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "vhdl",
		Extensions:     []string{".vhd", ".vhdl"},
		Language:       VhdlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Vhdl,
	})
}
