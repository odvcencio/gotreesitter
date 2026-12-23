//go:build grammar_subset && grammar_subset_verilog

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "verilog",
		Extensions:     []string{".v", ".sv", ".svh"},
		Language:       VerilogLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Verilog,
	})
}
