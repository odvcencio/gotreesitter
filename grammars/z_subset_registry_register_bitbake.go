//go:build grammar_subset && grammar_subset_bitbake

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "bitbake",
		Extensions:     []string{".bb", ".bbappend", ".bbclass"},
		Language:       BitbakeLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Bitbake,
	})
}
