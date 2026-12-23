//go:build grammar_subset && grammar_subset_solidity

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "solidity",
		Extensions:     []string{".sol"},
		Language:       SolidityLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Solidity,
	})
}
