//go:build grammar_subset && grammar_subset_svelte

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "svelte",
		Extensions:     []string{".svelte"},
		Language:       SvelteLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Svelte,
	})
}
