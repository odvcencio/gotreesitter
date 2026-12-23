//go:build grammar_subset && grammar_subset_disassembly && !gotreesitter_no_copyleft

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "disassembly",
		Extensions:     []string{".dis", ".dump"},
		Language:       DisassemblyLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Disassembly,
	})
}
