//go:build grammar_subset && grammar_subset_pem

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "pem",
		Extensions:     []string{".pem"},
		Language:       PemLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Pem,
	})
}
