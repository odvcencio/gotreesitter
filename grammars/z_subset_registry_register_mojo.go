//go:build grammar_subset && grammar_subset_mojo

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "mojo",
		Extensions:     []string{".mojo", ".🔥"},
		Language:       MojoLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Mojo,
	})
}
