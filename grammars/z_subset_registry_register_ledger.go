//go:build grammar_subset && grammar_subset_ledger

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "ledger",
		Extensions:     []string{".ledger", ".journal"},
		Language:       LedgerLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Ledger,
	})
}
