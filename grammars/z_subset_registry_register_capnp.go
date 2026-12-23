//go:build grammar_subset && grammar_subset_capnp

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "capnp",
		Extensions:     []string{".capnp"},
		Language:       CapnpLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Capnp,
	})
}
